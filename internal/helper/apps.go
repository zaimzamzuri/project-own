package helper

// Apps from the catalogue, run with Docker Compose. Each app has its own
// folder in /srv/own/apps/ID with its compose file and data; its services
// listen only on 127.0.0.1, behind the app's site in OpenLiteSpeed.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/projectownhq/own/internal/apps"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

const appsRoot = "/srv/own/apps"

var tzRe = regexp.MustCompile(`^[A-Za-z0-9_/+-]{1,40}$`)

type appArgs struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Port    int               `json:"port"`
	Domain  string            `json:"domain"`
	Secrets map[string]string `json:"secrets,omitempty"`
	// Your own apps: the compose file and its web service and port.
	Custom *apps.CustomSpec `json:"custom,omitempty"`
	// Game servers only.
	MemoryMB int               `json:"memoryMb,omitempty"`
	Options  map[string]string `json:"options,omitempty"`
	// SysUser is the app's site user: its containers run in that user's
	// slice, with the site's limits ("" for a game, which has no site).
	SysUser string `json:"sysUser,omitempty"`
}

// AppStatus is what the panel shows about an installed app.
type AppStatus struct {
	Running  bool     `json:"running"`
	Services []string `json:"services"` // "name: state"
	// Version is the version that's really here, for a catalogue app: a
	// restore may have brought an older one back.
	Version string `json:"version,omitempty"`
}

// AppUpdated is what an app's update did.
type AppUpdated struct {
	From    string `json:"from,omitempty"`
	Version string `json:"version"`
	Safety  string `json:"safetySnapshot,omitempty"`
}

func (a appArgs) check() (*apps.App, error) {
	if err := validate.ID(a.ID); err != nil {
		return nil, err
	}
	if a.Name == "custom" {
		if a.Custom == nil {
			return nil, errors.New("your own app needs its compose file")
		}
		if err := a.Custom.Check(); err != nil {
			return nil, err
		}
		if a.Port < 20000 || a.Port > 29999 {
			return nil, errors.New("app ports are between 20000 and 29999")
		}
		if err := validate.Domain(a.Domain); err != nil {
			return nil, err
		}
		if err := a.checkUser(); err != nil {
			return nil, err
		}
		return apps.CustomApp(*a.Custom, ""), nil // its compose file is checked once Docker has read it
	}
	app, err := apps.Get(a.Name)
	if err != nil {
		return nil, err
	}
	if g := app.Game; g != nil {
		// The panel picks a game's port so no app or site already has it
		// (Minecraft's own 25565 sits among the apps' ports). A game that uses
		// the server's own network has none: its ports are asked for later.
		if g.Discover {
			if a.Port != 0 {
				return nil, errors.New("this game picks its own ports")
			}
		} else if a.Port < 1024 || a.Port > 65535 {
			return nil, errors.New("a game server's port must be 1024 to 65535")
		}
		if a.Domain != "" {
			return nil, errors.New("a game server has no domain")
		}
		if _, err := g.CheckOptions(a.Options); err != nil {
			return nil, err
		}
		if g.MinHeapMB > 0 {
			total := meminfo()["MemTotal"] / 1024
			if a.MemoryMB < g.MinHeapMB || (total > 0 && a.MemoryMB > total-256) {
				return nil, fmt.Errorf("give it between %d MB and %d MB of memory", g.MinHeapMB, total-256)
			}
		}
		return app, nil
	}
	if a.Port < 20000 || a.Port > 29999 {
		return nil, errors.New("app ports are between 20000 and 29999")
	}
	if a.Domain != "" {
		if err := validate.Domain(a.Domain); err != nil {
			return nil, err
		}
	}
	if err := a.checkUser(); err != nil {
		return nil, err
	}
	return app, nil
}

// checkUser allows only a site user (own_...) as the app's.
func (a appArgs) checkUser() error {
	if a.SysUser != "" && (!strings.HasPrefix(a.SysUser, "own_") || validate.ID(strings.TrimPrefix(a.SysUser, "own_")) != nil) {
		return fmt.Errorf("unexpected system user %q", a.SysUser)
	}
	return nil
}

