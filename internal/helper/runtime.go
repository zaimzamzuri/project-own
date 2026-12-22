package helper

// Node.js and Python apps on a site. Each runs as a systemd service under
// the site's own Linux user, on a port inside the server that the site
// forwards to, and can only write to its own site folder. It restarts if it
// stops, and after each deploy.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

const (
	appEnvDir   = "/etc/own/app-env"   // each app's settings: root only, as they're often secrets
	appStartDir = "/etc/own/app-start" // each app's start script
	unitDir     = "/etc/systemd/system"
)

var envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// reservedEnv are set by Project OWN and can't be changed.
var reservedEnv = map[string]bool{"PORT": true, "HOST": true, "HOME": true, "PATH": true, "USER": true}

// AppState is how a site's app is doing.
type AppState struct {
	Installed bool      `json:"installed"` // the service exists
	State     string    `json:"state"`     // active, activating, failed, inactive
	Since     time.Time `json:"since,omitempty"`
	MemoryMB  int       `json:"memoryMb"`
	Restarts  int       `json:"restarts"`
}

func unitName(id string) string  { return "own-app-" + id + ".service" }
func unitPath(id string) string  { return filepath.Join(unitDir, unitName(id)) }
func startPath(id string) string { return filepath.Join(appStartDir, id+".sh") }
func envPath(id string) string   { return filepath.Join(appEnvDir, id+".env") }
func venvDir(s ols.Site) string  { return filepath.Join(s.Root(), "venv") }
func appHasUnit(id string) bool  { return fileExists(unitPath(id)) }

// randomHex is n random bytes, in hex.
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// gemHome is where a Ruby site's gems go: its own folder, so bundle install
// needs no root and sites never share gems.
func gemHome(s ols.Site) string { return filepath.Join(s.Root(), "gems") }

// runtimePATH puts a Python site's environment (or a Ruby site's gems), then
// the site's runtime version, before the server's own programs.
func runtimePATH(s ols.Site) string {
	p := "/usr/local/bin:/usr/bin:/bin"
	if b, ok := siteRuntime(s); ok {
		p = b.BinDir() + ":" + p
	}
	switch s.Kind {
	case "python":
		p = venvDir(s) + "/bin:" + p
	case "ruby":
		p = gemHome(s) + "/bin:" + p
	}
	return p
}

// runtimeEnv is what a site's app and its build commands need beyond PATH
// and HOME: for Ruby, where its gems go, and Rails and Rack in production.
func runtimeEnv(s ols.Site) []string {
	if s.Kind != "ruby" {
		return nil
	}
	return []string{"GEM_HOME=" + gemHome(s), "RACK_ENV=production", "RAILS_ENV=production",
		"RAILS_LOG_TO_STDOUT=1", "RAILS_SERVE_STATIC_FILES=1"}
}

// CheckStart checks a start command. It runs as the site's own user, which
// a site's managers can already do with build commands; it just mustn't
// break out of the script it's written into.
func CheckStart(start string) error {
	start = strings.TrimSpace(start)
	if start == "" {
		return errors.New("enter the command that starts the app, such as npm start")
	}
	if len(start) > 500 || strings.ContainsAny(start, "\n\r\x00") {
		return errors.New("the start command must be one line, up to 500 characters")
	}
	return nil
}

func appUnit(s ols.Site) string {
	return fmt.Sprintf(`# Written by Project OWN: runs %[1]s's app. Change it from the panel.
[Unit]
Description=Project OWN app: %[1]s
After=network.target mariadb.service valkey-server.service redis-server.service
StartLimitIntervalSec=300
StartLimitBurst=10

[Service]
Type=simple
User=%[2]s
Group=%[2]s
%[10]sUMask=0027
WorkingDirectory=%[3]s
Environment=PORT=%[4]d
Environment=HOST=127.0.0.1
Environment=HOME=%[5]s
Environment=PATH=%[6]s
Environment=NODE_ENV=production
Environment=GOTOOLCHAIN=local
%[9]sEnvironmentFile=-%[7]s
ExecStart=/bin/bash %[8]s
Restart=always
RestartSec=3
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=yes
ReadWritePaths=%[5]s
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictSUIDSGID=yes
RestrictNamespaces=yes
RestrictRealtime=yes
LockPersonality=yes
CapabilityBoundingSet=

[Install]
WantedBy=multi-user.target
`, s.Domain, s.SysUser, s.DocRoot(), s.ProxyPort, s.Root(), runtimePATH(s), envPath(s.ID), startPath(s.ID), unitEnv(s), siteSlice(s))
}

