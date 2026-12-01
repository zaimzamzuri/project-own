package helper

// Deploying a site from Git. Each deploy is a fresh shallow clone into its
// own release folder; the build runs as the site's own user (never root);
// then the site's public folder is switched to the new release in one step,
// so visitors never see a half-deployed site. The last few releases are
// kept for rollback. Files that must survive deploys (.env, uploads) live
// in a shared folder that each release links to.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
)

const keepReleases = 5

var (
	repoHTTPSRe  = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?/[A-Za-z0-9._~/-]+$`)
	repoSCPRe    = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._~/-]+$`)
	repoSSHRe    = regexp.MustCompile(`^ssh://[A-Za-z0-9._-]+@[A-Za-z0-9.-]+(:[0-9]{1,5})?/[A-Za-z0-9._~/-]+$`)
	branchRe     = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]{0,99}$`)
	relPathRe    = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	releaseRe    = regexp.MustCompile(`^([0-9]{8}-[0-9]{6}(-[0-9])?|before-git)$`)
	hasDotDotRe  = regexp.MustCompile(`(^|/)\.\.?(/|$)`)
	deployOutCap = 200
)

// DeploySpec is what to deploy and how.
type DeploySpec struct {
	Site   ols.Site `json:"site"`
	Repo   string   `json:"repo"`
	Branch string   `json:"branch"`
	WebDir string   `json:"webDir"` // folder in the repo the site serves; "" is the repo's top
	Build  string   `json:"build"`  // shell commands, run as the site's user
	Shared []string `json:"shared"` // paths kept between releases
}

// DeployResult describes a finished deploy.
type DeployResult struct {
	Release string `json:"release"`
	Commit  string `json:"commit"`
	Message string `json:"message"`
	Author  string `json:"author"`
}

// Releases lists a site's release folders, newest first.
type Releases struct {
	Current string   `json:"current"`
	List    []string `json:"list"`
}

// ValidateDeploy checks every field of a deploy spec (exported for the panel).
func ValidateDeploy(d DeploySpec) error {
	if !repoHTTPSRe.MatchString(d.Repo) && !repoSCPRe.MatchString(d.Repo) && !repoSSHRe.MatchString(d.Repo) {
		return errors.New("the repository must look like git@github.com:you/app.git or https://github.com/you/app.git (no passwords in the address)")
	}
	if !branchRe.MatchString(d.Branch) || strings.Contains(d.Branch, "..") {
		return errors.New("that isn't a valid branch name")
	}
	if d.WebDir != "" && (!relPathRe.MatchString(d.WebDir) || hasDotDotRe.MatchString(d.WebDir)) {
		return errors.New("the web folder must be a folder inside the repository, such as public or dist")
	}
	if len(d.Shared) > 20 {
		return errors.New("keep at most 20 shared paths")
	}
	for _, p := range d.Shared {
		if !relPathRe.MatchString(p) || hasDotDotRe.MatchString(p) || p == ".git" || strings.HasPrefix(p, ".git/") {
			return fmt.Errorf("%q isn't a valid shared path (use paths inside the repository, such as .env or storage)", p)
		}
	}
	if len(d.Build) > 4000 || strings.ContainsRune(d.Build, 0) {
		return errors.New("the build commands are too long")
	}
	return nil
}

func init() {
	register("deploy.key", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		key, err := deployKey(ctx, a.Site)
		return map[string]string{"publicKey": key}, err
	})
	register("deploy.run", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var d DeploySpec
		if err := decode(raw, &d); err != nil {
			return nil, err
		}
		return deployRun(ctx, d, log)
	})
	register("deploy.releases", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		return listReleases(a.Site), nil
	})
	register("deploy.switch", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site    ols.Site `json:"site"`
			Release string   `json:"release"`
			WebDir  string   `json:"webDir"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		if !releaseRe.MatchString(a.Release) {
			return nil, errors.New("pick a release from the list")
		}
		if a.WebDir != "" && (!relPathRe.MatchString(a.WebDir) || hasDotDotRe.MatchString(a.WebDir)) {
			return nil, errors.New("bad web folder")
		}
		web := a.WebDir
		if a.Release == "before-git" {
			web = ""
		}
		if err := switchRelease(ctx, a.Site, a.Release, web); err != nil {
			return nil, err
		}
		log.Printf("%s now serves release %s", a.Site.Domain, a.Release)
		if a.Site.RunsApp() {
			return nil, restartApp(ctx, a.Site, log)
		}
		return nil, nil
	})
}