func appDir(id string) string { return filepath.Join(appsRoot, id) }

func compose(ctx context.Context, id string, timeout time.Duration, args ...string) (sysx.Result, error) {
	full := []string{"compose", "--project-name", "own-" + id, "--project-directory", appDir(id), "-f", filepath.Join(appDir(id), "compose.yaml")}
	if over := filepath.Join(appDir(id), appSliceFile); fileExists(over) {
		full = append(full, "-f", over)
	}
	full = append(full, args...)
	return sysx.Run(ctx, timeout, nil, "docker", full...)
}

func init() {
	register("app.install", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a appArgs
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		v, err := appInstall(ctx, a, log)
		return map[string]string{"version": v}, err
	})
	register("app.update", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a appArgs
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return appUpdate(ctx, a, log)
	})
	register("app.command", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			ID      string            `json:"id"`
			Name    string            `json:"name"`
			Options map[string]string `json:"options"`
			Command string            `json:"command"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		out, err := appCommand(ctx, a.ID, a.Name, a.Options, a.Command)
		return map[string]string{"output": out}, err
	})
	register("app.ports", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			ID      string            `json:"id"`
			Name    string            `json:"name"`
			Options map[string]string `json:"options"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		ports, err := appPorts(ctx, a.ID, a.Name, a.Options)
		return map[string][]string{"ports": ports}, err
	})
	register("app.secret", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Secret string `json:"secret"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		v, err := appSecret(a.ID, a.Name, a.Secret)
		return map[string]string{"value": v}, err
	})
	register("app.status", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := validate.ID(a.ID); err != nil {
			return nil, err
		}
		st := appStatus(ctx, a.ID)
		if raw, err := os.ReadFile(filepath.Join(appDir(a.ID), "compose.yaml")); err == nil {
			st.Version = apps.VersionIn(a.Name, raw)
		}
		return st, nil
	})
	register("app.logs", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := validate.ID(a.ID); err != nil {
			return nil, err
		}
		r, _ := compose(ctx, a.ID, time.Minute, "logs", "--no-color", "--tail", "80")
		return map[string]string{"logs": r.Output}, nil
	})
	register("app.remove", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			ID         string `json:"id"`
			DeleteData bool   `json:"deleteData"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := validate.ID(a.ID); err != nil {
			return nil, err
		}
		if _, err := os.Stat(filepath.Join(appDir(a.ID), "compose.yaml")); err == nil {
			images := composeImages(ctx, a.ID)
			r, err := compose(ctx, a.ID, 10*time.Minute, "down", "--remove-orphans")
			if err != nil {
				log.Raw(sysx.Tail(r.Output, 5))
				return nil, errors.New("couldn't stop the app")
			}
			// Its program files take gigabytes; reinstalling downloads them again.
			removeImages(ctx, images, nil)
		}
		if a.DeleteData {
			os.RemoveAll(appDir(a.ID))
			log.Printf("The app and its data are removed")
		} else {
			log.Printf("The app is stopped and removed; its data stays in %s", appDir(a.ID))
		}
		return nil, nil
	})
}

func haveDocker() bool {
	if _, err := exec.LookPath("docker"); err != nil {
		return false
	}
	r, err := sysx.Run(context.Background(), 20*time.Second, nil, "docker", "compose", "version")
	return err == nil && strings.Contains(r.Output, "version")
}

func serverTZ() string {
	if b, err := os.ReadFile("/etc/timezone"); err == nil && tzRe.MatchString(strings.TrimSpace(string(b))) {
		return strings.TrimSpace(string(b))
	}
	if t, err := os.Readlink("/etc/localtime"); err == nil {
		if i := strings.Index(t, "zoneinfo/"); i >= 0 && tzRe.MatchString(t[i+9:]) {
			return t[i+9:]
		}
	}
	return "UTC"
}