func unitEnv(s ols.Site) string {
	var b strings.Builder
	for _, kv := range runtimeEnv(s) {
		b.WriteString("Environment=" + kv + "\n")
	}
	return b.String()
}

func startScript(s ols.Site, start string) string {
	return fmt.Sprintf("#!/bin/bash\n# Written by Project OWN: how %s's app starts. Change it from the panel.\ncd %s || exit 1\nexec %s\n",
		s.Domain, s.DocRoot(), strings.TrimSpace(start))
}

func init() {
	register("runtime.apply", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site  ols.Site `json:"site"`
			Start string   `json:"start"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, runtimeApply(ctx, a.Site, a.Start, log)
	})
	register("runtime.control", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
			Do   string   `json:"do"` // restart or stop
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := checkAppSite(a.Site); err != nil {
			return nil, err
		}
		switch a.Do {
		case "restart":
			return nil, restartApp(ctx, a.Site, log)
		case "stop":
			r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "stop", unitName(a.Site.ID))
			if err != nil {
				return nil, fmt.Errorf("couldn't stop it: %s", sysx.Tail(r.Output, 2))
			}
			log.Printf("Stopped. It starts again after the next deploy, or when you click Start.")
			return nil, nil
		}
		return nil, errors.New("restart or stop")
	})
	register("runtime.status", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := checkAppSite(a.Site); err != nil {
			return nil, err
		}
		return appStatusOf(ctx, a.Site.ID), nil
	})
	register("runtime.logs", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := checkAppSite(a.Site); err != nil {
			return nil, err
		}
		r, _ := sysx.Run(ctx, 30*time.Second, nil, "journalctl", "--unit", unitName(a.Site.ID), "--lines", "200", "--no-pager", "--output", "short-iso")
		return map[string]string{"logs": r.Output}, nil
	})
	register("runtime.env.get", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := checkAppSite(a.Site); err != nil {
			return nil, err
		}
		return readAppEnv(a.Site.ID), nil
	})
	register("runtime.env.set", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site ols.Site          `json:"site"`
			Env  map[string]string `json:"env"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := checkAppSite(a.Site); err != nil {
			return nil, err
		}
		if err := writeAppEnv(a.Site.ID, a.Env); err != nil {
			return nil, err
		}
		log.Printf("Settings saved")
		if appHasUnit(a.Site.ID) && appHasCode(a.Site) {
			return nil, restartApp(ctx, a.Site, log)
		}
		return nil, nil
	})
	register("runtime.remove", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := validate.ID(a.ID); err != nil {
			return nil, err
		}
		return nil, runtimeRemove(ctx, a.ID, log)
	})
}

func checkAppSite(s ols.Site) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if !s.RunsApp() {
		return errors.New("this site doesn't run an app")
	}
	return nil
}

// appHasCode says whether the site has more than the welcome page, so
// starting the app makes sense.
func appHasCode(s ols.Site) bool {
	entries, _ := os.ReadDir(s.DocRoot())
	for _, e := range entries {
		if e.Name() != "index.html" {
			return true
		}
	}
	return false
}

// ensureSecretKeyBase gives a Ruby site its own secret key, once, kept with
// its other settings (root only): Rails won't start, or build its assets,
// in production without one.
func ensureSecretKeyBase(s ols.Site, log *logBuf) error {
	if s.Kind != "ruby" {
		return nil
	}
	env := readAppEnv(s.ID)
	if env["SECRET_KEY_BASE"] != "" {
		return nil
	}
	env["SECRET_KEY_BASE"] = randomHex(64)
	if err := writeAppEnv(s.ID, env); err != nil {
		return err
	}
	log.Printf("Made the app a secret key (SECRET_KEY_BASE, in its settings) for Rails")
	return nil
}

