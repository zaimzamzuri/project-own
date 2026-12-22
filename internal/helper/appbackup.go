package helper

// Backups of apps and game servers. Each app has its own encrypted restic
// store and key, like a site, so offsite copies and the recovery kit work
// the same way. The whole app folder is backed up: its compose file, saved
// passwords and data, less what its catalogue entry leaves out.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/projectownhq/own/internal/apps"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

func init() {
	register("appbackup.run", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			appArgs
			Kind string `json:"kind"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		app, err := a.appArgs.checkInstalled()
		if err != nil {
			return nil, err
		}
		defer lockSite(a.ID)()
		id, err := appBackup(ctx, a.appArgs, app, a.Kind, log)
		return map[string]string{"snapshot": id}, err
	})
	register("appbackup.recover", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			appArgs
			Key string    `json:"key"`
			At  time.Time `json:"at"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		v, err := recoverApp(ctx, a.appArgs, a.Key, a.At, log)
		return map[string]string{"version": v}, err
	})
	register("appbackup.list", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a appArgs
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if _, err := a.checkInstalled(); err != nil {
			return nil, err
		}
		return taggedSnapshots(ctx, a.ID, "app="+a.ID)
	})
	register("appbackup.forget", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			appArgs
			KeepLast int `json:"keepLast"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if _, err := a.appArgs.checkInstalled(); err != nil {
			return nil, err
		}
		if a.KeepLast < 1 || a.KeepLast > 1000 {
			return nil, errors.New("keep between 1 and 1000 backups")
		}
		defer lockSite(a.ID)()
		return nil, retention(ctx, a.ID, "app="+a.ID, a.KeepLast, log)
	})
	register("appbackup.restore", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			appArgs
			Snapshot string `json:"snapshot"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		app, err := a.appArgs.checkInstalled()
		if err != nil {
			return nil, err
		}
		if !snapshotRe.MatchString(a.Snapshot) {
			return nil, errors.New("pick a backup to restore")
		}
		defer lockSite(a.ID)()
		safety, err := appRestore(ctx, a.appArgs, app, a.Snapshot, log)
		return map[string]string{"safetySnapshot": safety}, err
	})
}