func appInstall(ctx context.Context, a appArgs, log *logBuf) (string, error) {
	app, err := a.check()
	if err != nil {
		return "", err
	}
	if !haveDocker() {
		if err := installPackages(ctx, []string{"docker"}, log); err != nil {
			return "", fmt.Errorf("couldn't install Docker: %w", err)
		}
	}
	dir := appDir(a.ID)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	// The secrets are saved apart from the compose file, so an update can
	// write a new compose file with the same passwords.
	secrets, _ := json.Marshal(a.Secrets)
	if err := writeFileAtomic(filepath.Join(dir, "secrets.json"), secrets, 0o600); err != nil {
		return "", err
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
	for sub, uid := range app.Folders {
		p := filepath.Join(dir, sub)
		os.MkdirAll(p, 0o750)
		os.Chown(p, uid, uid)
	}
	log.Printf("Downloading %s %s (this can take a few minutes the first time)", app.Title, app.Version)
	if err := pullApp(ctx, a.ID, app, log); err != nil {
		return "", err
	}
	return app.Version, startApp(ctx, a, app, log)
}

// customCompose has Docker Compose expand your own app's compose file
// (filling in its variables and resolving its paths), then holds the result
// to what an app may do. Compose runs with the helper's bare environment,
// so a compose file can't read anything from it through ${...}.
func customCompose(ctx context.Context, a appArgs) (string, error) {
	dir := appDir(a.ID)
	src := filepath.Join(dir, "compose.source.yaml")
	if err := writeFileAtomic(src, []byte(a.Custom.Compose), 0o600); err != nil {
		return "", err
	}
	out := filepath.Join(dir, "compose.expanded.json")
	defer os.Remove(out)
	r, err := sysx.Run(ctx, time.Minute, nil, "docker", "compose", "--project-name", "own-"+a.ID, "--project-directory", dir,
		"-f", src, "config", "--format", "json", "--output", out)
	if err != nil {
		return "", fmt.Errorf("Docker Compose couldn't read the compose file: %s", sysx.Tail(r.Output, 4))
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		return "", err
	}
	checked, err := apps.CheckCompose(raw, *a.Custom, dir, a.Port)
	if err != nil {
		return "", err
	}
	return string(checked), nil
}

// writeAppCompose writes the app's compose file from the catalogue and has
// Docker Compose check it.
func writeAppCompose(ctx context.Context, a appArgs, app *apps.App) error {
	in := apps.Install{ID: a.ID, Port: a.Port, Domain: a.Domain, Data: appDir(a.ID), Secrets: a.Secrets, TZ: serverTZ(), MemoryMB: a.MemoryMB}
	if app.Game != nil {
		in.Options, _ = app.Game.CheckOptions(a.Options) // checked already
	}
	text, err := app.Compose(in)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(appDir(a.ID), "compose.yaml"), text, 0o600); err != nil {
		return err
	}
	placeApp(ctx, a.ID, a.SysUser)
	if r, err := compose(ctx, a.ID, 30*time.Second, "config", "--quiet"); err != nil {
		return fmt.Errorf("the app's settings were refused: %s", sysx.Tail(r.Output, 3))
	}
	return nil
}

func pullApp(ctx context.Context, id string, app *apps.App, log *logBuf) error {
	if r, err := compose(ctx, id, 45*time.Minute, "pull", "--quiet"); err != nil {
		log.Raw(sysx.Tail(r.Output, 8))
		return fmt.Errorf("couldn't download %s: %s", app.Title, sysx.Tail(r.Output, 2))
	}
	return nil
}