func releasesDir(s ols.Site) string { return filepath.Join(s.Root(), "releases") }
func sharedDir(s ols.Site) string   { return filepath.Join(s.Root(), "shared") }
func deployKeyPath(s ols.Site) string {
	return filepath.Join(s.Root(), ".ssh", "deploy_key")
}

// asSite runs a program as the site's own user with a clean environment.
func asSite(ctx context.Context, s ols.Site, timeout time.Duration, dir string, env []string, name string, args ...string) (sysx.Result, error) {
	full := []string{"-u", s.SysUser, "--", "/usr/bin/env", "-i",
		"PATH=" + sitePath(s), "HOME=" + s.Root(), "LANG=C.UTF-8", "GIT_TERMINAL_PROMPT=0",
		"COMPOSER_HOME=" + filepath.Join(s.Root(), ".composer"), "COMPOSER_NO_INTERACTION=1",
		"npm_config_cache=" + filepath.Join(s.Root(), ".npm")}
	full = append(full, runtimeEnv(s)...)
	full = append(full, env...) // extra settings go before the program, so env sets them
	full = append(full, "/bin/sh", "-c", `cd "$0" && exec "$@"`, dir, name)
	full = append(full, args...)
	return sysx.Run(ctx, timeout, nil, "runuser", full...)
}

// buildScript reads settings from its standard input (NUL-separated
// NAME=value pairs), exports them, then runs the command. export takes each
// pair as it is: nothing in a value is expanded or run.
const buildScript = `cd "$0" || exit 1
while IFS= read -r -d '' kv; do export "$kv"; done
exec "$@"`

// asSiteWithSettings is asSite for an app's build: the app's own settings
// (DATABASE_URL, SECRET_KEY_BASE, ...) are there too, so migrations reach its
// database. They go in on standard input, never on a command line, where any
// user on the server could read them in the process list.
func asSiteWithSettings(ctx context.Context, s ols.Site, timeout time.Duration, dir string, settings map[string]string, name string, args ...string) (sysx.Result, error) {
	full := []string{"-u", s.SysUser, "--", "/usr/bin/env", "-i",
		"PATH=" + sitePath(s), "HOME=" + s.Root(), "LANG=C.UTF-8", "GIT_TERMINAL_PROMPT=0",
		"COMPOSER_HOME=" + filepath.Join(s.Root(), ".composer"), "COMPOSER_NO_INTERACTION=1",
		"npm_config_cache=" + filepath.Join(s.Root(), ".npm")}
	full = append(full, runtimeEnv(s)...)
	full = append(full, "/bin/bash", "-c", buildScript, dir, name)
	full = append(full, args...)
	return sysx.RunInput(ctx, timeout, settingsInput(settings), "runuser", full...)
}

// settingsInput is the settings as buildScript reads them, in name order.
func settingsInput(settings map[string]string) string {
	keys := make([]string, 0, len(settings))
	for k := range settings {
		if envKeyRe.MatchString(k) && !reservedEnv[k] && !strings.ContainsRune(settings[k], 0) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + settings[k] + "\x00")
	}
	return b.String()
}

// sitePath puts the site's PHP version first, so `php` and `composer` use
// it, or a Python site's own environment, so `pip` installs into it.
func sitePath(s ols.Site) string {
	p := "/usr/local/bin:/usr/bin:/bin"
	if s.Kind == "php" && s.PHPVersion != "" {
		p = phpBinDir(s.PHPVersion) + ":" + p
	}
	if s.RunsApp() {
		p = runtimePATH(s)
	}
	return p
}

func deployKey(ctx context.Context, s ols.Site) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	uid, gid, err := lookupIDs(s.SysUser)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(deployKeyPath(s))
	os.MkdirAll(dir, 0o700)
	os.Chown(dir, uid, gid)
	os.Chmod(dir, 0o700)
	if _, err := os.Stat(deployKeyPath(s)); err != nil {
		r, err := sysx.Run(ctx, 30*time.Second, nil, "ssh-keygen", "-q", "-t", "ed25519", "-N", "",
			"-C", "project-own deploy "+s.Domain, "-f", deployKeyPath(s))
		if err != nil {
			return "", fmt.Errorf("couldn't make a deploy key: %s", sysx.Tail(r.Output, 2))
		}
		for _, f := range []string{deployKeyPath(s), deployKeyPath(s) + ".pub"} {
			os.Chown(f, uid, gid)
		}
	}
	b, err := os.ReadFile(deployKeyPath(s) + ".pub")
	return strings.TrimSpace(string(b)), err
}