// runtimeApply writes the app's service and start script, makes a Python
// site's virtual environment, and (re)starts the app if it has code.
func runtimeApply(ctx context.Context, s ols.Site, start string, log *logBuf) error {
	if err := checkAppSite(s); err != nil {
		return err
	}
	if err := CheckStart(start); err != nil {
		return err
	}
	build, own := siteRuntime(s)
	if own {
		if err := ensureRuntime(ctx, build, log); err != nil {
			return err
		}
	}
	switch {
	case s.Kind == "node" && !own:
		if !fileExists("/usr/bin/node") {
			return errors.New("Node.js isn't installed; install it from Packages, or choose a Node.js version for the site")
		}
	case s.Kind == "ruby":
		if !own && (!fileExists("/usr/bin/ruby") || !fileExists("/usr/bin/bundle")) {
			return errors.New("Ruby isn't installed; install it from Packages, or choose a Ruby version for the site")
		}
		if err := ensureSecretKeyBase(s, log); err != nil {
			return err
		}
	case s.Kind == "python":
		python := "/usr/bin/python3"
		if own {
			python = filepath.Join(build.BinDir(), "python3")
		} else if !fileExists(python) {
			return errors.New("Python isn't installed; install it from Packages, or choose a Python version for the site")
		}
		// A venv belongs to one Python: make it again when the version changes.
		mark := filepath.Join(venvDir(s), ".own-python")
		if b, _ := os.ReadFile(mark); fileExists(filepath.Join(venvDir(s), "bin", "python")) && strings.TrimSpace(string(b)) != python && len(b) > 0 {
			log.Printf("The Python version changed: making the site's environment again (deploy again, or pip install, to put its packages back)")
			os.RemoveAll(venvDir(s))
		}
		if !fileExists(filepath.Join(venvDir(s), "bin", "python")) {
			log.Printf("Making the site's Python environment (venv)")
			if r, err := asSite(ctx, s, 5*time.Minute, s.Root(), nil, python, "-m", "venv", venvDir(s)); err != nil {
				return fmt.Errorf("couldn't make the Python environment: %s", sysx.Tail(r.Output, 3))
			}
			if r, err := asSite(ctx, s, time.Minute, s.Root(), nil, "/bin/sh", "-c", "printf '%s\n' \"$1\" > \"$2\"", "sh", python, mark); err != nil {
				log.Printf("(couldn't note the venv's Python: %s)", sysx.Tail(r.Output, 1))
			}
		}
	}
	for _, d := range []string{appStartDir, appEnvDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	// The start script is read by bash as the site's user, so it's readable,
	// but kept where the site can't change it.
	os.Chmod(appStartDir, 0o755)
	if err := writeFileAtomic(startPath(s.ID), []byte(startScript(s, start)), 0o644); err != nil {
		return err
	}
	if err := writeFileAtomic(unitPath(s.ID), []byte(appUnit(s)), 0o644); err != nil {
		return err
	}
	if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload"); err != nil {
		return fmt.Errorf("couldn't load the app's service: %s", sysx.Tail(r.Output, 2))
	}
	if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", unitName(s.ID)); err != nil {
		return fmt.Errorf("couldn't turn the app's service on: %s", sysx.Tail(r.Output, 2))
	}
	if !appHasCode(s) {
		log.Printf("Ready to run. Deploy the app from Git or upload it, and it starts")
		return nil
	}
	return restartApp(ctx, s, log)
}

// restartApp starts the app again and says whether it stayed up.
func restartApp(ctx context.Context, s ols.Site, log *logBuf) error {
	_, err := restartAppFor(ctx, s, 20, log)
	return err
}

// restartAppFor starts the app again and watches how it does, looking once a
// second, up to looks times: whether it answers, or an error if it doesn't
// stay up.
func restartAppFor(ctx context.Context, s ols.Site, looks int, log *logBuf) (answers bool, err error) {
	if !appHasUnit(s.ID) {
		return false, nil
	}
	sysx.Run(ctx, 30*time.Second, nil, "systemctl", "reset-failed", unitName(s.ID))
	if r, err := sysx.Run(ctx, 2*time.Minute, nil, "systemctl", "restart", unitName(s.ID)); err != nil {
		return false, fmt.Errorf("the app didn't start: %s", sysx.Tail(r.Output, 2))
	}
	answers, err = watchApp(looks, s.Worker, func() error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
			return nil
		}
	}, func() AppState { return appStatusOf(ctx, s.ID) }, func() bool { return portAnswers(s.ProxyPort) })
	switch {
	case err != nil:
		return false, err
	case answers && s.Worker:
		log.Printf("The app is running")
	case answers:
		log.Printf("The app is running on port %d", s.ProxyPort)
	default:
		log.Printf("The app is running, but isn't answering on port %d yet. It should listen on the port in $PORT", s.ProxyPort)
	}
	return answers, nil
}

// steadyLooks is how many looks in a row an app has to be up at to be called
// running when nothing answers for it.
const steadyLooks = 5