// appUpdate moves an installed app to the version the app list has for it,
// keeping its data and secrets. The new version is downloaded while the old
// one runs on; if that fails, nothing has changed. Then a safety snapshot is
// taken, if there's room for one, and the new version starts. If it doesn't,
// the old one comes back with the data it had.
func appUpdate(ctx context.Context, a appArgs, log *logBuf) (*AppUpdated, error) {
	app, err := a.check()
	if err != nil {
		return nil, err
	}
	defer lockSite(a.ID)() // a backup of it waits, or this waits for one
	dir := appDir(a.ID)
	cur := filepath.Join(dir, "compose.yaml")
	old, err := os.ReadFile(cur)
	if err != nil {
		return nil, errors.New("this app isn't installed on the server")
	}
	if !app.Custom() {
		if app, _, err = apps.NextFor(a.Name, old); err != nil {
			return nil, err
		}
	}
	res := &AppUpdated{From: apps.VersionIn(a.Name, old), Version: app.Version}
	var saved map[string]string
	raw, err := os.ReadFile(filepath.Join(dir, "secrets.json"))
	if err != nil || json.Unmarshal(raw, &saved) != nil {
		return nil, errors.New("this app's saved passwords are missing, so it can't be updated safely")
	}
	// Saved secrets win; fresh ones only fill in any a newer version added.
	if a.Secrets == nil {
		a.Secrets = map[string]string{}
	}
	for k, v := range saved {
		a.Secrets[k] = v
	}
	merged, _ := json.Marshal(a.Secrets)
	if err := writeFileAtomic(filepath.Join(dir, "secrets.json"), merged, 0o600); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(cur+".previous", old, 0o600); err != nil {
		return nil, err
	}
	oldImages := composeImages(ctx, a.ID)
	write := func(text []byte) error {
		err := writeFileAtomic(cur, text, 0o600)
		placeApp(ctx, a.ID, a.SysUser)
		return err
	}
	if app.Custom() {
		checked, err := customCompose(ctx, a)
		if err != nil {
			return nil, err
		}
		app = apps.CustomApp(*a.Custom, checked)
	}
	if err := writeAppCompose(ctx, a, app); err != nil {
		write(old)
		return nil, err
	}
	log.Printf("Downloading %s %s", app.Title, app.Version)
	if err := pullApp(ctx, a.ID, app, log); err != nil {
		write(old)
		return nil, err
	}
	newImages := composeImages(ctx, a.ID)
	if why := noSnapshot(ctx, a.ID, app); why != "" {
		log.Printf("Going on without a safety snapshot: %s", why)
	} else {
		fresh, err := os.ReadFile(cur)
		if err != nil {
			return nil, err
		}
		log.Printf("Taking a safety snapshot first, so this can be undone")
		// it's of the app as it is; the new version starts it again
		write(old)
		if res.Safety, err = appSnapshot(ctx, a, app, "safety", false, log); err != nil {
			compose(context.WithoutCancel(ctx), a.ID, 5*time.Minute, "start")
			return nil, fmt.Errorf("the safety snapshot failed, so nothing was changed: %w", err)
		}
		if err := write(fresh); err != nil {
			// a full disk, say: the old file is still in its place
			compose(context.WithoutCancel(ctx), a.ID, 5*time.Minute, "start")
			return nil, err
		}
	}
	if err := startApp(ctx, a, app, log); err != nil {
		if res.Safety == "" {
			return nil, err
		}
		// also when the job ran out of time, or was stopped
		ctx := context.WithoutCancel(ctx)
		log.Printf("%s %s doesn't run (%v). Putting back what was there, with its data", app.Title, app.Version, err)
		if err2 := appPutBack(ctx, a, app, res.Safety, log); err2 != nil {
			return nil, fmt.Errorf("the update failed (%v), and so did putting it back (%v): safety snapshot %s has it as it was, in the app's backups", err, err2, res.Safety[:8])
		}
		removeImages(ctx, newImages, set(oldImages))
		return nil, fmt.Errorf("the new version doesn't run here, so %s is as it was before: %w", app.Title, err)
	}
	// The old version's images are no longer used.
	removeImages(ctx, oldImages, set(newImages))
	return res, nil
}

func set(list []string) map[string]bool {
	out := map[string]bool{}
	for _, x := range list {
		out[x] = true
	}
	return out
}