func ensureGit(ctx context.Context, log *logBuf) error {
	if _, err := exec.LookPath("git"); err == nil {
		return nil
	}
	log.Printf("Installing git")
	if err := aptUpdate(ctx, log); err != nil {
		return err
	}
	r, err := aptGet(ctx, 10*time.Minute, log, "install", "-y", "-q", "--no-install-recommends", "git", "openssh-client")
	if err != nil {
		log.Raw(sysx.Tail(r.Output, 5))
		return errors.New("couldn't install git")
	}
	return nil
}

func deployRun(ctx context.Context, d DeploySpec, log *logBuf) (DeployResult, error) {
	var res DeployResult
	if err := d.Site.Validate(); err != nil {
		return res, err
	}
	if err := ValidateDeploy(d); err != nil {
		return res, err
	}
	if err := ensureGit(ctx, log); err != nil {
		return res, err
	}
	uid, _, err := lookupIDs(d.Site.SysUser)
	if err != nil {
		return res, err
	}
	webG := webGID()
	if _, err := deployKey(ctx, d.Site); err != nil {
		return res, err
	}
	for _, dir := range []string{releasesDir(d.Site), sharedDir(d.Site)} {
		os.MkdirAll(dir, 0o750)
		os.Chown(dir, uid, webG)
		os.Chmod(dir, 0o750|os.ModeSetgid)
	}
	res.Release = time.Now().UTC().Format("20060102-150405")
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(releasesDir(d.Site), res.Release)); err != nil {
			break
		}
		res.Release = time.Now().UTC().Format("20060102-150405") + fmt.Sprintf("-%d", i%10)
	}
	rel := filepath.Join(releasesDir(d.Site), res.Release)
	sshCmd := "ssh -i " + deployKeyPath(d.Site) + " -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile=" +
		filepath.Join(d.Site.Root(), ".ssh", "known_hosts")
	log.Printf("Fetching %s (%s)", d.Repo, d.Branch)
	r, err := asSite(ctx, d.Site, 10*time.Minute, releasesDir(d.Site), []string{"GIT_SSH_COMMAND=" + sshCmd},
		"git", "clone", "--quiet", "--depth", "1", "--branch", d.Branch, "--single-branch", "--", d.Repo, res.Release)
	if err != nil {
		os.RemoveAll(rel)
		out := sysx.Tail(r.Output, 4)
		if strings.Contains(out, "Permission denied") || strings.Contains(out, "Could not read from remote") {
			out += " (Add this site's deploy key to the repository: on GitHub, Settings, Deploy keys.)"
		}
		return res, fmt.Errorf("couldn't fetch the code: %s", out)
	}
	if r, err := asSite(ctx, d.Site, time.Minute, rel, nil, "git", "log", "-1", "--format=%H%n%an%n%s"); err == nil {
		f := strings.SplitN(strings.TrimSpace(r.Output), "\n", 3)
		if len(f) == 3 {
			res.Commit, res.Author, res.Message = f[0], f[1], f[2]
		}
	}
	// The history stays out of the served folders (a public .git leaks code).
	os.RemoveAll(filepath.Join(rel, ".git"))
	log.Printf("Got %.12s: %s", res.Commit, res.Message)

	if err := linkShared(d.Site, rel, d.Shared, uid, webG); err != nil {
		os.RemoveAll(rel)
		return res, err
	}
	if strings.TrimSpace(d.Build) != "" {
		log.Printf("Building (as %s)", d.Site.SysUser)
		// An app's build sees the app's own settings, as the app does.
		var settings map[string]string
		if d.Site.RunsApp() {
			if err := ensureSecretKeyBase(d.Site, log); err != nil {
				os.RemoveAll(rel)
				return res, err
			}
			settings = readAppEnv(d.Site.ID)
		}
		r, err := asSiteWithSettings(ctx, d.Site, 20*time.Minute, rel, settings, "/bin/bash", "-e", "-o", "pipefail", "-c", d.Build)
		log.Raw(sysx.Tail(r.Output, deployOutCap))
		if err != nil {
			os.RemoveAll(rel)
			return res, fmt.Errorf("the build failed, so the site wasn't changed: %s", sysx.Tail(r.Output, 3))
		}
	}
	if fi, err := os.Stat(filepath.Join(rel, d.WebDir)); err != nil || !fi.IsDir() {
		os.RemoveAll(rel)
		return res, fmt.Errorf("the repository has no %q folder to serve, so the site wasn't changed", d.WebDir)
	}
	prev := listReleases(d.Site).Current
	if err := switchRelease(ctx, d.Site, res.Release, d.WebDir); err != nil {
		return res, err
	}
	// A Node.js or Python app starts again on the new code. If it won't,
	// the site goes back to the release that worked.
	if d.Site.RunsApp() {
		if err := restartApp(ctx, d.Site, log); err != nil {
			if prev == "" {
				return res, fmt.Errorf("the new code is in place, but %v", err)
			}
			log.Printf("The new version didn't start; going back to release %s", prev)
			if err2 := switchRelease(ctx, d.Site, prev, d.WebDir); err2 == nil {
				restartApp(ctx, d.Site, log)
			}
			os.RemoveAll(filepath.Join(releasesDir(d.Site), res.Release))
			return res, fmt.Errorf("the new version didn't start (%v), so the site is back on release %s", err, prev)
		}
	}
	pruneReleases(d.Site)
	log.Printf("Live: %s now serves release %s", d.Site.Domain, res.Release)
	return res, nil
}