// recoverApp brings an app back onto this server from its offsite copy: the
// kit's key, the newest backup (its data and saved passwords), then a compose
// file written afresh for this server's port, and a start.
func recoverApp(ctx context.Context, a appArgs, key string, at time.Time, log *logBuf) (string, error) {
	app, err := a.check()
	if err != nil {
		return "", err
	}
	if !backupKeyRe.MatchString(key) {
		return "", errors.New("that backup key doesn't look right; use the recovery kit as it was downloaded")
	}
	defer lockSite(a.ID)()
	dir := appDir(a.ID)
	if fileExists(dir) {
		return "", errors.New("this app is already on the server")
	}
	if err := os.MkdirAll(keyRoot, 0o700); err != nil {
		return "", err
	}
	if b, err := os.ReadFile(keyPath(a.ID)); err == nil {
		if string(trimNL(b)) != key {
			return "", errors.New("this server already has a different backup key for this app")
		}
	} else if err := writeFileAtomic(keyPath(a.ID), []byte(key+"\n"), 0o600); err != nil {
		return "", err
	}
	if !haveDocker() {
		if err := installPackages(ctx, []string{"docker"}, log); err != nil {
			return "", fmt.Errorf("couldn't install Docker: %w", err)
		}
	}
	setAsideFor(a.ID, at, log)
	if !fileExists(filepath.Join(repoPath(a.ID), "config")) {
		log.Printf("Fetching %s's backups from the offsite copy", app.Title)
		if err := offsiteFetch(ctx, a.ID, at, log); err != nil {
			return "", err
		}
	}
	restic(ctx, a.ID, 5*time.Minute, log, "unlock")
	snaps, err := taggedSnapshots(ctx, a.ID, "app="+a.ID)
	if err != nil {
		return "", fmt.Errorf("couldn't read the backups (is it the right recovery kit?): %w", err)
	}
	if len(snaps) == 0 {
		return "", errors.New("there are no backups of this app in the offsite copy")
	}
	newest := recoveryPoint(snaps)
	log.Printf("Restoring the backup from %s", newest.Time.Local().Format("2 Jan 2006 15:04"))
	tmp := filepath.Join(restoreTmp, a.ID+"-recover")
	os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if r, err := restic(ctx, a.ID, 6*time.Hour, log, "restore", newest.ID, "--target", tmp); err != nil {
		log.Raw(sysx.Tail(r.Output, 5))
		return "", fmt.Errorf("couldn't read the backup: %w", err)
	}
	if err := os.MkdirAll(appsRoot, 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(filepath.Join(tmp, dir), dir); err != nil {
		return "", err
	}
	// The saved passwords came back with the data; the compose file is written
	// again for this server (its port may differ), at the version the app list
	// has for the one in the backup.
	if raw, err := os.ReadFile(filepath.Join(dir, "compose.yaml")); err == nil && !app.Custom() {
		if app, _, err = apps.NextFor(a.Name, raw); err != nil {
			return "", err
		}
	}
	var saved map[string]string
	if raw, err := os.ReadFile(filepath.Join(dir, "secrets.json")); err == nil {
		json.Unmarshal(raw, &saved)
	}
	if a.Secrets == nil {
		a.Secrets = map[string]string{}
	}
	for k, v := range saved {
		a.Secrets[k] = v
	}
	if app.Custom() {
		checked, err := customCompose(ctx, a)
		if err != nil {
			return "", err
		}
		app = apps.CustomApp(*a.Custom, checked)
	}
	if err := writeAppCompose(ctx, a, app); err != nil {
		return "", err
	}
	log.Printf("Downloading %s %s", app.Title, app.Version)
	if err := pullApp(ctx, a.ID, app, log); err != nil {
		return "", err
	}
	return app.Version, startApp(ctx, a, app, log)
}

func trimNL(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

// checkInstalled is check for an app that's already here; its settings
// were checked when it was installed, and only its ID, name and port are
// needed to back it up or restore it.
func (a appArgs) checkInstalled() (*apps.App, error) {
	if err := validate.ID(a.ID); err != nil {
		return nil, err
	}
	var app *apps.App
	if a.Name == "custom" {
		app = apps.CustomApp(apps.CustomSpec{Title: "Your app"}, "")
	} else {
		var err error
		if app, err = apps.Get(a.Name); err != nil {
			return nil, err
		}
	}
	discover := app.Game != nil && app.Game.Discover
	if (a.Port < 1024 || a.Port > 65535) && !(discover && a.Port == 0) {
		return nil, errors.New("bad port")
	}
	return app, nil
}

// appBackup takes a snapshot of an app. Unless the app can pause its own
// saving, it stops for the moment of the backup, so its databases are
// copied at rest.
func appBackup(ctx context.Context, a appArgs, app *apps.App, kind string, log *logBuf) (string, error) {
	return appSnapshot(ctx, a, app, kind, true, log)
}

// appSnapshot is appBackup, but without again it leaves an app that it had
// to stop as it is: one that's being updated starts as the new version.
func appSnapshot(ctx context.Context, a appArgs, app *apps.App, kind string, again bool, log *logBuf) (string, error) {
	if kind == "" {
		kind = "manual"
	}
	if kind != "manual" && kind != "scheduled" && kind != "safety" {
		return "", errors.New("unknown backup kind")
	}
	dir := appDir(a.ID)
	if !fileExists(filepath.Join(dir, "compose.yaml")) {
		return "", errors.New("this app isn't installed on the server")
	}
	running := appStatus(ctx, a.ID).Running
	switch {
	case !running:
		// already at rest
	case app.Backup.Live():
		for _, c := range app.Backup.Before {
			if _, err := appCommand(ctx, a.ID, a.Name, nil, c); err != nil {
				return "", fmt.Errorf("couldn't pause its saving: %w", err)
			}
		}
		defer func() {
			for _, c := range app.Backup.After {
				appCommand(context.WithoutCancel(ctx), a.ID, a.Name, nil, c)
			}
		}()
		time.Sleep(2 * time.Second) // the last save finishes writing
		log.Printf("%s keeps running; its saving is paused for the backup", app.Title)
	default:
		log.Printf("Stopping %s for the moment of the backup", app.Title)
		if r, err := compose(ctx, a.ID, 5*time.Minute, "stop"); err != nil {
			return "", fmt.Errorf("couldn't stop it for the backup: %s", sysx.Tail(r.Output, 2))
		}
		defer func() {
			if !again {
				return
			}
			if r, err := compose(context.WithoutCancel(ctx), a.ID, 5*time.Minute, "start"); err != nil {
				log.Raw(sysx.Tail(r.Output, 3))
				log.Printf("%s didn't start again after the backup; start it from the Apps page", app.Title)
			} else {
				log.Printf("%s is running again", app.Title)
			}
		}()
	}
	args := []string{"backup", "--json", "--quiet", "--tag", "app=" + a.ID, "--tag", "kind=" + kind, "--host", "own"}
	for _, ex := range app.Backup.Exclude {
		args = append(args, "--exclude", filepath.Join(dir, ex))
	}
	r, err := restic(ctx, a.ID, 6*time.Hour, log, append(args, dir)...)
	if err != nil {
		log.Raw(sysx.Tail(r.Output, 5))
		return "", fmt.Errorf("backup failed: %w", err)
	}
	return snapshotFromBackup(ctx, a.ID, r.Output, log)
}

// appRestore puts an app back as it was in a snapshot. It takes a safety
// snapshot first; the current files are kept until the restored app is
// running, and come back if it won't start.
func appRestore(ctx context.Context, a appArgs, app *apps.App, snapshot string, log *logBuf) (string, error) {
	log.Printf("Taking a safety snapshot first, so this can be undone")
	safety, err := appBackup(ctx, a, app, "safety", log)
	if err != nil {
		return "", fmt.Errorf("the safety snapshot failed, so nothing was changed: %w", err)
	}
	old, err := appSwapIn(ctx, a, app, snapshot, log)
	if err != nil {
		return safety, err
	}
	dir := appDir(a.ID)
	if err := startApp(ctx, a, app, log); err != nil {
		log.Printf("It didn't start from the backup; putting back what was there")
		compose(ctx, a.ID, 10*time.Minute, "down")
		os.RemoveAll(dir + ".failed-restore")
		os.Rename(dir, dir+".failed-restore")
		os.Rename(old, dir)
		startApp(ctx, a, app, log)
		os.RemoveAll(dir + ".failed-restore")
		return safety, fmt.Errorf("the restored app didn't start, so it was put back as it was: %w", err)
	}
	os.RemoveAll(old)
	log.Printf("Restored from backup %s", snapshot[:8])
	return safety, nil
}

// appSwapIn stops an app and puts its folder back as a snapshot has it,
// ready to start. It returns where the folder that was there is kept.
func appSwapIn(ctx context.Context, a appArgs, app *apps.App, snapshot string, log *logBuf) (string, error) {
	dir := appDir(a.ID)
	tmp := filepath.Join(restoreTmp, a.ID+"-"+time.Now().UTC().Format("150405.000"))
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if r, err := restic(ctx, a.ID, 6*time.Hour, log, "restore", snapshot, "--target", tmp); err != nil {
		log.Raw(sysx.Tail(r.Output, 5))
		return "", fmt.Errorf("couldn't read the backup: %w", err)
	}
	src := filepath.Join(tmp, dir)
	if !fileExists(filepath.Join(src, "compose.yaml")) {
		return "", errors.New("that backup doesn't hold this app")
	}
	log.Printf("Stopping %s", app.Title)
	compose(ctx, a.ID, 10*time.Minute, "down")
	old := dir + ".before-restore"
	os.RemoveAll(old)
	if err := os.Rename(dir, old); err != nil {
		return "", err
	}
	if err := os.Rename(src, dir); err != nil {
		os.Rename(old, dir)
		return "", err
	}
	// What backups leave out (caches, media kept elsewhere) stays as it was.
	for _, ex := range app.Backup.Exclude {
		if fileExists(filepath.Join(old, ex)) {
			os.MkdirAll(filepath.Dir(filepath.Join(dir, ex)), 0o750)
			os.RemoveAll(filepath.Join(dir, ex))
			os.Rename(filepath.Join(old, ex), filepath.Join(dir, ex))
		}
	}
	return old, nil
}