// appPutBack puts an app back as a snapshot has it and starts it.
func appPutBack(ctx context.Context, a appArgs, app *apps.App, snapshot string, log *logBuf) error {
	old, err := appSwapIn(ctx, a, app, snapshot, log)
	if err != nil {
		return err
	}
	if err := startApp(ctx, a, app, log); err != nil {
		return err
	}
	return os.RemoveAll(old)
}

// firstSnapshotMax is the most a first safety snapshot copies: the app is
// stopped meanwhile. Later ones only copy what changed.
const firstSnapshotMax = 10 << 30

// noSnapshot says why an app's update can't start with a safety snapshot,
// or "" if it can.
func noSnapshot(ctx context.Context, id string, app *apps.App) string {
	if !fileExists("/usr/bin/restic") {
		return "that needs Backups (restic), from Packages"
	}
	args := []string{"-s", "-B1", "--one-file-system"}
	for _, ex := range app.Backup.Exclude {
		args = append(args, "--exclude="+filepath.Join(appDir(id), ex))
	}
	r, _ := sysx.Run(ctx, 10*time.Minute, nil, "du", append(args, "--", appDir(id))...) // files may go while it looks
	lines := strings.Split(strings.TrimSpace(r.Output), "\n")
	size, _ := strconv.ParseInt(strings.SplitN(lines[len(lines)-1], "\t", 2)[0], 10, 64)
	os.MkdirAll(backupRoot, 0o700)
	var st syscall.Statfs_t
	if err := syscall.Statfs(backupRoot, &st); err != nil {
		return ""
	}
	free := int64(st.Bavail) * int64(st.Bsize)
	had := fileExists(filepath.Join(repoPath(id), "config"))
	switch {
	case free < 1<<30:
		return "the disk is almost full"
	case !had && size > free-(1<<30):
		return fmt.Sprintf("there's no room for one (its data is %s, and %s is free)", humanBytes(size), humanBytes(free))
	case !had && size > firstSnapshotMax:
		return fmt.Sprintf("its data is %s, and it would be stopped while all of it is copied. Back it up once, and later updates only copy what changed", humanBytes(size))
	}
	return ""
}