// linkShared points each shared path in the release at the shared folder.
// The first deploy seeds the shared copy from the repository, if it has one.
func linkShared(s ols.Site, rel string, shared []string, uid, gid int) error {
	for _, p := range shared {
		inRel := filepath.Join(rel, p)
		inShared := filepath.Join(sharedDir(s), p)
		if _, err := os.Lstat(inShared); err != nil {
			os.MkdirAll(filepath.Dir(inShared), 0o750)
			if _, err := os.Lstat(inRel); err == nil {
				if err := os.Rename(inRel, inShared); err != nil {
					return fmt.Errorf("couldn't keep %s: %w", p, err)
				}
			} else if strings.Contains(filepath.Base(p), ".") {
				os.WriteFile(inShared, nil, 0o640) // a file such as .env
			} else {
				os.MkdirAll(inShared, 0o750) // a folder such as storage
			}
			chownTree(filepath.Join(sharedDir(s), strings.SplitN(p, "/", 2)[0]), uid, gid)
		}
		os.RemoveAll(inRel)
		os.MkdirAll(filepath.Dir(inRel), 0o750)
		target, _ := filepath.Rel(filepath.Dir(inRel), inShared)
		if err := os.Symlink(target, inRel); err != nil {
			return fmt.Errorf("couldn't link %s: %w", p, err)
		}
		os.Lchown(inRel, uid, gid)
	}
	return nil
}

func chownTree(root string, uid, gid int) {
	filepath.Walk(root, func(p string, _ os.FileInfo, err error) error {
		if err == nil {
			os.Lchown(p, uid, gid)
		}
		return nil
	})
}

// switchRelease points the site's public folder at a release in one step.
// The first time, the site's existing files become the "before-git" release.
func switchRelease(ctx context.Context, s ols.Site, release, webDir string) error {
	uid, _, err := lookupIDs(s.SysUser)
	if err != nil {
		return err
	}
	target := filepath.Join(releasesDir(s), release, webDir)
	if fi, err := os.Stat(target); err != nil || !fi.IsDir() {
		return fmt.Errorf("release %s isn't there any more", release)
	}
	pub := s.DocRoot()
	if fi, err := os.Lstat(pub); err == nil && fi.IsDir() {
		before := filepath.Join(releasesDir(s), "before-git")
		os.RemoveAll(before)
		if err := os.Rename(pub, before); err != nil {
			return fmt.Errorf("couldn't keep the site's current files: %w", err)
		}
	}
	rel, _ := filepath.Rel(s.Root(), target)
	tmp := filepath.Join(s.Root(), ".public-new")
	os.Remove(tmp)
	if err := os.Symlink(rel, tmp); err != nil {
		return err
	}
	os.Lchown(tmp, uid, webGID())
	if err := os.Rename(tmp, pub); err != nil {
		return err
	}
	// PHP caches compiled code by path; a graceful restart starts it fresh.
	sysx.Run(ctx, 2*time.Minute, nil, olsCtl, "restart")
	return nil
}

func listReleases(s ols.Site) Releases {
	out := Releases{List: []string{}}
	if t, err := os.Readlink(s.DocRoot()); err == nil {
		parts := strings.Split(filepath.ToSlash(t), "/")
		if len(parts) >= 2 && parts[0] == "releases" {
			out.Current = parts[1]
		}
	}
	entries, _ := os.ReadDir(releasesDir(s))
	for _, e := range entries {
		if e.IsDir() && releaseRe.MatchString(e.Name()) {
			out.List = append(out.List, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out.List)))
	return out
}

// pruneReleases keeps the newest few releases (and whichever is live).
func pruneReleases(s ols.Site) {
	r := listReleases(s)
	kept := 0
	for _, name := range r.List {
		if name == "before-git" || name == r.Current {
			continue
		}
		kept++
		if kept > keepReleases {
			os.RemoveAll(filepath.Join(releasesDir(s), name))
		}
	}
}