// watchApp says how an app does once it's started: whether it answers (a
// worker, which has no website, does by staying up), or an error if it doesn't
// stay up. systemd starts an app that stopped again 3 seconds later, and each
// time it's "active" for a moment, so that alone says nothing: it only counts
// while the app hasn't stopped since the look before.
func watchApp(looks int, worker bool, pause func() error, status func() AppState, answers func() bool) (bool, error) {
	var st AppState
	steady := 0
	for ; looks > 0; looks-- {
		if err := pause(); err != nil {
			return false, err
		}
		restarts := st.Restarts
		st = status()
		if st.State == "active" && st.Restarts == restarts {
			steady++
		} else {
			steady = 0
		}
		if worker && steady >= steadyLooks || !worker && st.State == "active" && answers() {
			return true, nil
		}
		if st.State == "failed" || st.Restarts > 1 { // stopping once can be chance
			return false, errAppStops
		}
	}
	if steady < steadyLooks {
		return false, errAppStops
	}
	return false, nil
}

var errAppStops = errors.New("the app stopped right after starting; its log says why")

func portAnswers(port int) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func appStatusOf(ctx context.Context, id string) AppState {
	st := AppState{Installed: appHasUnit(id), State: "inactive"}
	if !st.Installed {
		return st
	}
	r, _ := sysx.Run(ctx, 20*time.Second, nil, "systemctl", "show", unitName(id),
		"--property", "ActiveState,ActiveEnterTimestampMonotonic,MemoryCurrent,NRestarts,ActiveEnterTimestamp")
	for _, line := range strings.Split(r.Output, "\n") {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "ActiveState":
			st.State = v
		case "MemoryCurrent":
			if n, err := strconv.ParseUint(v, 10, 64); err == nil {
				st.MemoryMB = int(n >> 20)
			}
		case "NRestarts":
			st.Restarts, _ = strconv.Atoi(v)
		case "ActiveEnterTimestamp":
			if t, err := time.Parse("Mon 2006-01-02 15:04:05 MST", v); err == nil {
				st.Since = t.UTC()
			}
		}
	}
	return st
}

func readAppEnv(id string) map[string]string {
	b, err := os.ReadFile(envPath(id))
	if err != nil {
		return map[string]string{}
	}
	return parseAppEnv(string(b))
}

// writeAppEnv writes the app's settings in systemd's EnvironmentFile form:
// one KEY="value" per line, with quotes and backslashes escaped.
func writeAppEnv(id string, env map[string]string) error {
	text, err := formatAppEnv(env)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(appEnvDir, 0o700); err != nil {
		return err
	}
	return writeFileAtomic(envPath(id), []byte(text), 0o600)
}

// formatAppEnv checks the settings and writes them out.
func formatAppEnv(env map[string]string) (string, error) {
	if len(env) > 100 {
		return "", errors.New("up to 100 settings")
	}
	keys := make([]string, 0, len(env))
	for k, v := range env {
		if !envKeyRe.MatchString(k) {
			return "", fmt.Errorf("%q isn't a valid name: use letters, digits and _", k)
		}
		if reservedEnv[k] {
			return "", fmt.Errorf("%s is set by Project OWN", k)
		}
		if len(v) > 4096 || strings.ContainsAny(v, "\n\r\x00") {
			return "", fmt.Errorf("the value of %s must be one line, up to 4096 characters", k)
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# Written by Project OWN: this app's settings. Change them from the panel.\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s\n", k, quoteEnv(env[k]))
	}
	return b.String(), nil
}

// parseAppEnv reads what formatAppEnv wrote.
func parseAppEnv(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && envKeyRe.MatchString(k) {
			out[k] = unquoteEnv(v)
		}
	}
	return out
}

func quoteEnv(v string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(v) + `"`
}

func unquoteEnv(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		v = v[1 : len(v)-1]
		r := strings.NewReplacer(`\\`, `\`, `\"`, `"`)
		return r.Replace(v)
	}
	return v
}

// runtimeRemove stops the app and removes its service and settings.
func runtimeRemove(ctx context.Context, id string, log *logBuf) error {
	if !appHasUnit(id) && !fileExists(envPath(id)) {
		return nil
	}
	sysx.Run(ctx, time.Minute, nil, "systemctl", "disable", "--now", unitName(id))
	os.Remove(unitPath(id))
	os.Remove(startPath(id))
	os.Remove(envPath(id))
	sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload")
	sysx.Run(ctx, 30*time.Second, nil, "systemctl", "reset-failed", unitName(id))
	log.Printf("The app's service is removed")
	return nil
}