// composeImages lists the images an app's compose file uses.
func composeImages(ctx context.Context, id string) []string {
	r, err := compose(ctx, id, 30*time.Second, "config", "--images")
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(r.Output), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// removeImages deletes images, except those in keep. Docker refuses to
// delete one that another container still uses, which is what we want.
func removeImages(ctx context.Context, images []string, keep map[string]bool) {
	for _, img := range images {
		if !keep[img] && !strings.HasPrefix(img, "-") {
			sysx.Run(ctx, 2*time.Minute, nil, "docker", "image", "rm", img)
		}
	}
}

// startApp starts (or restarts with new settings) an app and waits until it
// answers.
func startApp(ctx context.Context, a appArgs, app *apps.App, log *logBuf) error {
	log.Printf("Starting %s", app.Title)
	if r, err := compose(ctx, a.ID, 15*time.Minute, "up", "--detach", "--remove-orphans"); err != nil {
		log.Raw(sysx.Tail(r.Output, 8))
		return fmt.Errorf("%s didn't start: %s", app.Title, sysx.Tail(r.Output, 2))
	}
	if app.Game != nil {
		return waitHealthy(ctx, a.ID, app, log)
	}
	// Wait until it answers; some apps take minutes on their first start.
	url := "http://127.0.0.1:" + strconv.Itoa(a.Port) + "/"
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	deadline := time.Now().Add(10 * time.Minute)
	before := appRestarts(ctx, a.ID)
	for try := 1; time.Now().Before(deadline); try++ {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if resp, err := client.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				log.Printf("%s is running", app.Title)
				return nil
			}
		}
		if try%5 == 0 {
			for c, n := range appRestarts(ctx, a.ID) {
				if n-before[c] >= tooManyRestarts {
					return fmt.Errorf("%s keeps stopping as it starts; its logs may say why", app.Title)
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return fmt.Errorf("%s started but didn't answer within 10 minutes; its logs may say why", app.Title)
}

// waitHealthy waits for a game server's own health check: the first start
// downloads the game and makes the world, which takes a few minutes.
func waitHealthy(ctx context.Context, id string, app *apps.App, log *logBuf) error {
	ready := "%s is ready for players"
	minutes := app.Game.StartMinutes
	if minutes == 0 {
		minutes = 15
	}
	switch {
	case app.Game.RelayKey != "":
		ready = "%s is running"
	case app.Game.Discover:
		log.Printf("Downloading and installing the game: a few minutes for small games, up to an hour for big ones")
	default:
		log.Printf("Downloading the game and making the world (a few minutes the first time)")
	}
	deadline := time.Now().Add(time.Duration(minutes) * time.Minute)
	for time.Now().Before(deadline) {
		r, _ := compose(ctx, id, time.Minute, "ps", "--all", "--format", "json")
		for _, c := range parseComposePS(r.Output) {
			if c.Service != app.Game.Service {
				continue
			}
			switch {
			case c.Health == "healthy" || (c.Health == "" && c.State == "running"):
				log.Printf(ready, app.Title)
				return nil
			case c.State == "exited" || c.State == "dead":
				return fmt.Errorf("%s stopped while starting; its logs say why", app.Title)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return fmt.Errorf("%s started but wasn't ready within %d minutes; its logs may say why", app.Title, minutes)
}

// tooManyRestarts is how often a container may stop while its app starts.
// Docker waits twice as long before each, so this many take about two
// minutes: enough for one that waits for its database that way.
const tooManyRestarts = 10

// appRestarts counts, for each of an app's containers, how often Docker has
// started it again after it stopped by itself.
func appRestarts(ctx context.Context, id string) map[string]int {
	out := map[string]int{}
	r, err := compose(ctx, id, 30*time.Second, "ps", "--all", "--quiet")
	ids := strings.Fields(r.Output)
	if err != nil || len(ids) == 0 {
		return out
	}
	r, err = sysx.Run(ctx, 30*time.Second, nil, "docker", append([]string{"inspect", "--format", "{{.Id}} {{.RestartCount}}"}, ids...)...)
	if err != nil {
		return out
	}
	for _, line := range strings.Split(r.Output, "\n") {
		if c, n, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			out[c], _ = strconv.Atoi(n)
		}
	}
	return out
}

// gameCommandRe is what a console command may contain: printable text on
// one line. It's passed to the game as one argument, never to a shell.
var gameCommandRe = regexp.MustCompile(`^[\x20-\x7e]{1,300}$`)

// appCommand sends a command to a game server's console and returns what
// it said.
func appCommand(ctx context.Context, id, name string, opts map[string]string, command string) (string, error) {
	if err := validate.ID(id); err != nil {
		return "", err
	}
	app, err := apps.Get(name)
	if err != nil {
		return "", err
	}
	if app.Game == nil || len(app.Game.Console) == 0 {
		return "", errors.New("this app has no console")
	}
	if opts, err = app.Game.CheckOptions(opts); err != nil {
		return "", err
	}
	command = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(command), "/"))
	if !gameCommandRe.MatchString(command) {
		return "", errors.New("a command is one line of plain text, up to 300 characters")
	}
	args := []string{"exec", "-T"}
	if app.Game.ExecUser != "" {
		args = append(args, "--user", app.Game.ExecUser)
	}
	args = append(append(args, app.Game.Service), app.ConsoleArgs(opts)...)
	r, err := compose(ctx, id, time.Minute, append(args, command)...)
	if err != nil {
		return "", fmt.Errorf("the server didn't take the command (is it running?): %s", sysx.Tail(r.Output, 2))
	}
	return strings.TrimSpace(r.Output), nil
}

// appSecret reads back one of an app's saved secrets, and only one meant
// to be shown again: a Riftline relay's key, which players need for its
// code. Passwords stay shown once.
func appSecret(id, name, secret string) (string, error) {
	if err := validate.ID(id); err != nil {
		return "", err
	}
	app, err := apps.Get(name)
	if err != nil {
		return "", err
	}
	if app.Game == nil || app.Game.RelayKey == "" || secret != app.Game.RelayKey {
		return "", errors.New("that secret isn't shown again")
	}
	var saved map[string]string
	raw, err := os.ReadFile(filepath.Join(appDir(id), "secrets.json"))
	if err != nil || json.Unmarshal(raw, &saved) != nil || saved[secret] == "" {
		return "", errors.New("this app's saved key is missing; reinstall it to make a new one")
	}
	return saved[secret], nil
}

// appPorts asks a game that uses the server's own network which ports it
// listens on, so the firewall can open them.
func appPorts(ctx context.Context, id, name string, opts map[string]string) ([]string, error) {
	if err := validate.ID(id); err != nil {
		return nil, err
	}
	app, err := apps.Get(name)
	if err != nil {
		return nil, err
	}
	if app.Game == nil || !app.Game.Discover {
		return nil, errors.New("this app's ports are fixed")
	}
	if opts, err = app.Game.CheckOptions(opts); err != nil {
		return nil, err
	}
	_, server, _ := apps.LGSMGame(opts["game"])
	args := []string{"exec", "-T"}
	if app.Game.ExecUser != "" {
		args = append(args, "--user", app.Game.ExecUser)
	}
	// Docker's health check can pass while LinuxGSM is still starting the
	// game, and after its first start LinuxGSM stops the game once to check
	// for updates, then starts it again. So wait for the end of that (its
	// "update will check every" line), then until it says the game runs.
	deadline := time.Now().Add(10 * time.Minute)
	for time.Now().Before(deadline) {
		lr, _ := compose(ctx, id, time.Minute, "logs", "--no-color", app.Game.Service)
		if strings.Contains(strings.ToLower(lr.Output), "update will check every") || strings.Contains(lr.Output, "UPDATE_CHECK") {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	var r sysx.Result
	for {
		r, err = compose(ctx, id, 2*time.Minute, append(args, app.Game.Service, "./"+server, "details")...)
		if lgsmStarted.MatchString(ansiRe.ReplaceAllString(r.Output, "")) || time.Now().After(deadline) {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
	ports := apps.LGSMPorts(ansiRe.ReplaceAllString(r.Output, ""))
	if len(ports) == 0 {
		if err == nil {
			err = errors.New("the game didn't say which ports it uses")
		}
		return nil, fmt.Errorf("couldn't read the game's ports: %v", err)
	}
	return ports, nil
}

var lgsmStarted = regexp.MustCompile(`(?m)^Status:\s+STARTED`)

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

func appStatus(ctx context.Context, id string) AppStatus {
	st := AppStatus{Services: []string{}}
	r, err := compose(ctx, id, time.Minute, "ps", "--all", "--format", "json")
	if err != nil {
		return st
	}
	running, total := 0, 0
	for _, c := range parseComposePS(r.Output) {
		total++
		if c.State == "running" {
			running++
		}
		s := c.Service + ": " + c.State
		if c.Health != "" {
			s += " (" + c.Health + ")"
		}
		st.Services = append(st.Services, s)
	}
	st.Running = total > 0 && running == total
	return st
}

type composeService struct {
	Service string
	State   string
	Health  string
}

// parseComposePS reads `docker compose ps --format json`: one object per
// line in current Compose, a single array in versions before 2.21.
func parseComposePS(out string) []composeService {
	out = strings.TrimSpace(out)
	var all []composeService
	if strings.HasPrefix(out, "[") {
		json.Unmarshal([]byte(out), &all)
	} else {
		for _, line := range strings.Split(out, "\n") {
			var c composeService
			if json.Unmarshal([]byte(line), &c) == nil {
				all = append(all, c)
			}
		}
	}
	kept := all[:0]
	for _, c := range all {
		if c.Service != "" {
			kept = append(kept, c)
		}
	}
	return kept
}
