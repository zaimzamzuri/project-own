package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/mail"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

// Each site has its own encrypted restic repository and its own key, so
// handing one site's backups to a client reveals nothing about the others.
const (
	backupRoot = "/var/backups/own"
	keyRoot    = "/etc/own/backup-keys"
	dumpRoot   = "/var/lib/own/dumps"
	restoreTmp = "/var/lib/own/restore"
)

var (
	snapshotRe = regexp.MustCompile(`^[0-9a-f]{8,64}$`)
	// backupKeyRe matches the keys this program makes (32 random bytes,
	// base64url), as they come back in a recovery kit.
	backupKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{40,64}$`)
	// nativeHashRe is a MariaDB mysql_native_password hash.
	nativeHashRe = regexp.MustCompile(`^\*[0-9A-F]{40}$`)
)

// siteLocks keeps one backup, restore, clean-up or offsite copy at a time
// per site: an offsite copy taken while old backups are being pruned could
// copy a half-changed store.
var (
	siteLocksMu sync.Mutex
	siteLocks   = map[string]*sync.Mutex{}
)

func lockSite(id string) func() {
	siteLocksMu.Lock()
	m := siteLocks[id]
	if m == nil {
		m = &sync.Mutex{}
		siteLocks[id] = m
	}
	siteLocksMu.Unlock()
	m.Lock()
	return m.Unlock
}

type backupArgs struct {
	Site ols.Site `json:"site"`
	dbLists
	Kind string `json:"kind,omitempty"` // manual, scheduled, safety
}

// dbLists names a site's databases, by engine.
type dbLists struct {
	Databases   []string `json:"databases,omitempty"`   // MariaDB
	PGDatabases []string `json:"pgDatabases,omitempty"` // PostgreSQL
}

func (d dbLists) validate() error {
	for _, n := range append(append([]string{}, d.Databases...), d.PGDatabases...) {
		if err := validate.DBName(n); err != nil {
			return err
		}
	}
	return nil
}

// Snapshot is one backup as the panel shows it.
type Snapshot struct {
	ID    string    `json:"id"`
	Short string    `json:"short"`
	Time  time.Time `json:"time"`
	Tags  []string  `json:"tags"`
	Kind  string    `json:"kind"`
}

func init() {
	register("backup.run", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a backupArgs
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		defer lockSite(a.Site.ID)()
		id, err := backupSite(ctx, a, log)
		return map[string]string{"snapshot": id}, err
	})
	register("backup.keys", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return backupKeys(), nil
	})
	register("backup.recover", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site ols.Site  `json:"site"`
			Key  string    `json:"key"`
			At   time.Time `json:"at"` // the offsite copy as it was then (zero: as it is)
			dbLists
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return recoverSite(ctx, a.Site, a.Key, a.dbLists, a.At, log)
	})
	register("backup.list", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return listSnapshots(ctx, a.Site)
	})
	register("backup.restore", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site     ols.Site `json:"site"`
			Snapshot string   `json:"snapshot"`
			What     string   `json:"what"` // all, files, database
			dbLists
			Check bool `json:"check"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		defer lockSite(a.Site.ID)()
		safety, err := restoreSite(ctx, a.Site, a.Snapshot, a.What, a.dbLists, a.Check, log)
		return map[string]string{"safetySnapshot": safety}, err
	})
	register("backup.forget", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site     ols.Site `json:"site"`
			KeepLast int      `json:"keepLast"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if a.KeepLast < 1 || a.KeepLast > 1000 {
			return nil, errors.New("keep between 1 and 1000 backups")
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		defer lockSite(a.Site.ID)()
		return nil, applyRetention(ctx, a.Site.ID, a.KeepLast, log)
	})
}

// applyRetention keeps the newest keepLast regular backups (manual and
// scheduled). Safety snapshots, taken before restores, follow their own rule:
// kept for 7 days, and never counted against the regular ones.
func applyRetention(ctx context.Context, siteID string, keepLast int, log *logBuf) error {
	return retention(ctx, siteID, "site="+siteID, keepLast, log)
}

// retention is applyRetention for any store: tag is site=ID or app=ID.
func retention(ctx context.Context, repoID, tag string, keepLast int, log *logBuf) error {
	if _, err := restic(ctx, repoID, 30*time.Minute, log, "forget",
		"--tag", tag+",kind=manual", "--tag", tag+",kind=scheduled",
		"--keep-last", fmt.Sprint(keepLast)); err != nil {
		return err
	}
	if _, err := restic(ctx, repoID, 30*time.Minute, log, "forget",
		"--tag", tag+",kind=safety", "--keep-within", "7d"); err != nil {
		return err
	}
	if _, err := restic(ctx, repoID, time.Hour, log, "prune"); err != nil {
		return err
	}
	log.Printf("Kept the newest %d backups; safety snapshots are kept for 7 days", keepLast)
	return nil
}

func repoPath(siteID string) string { return filepath.Join(backupRoot, siteID) }
func keyPath(siteID string) string  { return filepath.Join(keyRoot, siteID+".key") }

// restic runs restic against a site's repository, creating repository and key
// on first use.
func restic(ctx context.Context, siteID string, timeout time.Duration, log *logBuf, args ...string) (sysx.Result, error) {
	if _, err := os.Stat("/usr/bin/restic"); err != nil {
		return sysx.Result{}, errors.New("backups need restic; install \"Backups (restic)\" from Packages first")
	}
	if err := validate.ID(siteID); err != nil {
		return sysx.Result{}, err
	}
	if err := os.MkdirAll(keyRoot, 0o700); err != nil {
		return sysx.Result{}, err
	}
	if _, err := os.Stat(keyPath(siteID)); errors.Is(err, os.ErrNotExist) {
		if err := writeFileAtomic(keyPath(siteID), []byte(auth.RandomString(32)+"\n"), 0o600); err != nil {
			return sysx.Result{}, err
		}
	}
	env := []string{"RESTIC_REPOSITORY=" + repoPath(siteID), "RESTIC_PASSWORD_FILE=" + keyPath(siteID),
		"RESTIC_CACHE_DIR=/var/cache/own/restic"}
	if _, err := os.Stat(filepath.Join(repoPath(siteID), "config")); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(backupRoot, 0o700); err != nil {
			return sysx.Result{}, err
		}
		r, err := sysx.Run(ctx, 5*time.Minute, env, "restic", "init")
		if err != nil {
			log.Raw(r.Output)
			return r, fmt.Errorf("couldn't create the backup store: %w", err)
		}
		log.Printf("Created an encrypted backup store for this site")
	}
	r, err := sysx.Run(ctx, timeout, env, "restic", args...)
	if err != nil && strings.Contains(r.Output, "already locked") {
		// lockSite lets one restic at a time work on a store, so this lock is
		// from one that was stopped halfway (the server restarted while old
		// backups were pruned, say). It would be in the way of every backup
		// from then on; unlock takes away what nobody holds any more.
		sysx.Run(ctx, 5*time.Minute, env, "restic", "unlock")
		r, err = sysx.Run(ctx, timeout, env, "restic", args...)
	}
	return r, err
}

func backupSite(ctx context.Context, a backupArgs, log *logBuf) (string, error) {
	if err := a.Site.Validate(); err != nil {
		return "", err
	}
	kind := a.Kind
	if kind == "" {
		kind = "manual"
	}
	if kind != "manual" && kind != "scheduled" && kind != "safety" {
		return "", errors.New("unknown backup kind")
	}
	dumps := filepath.Join(dumpRoot, a.Site.ID)
	if err := os.RemoveAll(dumps); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dumps, 0o700); err != nil {
		return "", err
	}
	for _, db := range a.Databases {
		// a safety snapshot before a restore copies what is there: a database
		// someone deleted is what the restore brings back
		if kind == "safety" && !mariadbHas(ctx, db) {
			log.Printf("Database %s isn't there now, so the safety snapshot has no copy of it", db)
			continue
		}
		if err := dbDump(ctx, db, filepath.Join(dumps, db+".sql")); err != nil {
			return "", err
		}
		// The dump has the data but not the database's user. Keep the user's
		// password hash too, so a restore on a new server gives the site
		// back the password its settings file expects.
		if err := dbUserSave(ctx, db, filepath.Join(dumps, db+".user.json")); err != nil {
			log.Printf("Database %s copied (its user wasn't: %v)", db, err)
		} else {
			log.Printf("Database %s copied", db)
		}
	}
	for _, db := range a.PGDatabases {
		// a safety snapshot before a restore copies what is there: a database
		// someone deleted is what the restore brings back
		if kind == "safety" && !pgHas(ctx, db) {
			log.Printf("Database %s isn't there now, so the safety snapshot has no copy of it", db)
			continue
		}
		if err := pgDump(ctx, db, filepath.Join(dumps, db+".pgsql")); err != nil {
			return "", err
		}
		if err := pgUserSave(ctx, db, filepath.Join(dumps, db+".pguser.json")); err != nil {
			log.Printf("PostgreSQL database %s copied (its role wasn't: %v)", db, err)
		} else {
			log.Printf("PostgreSQL database %s copied", db)
		}
	}
	paths := []string{a.Site.Root(), dumps}
	// The domain's email, if it has any, goes with the site.
	if maildir := filepath.Join(mail.VmailRoot, a.Site.Domain); fileExists(maildir) {
		paths = append(paths, maildir)
		log.Printf("Its email is included")
	}
	r, err := restic(ctx, a.Site.ID, 2*time.Hour, log, append([]string{"backup", "--json", "--quiet",
		"--tag", "site=" + a.Site.ID, "--tag", "kind=" + kind, "--host", "own",
		"--exclude", filepath.Join(a.Site.Root(), "tmp")}, paths...)...)
	if err != nil {
		log.Raw(sysx.Tail(r.Output, 5))
		return "", fmt.Errorf("backup failed: %w", err)
	}
	return snapshotFromBackup(ctx, a.Site.ID, r.Output, log)
}

// snapshotFromBackup reads the new snapshot's ID from `restic backup --json`.
func snapshotFromBackup(ctx context.Context, repoID, output string, log *logBuf) (string, error) {
	var id string
	for _, line := range strings.Split(output, "\n") {
		var m struct {
			MessageType  string `json:"message_type"`
			SnapshotID   string `json:"snapshot_id"`
			FilesNew     int    `json:"files_new"`
			FilesChanged int    `json:"files_changed"`
			DataAdded    int64  `json:"data_added"`
		}
		if json.Unmarshal([]byte(line), &m) == nil && m.MessageType == "summary" {
			id = m.SnapshotID
			log.Printf("Backup saved: %d new and %d changed files, %s added", m.FilesNew, m.FilesChanged, humanBytes(m.DataAdded))
		}
	}
	if id == "" {
		return "", errors.New("restic didn't report a snapshot")
	}
	// Older restic (0.12, on Ubuntu 22.04) reports a short ID; the panel
	// compares IDs with the full ones from the backup list, so look it up.
	if len(id) < 64 {
		if r, err := restic(ctx, repoID, 5*time.Minute, log, "snapshots", "--json", id); err == nil {
			var snaps []struct {
				ID string `json:"id"`
			}
			if json.Unmarshal([]byte(jsonPart(r.Output)), &snaps) == nil && len(snaps) == 1 && snapshotRe.MatchString(snaps[0].ID) {
				id = snaps[0].ID
			}
		}
	}
	return id, nil
}

// jsonPart trims anything restic printed around its JSON.
func jsonPart(s string) string {
	if i := strings.IndexAny(s, "[{"); i > 0 {
		s = s[i:]
	}
	return s
}

func listSnapshots(ctx context.Context, s ols.Site) ([]Snapshot, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return taggedSnapshots(ctx, s.ID, "site="+s.ID)
}

// taggedSnapshots lists a store's snapshots with a tag, newest first.
func taggedSnapshots(ctx context.Context, repoID, tag string) ([]Snapshot, error) {
	if _, err := os.Stat(filepath.Join(repoPath(repoID), "config")); err != nil {
		return []Snapshot{}, nil
	}
	// (without a lock: the list is there while old backups are pruned, too)
	r, err := restic(ctx, repoID, 5*time.Minute, &logBuf{}, "snapshots", "--json", "--no-lock", "--tag", tag)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID      string    `json:"id"`
		ShortID string    `json:"short_id"`
		Time    time.Time `json:"time"`
		Tags    []string  `json:"tags"`
	}
	if err := json.Unmarshal([]byte(r.Output), &raw); err != nil {
		return nil, fmt.Errorf("couldn't read the backup list: %w", err)
	}
	out := make([]Snapshot, 0, len(raw))
	for i := len(raw) - 1; i >= 0; i-- {
		x := raw[i]
		sn := Snapshot{ID: x.ID, Short: x.ShortID, Time: x.Time, Tags: x.Tags}
		for _, t := range x.Tags {
			if k, ok := strings.CutPrefix(t, "kind="); ok {
				sn.Kind = k
			}
		}
		out = append(out, sn)
	}
	return out, nil
}

// restoreSite brings back a snapshot. It always takes a safety snapshot first
// and returns its id, so the restore can be undone. With check set, it then
// asks the site for its home page and rolls back on its own if that fails.
func restoreSite(ctx context.Context, s ols.Site, snapshot, what string, dbs dbLists, check bool, log *logBuf) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	if !snapshotRe.MatchString(snapshot) {
		return "", errors.New("pick a backup to restore")
	}
	// "all" is the site (files and databases); its email comes back only
	// when asked for, so restoring a site never loses mail that came since.
	if what != "all" && what != "files" && what != "database" && what != "mail" {
		return "", errors.New("choose what to restore: all, files, database or mail")
	}
	if err := dbs.validate(); err != nil {
		return "", err
	}
	log.Printf("Taking a safety snapshot first, so this can be undone")
	safety, err := backupSite(ctx, backupArgs{Site: s, dbLists: dbs, Kind: "safety"}, log)
	if err != nil {
		return "", fmt.Errorf("the safety snapshot failed, so nothing was changed: %w", err)
	}
	if err := restoreSnapshot(ctx, s, snapshot, what, dbs, log); err != nil {
		log.Printf("The restore failed; putting things back from the safety snapshot")
		if err2 := restoreSnapshot(ctx, s, safety, what, dbs, log); err2 != nil {
			return safety, fmt.Errorf("restore failed (%v) and so did putting things back (%v); safety snapshot %s has the earlier state", err, err2, safety[:8])
		}
		return safety, fmt.Errorf("restore failed, so the site was put back as it was: %w", err)
	}
	if check {
		if err := siteResponds(ctx, s.Domain); err != nil {
			log.Printf("The site didn't load after the restore (%v); putting things back", err)
			if err2 := restoreSnapshot(ctx, s, safety, what, dbs, log); err2 != nil {
				return safety, fmt.Errorf("the site broke after the restore and putting it back failed too: %v", err2)
			}
			return safety, errors.New("the site didn't load after the restore, so it was put back as it was")
		}
		log.Printf("Checked: the site loads")
	}
	log.Printf("Restored from backup %s", snapshot[:8])
	return safety, nil
}

func restoreSnapshot(ctx context.Context, s ols.Site, snapshot, what string, dbs dbLists, log *logBuf) error {
	tmp := filepath.Join(restoreTmp, s.ID+"-"+time.Now().UTC().Format("150405.000"))
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	r, err := restic(ctx, s.ID, 2*time.Hour, log, "restore", snapshot, "--target", tmp)
	if err != nil {
		log.Raw(sysx.Tail(r.Output, 5))
		return err
	}
	if what == "all" || what == "files" {
		src := filepath.Join(tmp, s.Root())
		if _, err := os.Stat(src); err != nil {
			return errors.New("that backup has no files for this site")
		}
		old := s.Root() + ".before-restore"
		os.RemoveAll(old)
		if err := os.Rename(s.Root(), old); err != nil {
			return err
		}
		if err := os.Rename(src, s.Root()); err != nil {
			os.Rename(old, s.Root())
			return err
		}
		// tmp/ isn't in backups; keep the site's current one (it has the right owner)
		if _, err := os.Stat(filepath.Join(old, "tmp")); err == nil {
			os.RemoveAll(filepath.Join(s.Root(), "tmp"))
			os.Rename(filepath.Join(old, "tmp"), filepath.Join(s.Root(), "tmp"))
		}
		os.RemoveAll(old)
		log.Printf("Files restored")
	}
	if what == "mail" {
		src := filepath.Join(tmp, mail.VmailRoot, s.Domain)
		if !fileExists(src) {
			return errors.New("that backup has no email for this site")
		}
		dst := filepath.Join(mail.VmailRoot, s.Domain)
		old := dst + ".before-restore"
		os.RemoveAll(old)
		if fileExists(dst) {
			if err := os.Rename(dst, old); err != nil {
				return err
			}
		}
		if err := os.Rename(src, dst); err != nil {
			os.Rename(old, dst)
			return err
		}
		os.RemoveAll(old)
		log.Printf("Email restored")
	}
	if what == "all" || what == "database" {
		for _, d := range dbs.Databases {
			f := filepath.Join(tmp, dumpRoot, s.ID, d+".sql")
			if _, err := os.Stat(f); err != nil {
				log.Printf("That backup has no copy of database %s; left as it is", d)
				continue
			}
			if err := dbImport(ctx, d, f); err != nil {
				return err
			}
			if u := filepath.Join(tmp, dumpRoot, s.ID, d+".user.json"); fileExists(u) {
				if err := dbUserRestore(ctx, d, u); err != nil {
					log.Printf("Database %s restored, but its user couldn't be: %v", d, err)
					continue
				}
			}
			log.Printf("Database %s restored", d)
		}
		for _, d := range dbs.PGDatabases {
			f := filepath.Join(tmp, dumpRoot, s.ID, d+".pgsql")
			if _, err := os.Stat(f); err != nil {
				log.Printf("That backup has no copy of database %s; left as it is", d)
				continue
			}
			// its role first: the database is made again owned by it
			if u := filepath.Join(tmp, dumpRoot, s.ID, d+".pguser.json"); fileExists(u) {
				if err := pgUserRestore(ctx, d, u); err != nil {
					log.Printf("The role of database %s couldn't be restored: %v", d, err)
				}
			}
			if err := pgImportTrusted(ctx, d, f); err != nil {
				return err
			}
			log.Printf("PostgreSQL database %s restored", d)
		}
	}
	return nil
}

func siteResponds(ctx context.Context, domain string) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1/", nil)
	req.Host = domain
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return fmt.Errorf("it answered with error %d", resp.StatusCode)
	}
	return nil
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
