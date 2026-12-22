package helper

// One-click PHP apps (package phpapps): the official release, checked
// against its pinned SHA-256, unpacked into an empty PHP site as the site's
// own user, then installed with its own command-line installer. The
// installer's arguments, which hold passwords, reach it on standard input
// through a small PHP wrapper, never on a command line, where any user on
// the server could read them in the process list.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/phpapps"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

const phpAppCache = "/var/cache/own/phpapps"

// The wrapper reads {"script", "dir", "args"} from standard input.
const phpRunWrapper = `<?php
// Written by Project OWN for one moment: runs an installer with arguments
// read from standard input, so passwords never appear in the process list.
$in = json_decode(stream_get_contents(STDIN), true);
$argv = array_merge([$in['script']], $in['args']);
$argc = count($argv);
$_SERVER['argv'] = $GLOBALS['argv'] = $argv;
$_SERVER['argc'] = $GLOBALS['argc'] = $argc;
chdir($in['dir']);
require $in['script'];
`

type phpAppArgs struct {
	Site  ols.Site `json:"site"`
	App   string   `json:"app"`
	Title string   `json:"title"`
	Email string   `json:"email"`
	// The admin account's password, and the database made for the app.
	Password string `json:"password"`
	DBName   string `json:"dbName"`
	DBUser   string `json:"dbUser"`
	DBPass   string `json:"dbPass"`
}

func init() {
	register("phpapp.install", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a phpAppArgs
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		defer lockSite(a.Site.ID)()
		return phpAppInstall(ctx, a, log)
	})
}

func (a phpAppArgs) check() (phpapps.App, phpapps.Build, error) {
	if err := a.Site.Validate(); err != nil {
		return phpapps.App{}, phpapps.Build{}, err
	}
	if a.Site.Kind != "php" {
		return phpapps.App{}, phpapps.Build{}, errors.New("PHP apps go on a PHP site")
	}
	app, build, err := phpapps.Get(a.App)
	if err != nil {
		return app, build, err
	}
	if phpLess(a.Site.PHPVersion, app.MinPHP) {
		return app, build, fmt.Errorf("%s needs PHP %s or newer; this site has PHP %s (change it on the site's page first)", app.Title, app.MinPHP, a.Site.PHPVersion)
	}
	if strings.ContainsAny(a.Title, "\x00\r\n") || len(a.Title) == 0 || len(a.Title) > 80 {
		return app, build, errors.New("give the site a title (one line, up to 80 characters)")
	}
	if !strings.Contains(a.Email, "@") || len(a.Email) > 120 || strings.ContainsAny(a.Email, " \x00\r\n") {
		return app, build, errors.New("give an email address for the admin account")
	}
	if len(a.Password) < 16 || strings.ContainsAny(a.Password, "\x00\r\n") {
		return app, build, errors.New("the admin password must be at least 16 characters")
	}
	if err := validate.DBName(a.DBName); err != nil {
		return app, build, err
	}
	if err := validate.DBName(a.DBUser); err != nil {
		return app, build, err
	}
	if len(a.DBPass) < 16 {
		return app, build, errors.New("bad database password")
	}
	return app, build, nil
}

func phpLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 2; i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}

// docrootEmpty says whether a site's folder has nothing but the welcome page.
func docrootEmpty(s ols.Site) bool {
	entries, _ := os.ReadDir(s.DocRoot())
	for _, e := range entries {
		if e.Name() != "index.html" {
			return false
		}
	}
	return true
}

func phpAppInstall(ctx context.Context, a phpAppArgs, log *logBuf) (any, error) {
	app, build, err := a.check()
	if err != nil {
		return nil, err
	}
	s := a.Site
	if !docrootEmpty(s) {
		return nil, fmt.Errorf("%s's folder isn't empty: install %s on a new site, or empty its public folder first", s.Domain, app.Title)
	}
	php := phpCLI(s.PHPVersion)
	if !fileExists(php) {
		return nil, fmt.Errorf("PHP %s isn't installed", s.PHPVersion)
	}
	if err := os.MkdirAll(phpAppCache, 0o700); err != nil {
		return nil, err
	}
	archive := filepath.Join(phpAppCache, app.Name+"-"+build.Version+"."+app.Format)
	if sha256File(archive) != build.SHA256 {
		log.Printf("Downloading %s %s", app.Title, build.Version)
		if err := downloadChecked(ctx, build.URL, archive, build.SHA256); err != nil {
			os.Remove(archive)
			return nil, fmt.Errorf("couldn't download %s: %w", app.Title, err)
		}
	}
	log.Printf("Unpacking %s into %s", app.Title, s.Domain)
	tmp := filepath.Join(s.Root(), ".own-unpack")
	os.RemoveAll(tmp)
	defer os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return nil, err
	}
	switch app.Format {
	case "zip":
		if err := unzip(archive, tmp, app.Strip); err != nil {
			return nil, err
		}
	default:
		if app.Format == "tar.bz2" && !fileExists("/usr/bin/bzip2") && !fileExists("/bin/bzip2") {
			if err := aptTool(ctx, "bzip2", log); err != nil {
				return nil, fmt.Errorf("couldn't install bzip2, which unpacks %s: %w", app.Title, err)
			}
		}
		if r, err := sysx.Run(ctx, 10*time.Minute, nil, "tar", "-xf", archive, "-C", tmp, "--no-same-owner",
			fmt.Sprintf("--strip-components=%d", app.Strip)); err != nil {
			return nil, fmt.Errorf("couldn't unpack %s: %s", app.Title, sysx.Tail(r.Output, 3))
		}
	}
	placed, err := placePHPApp(app, s.Domain, s.Root(), s.DocRoot(), tmp)
	if err != nil {
		return nil, err
	}
	// The site's user owns the files; the web server reads them through its
	// group, as with every site (see prepareSite).
	if r, err := sysx.Run(ctx, 5*time.Minute, nil, "chown", append([]string{"-R", "-h", s.SysUser + ":" + ols.WebGroup, "--"}, placed...)...); err != nil {
		return nil, fmt.Errorf("couldn't give the files to the site: %s", sysx.Tail(r.Output, 2))
	}

	url := validate.SiteURL(s.Domain)
	out := map[string]string{"url": url + "/", "user": "admin", "version": build.Version}
	run := func(script string, args ...string) error {
		return runPHPWrapped(ctx, s, php, s.DocRoot(), script, args, log)
	}
	switch app.Name {
	case "wordpress":
		cli, err := ensureWPCLI(ctx, log)
		if err != nil {
			return nil, err
		}
		log.Printf("Setting WordPress up")
		if err := run(cli, "config", "create", "--path="+s.DocRoot(), "--dbname="+a.DBName, "--dbuser="+a.DBUser, "--dbpass="+a.DBPass,
			"--dbhost=localhost", "--skip-check"); err != nil {
			return nil, err
		}
		if err := run(cli, "core", "install", "--path="+s.DocRoot(), "--url="+url, "--title="+a.Title, "--admin_user=admin",
			"--admin_password="+a.Password, "--admin_email="+a.Email, "--skip-email"); err != nil {
			return nil, err
		}
		// WordPress guesses its address from where its installer runs, which
		// is the site's folder above public: say it outright
		for _, opt := range []string{"siteurl", "home"} {
			if err := run(cli, "option", "update", opt, url, "--path="+s.DocRoot()); err != nil {
				return nil, err
			}
		}
		out["admin"] = url + "/wp-admin/"
		tune := []string{"wp-file-edit", "wp-revisions", "wp-pingbacks", "wp-cron"}
		if activeWeb() == pkgs.OpenLiteSpeed {
			tune = append(tune, "wp-cache") // LiteSpeed Cache needs OpenLiteSpeed
		}
		tuneNewApp(ctx, s, tune, log)
		out["cron"] = "wordpress"
	case "joomla":
		log.Printf("Setting Joomla up")
		if err := run(filepath.Join(s.DocRoot(), "installation", "joomla.php"), "install", "--site-name="+a.Title,
			"--admin-user=Administrator", "--admin-username=admin", "--admin-password="+a.Password, "--admin-email="+a.Email,
			"--db-type=mysqli", "--db-host=localhost", "--db-user="+a.DBUser, "--db-pass="+a.DBPass, "--db-name="+a.DBName,
			"--db-prefix=own_", "--db-encryption=0"); err != nil {
			return nil, err
		}
		os.RemoveAll(filepath.Join(s.DocRoot(), "installation"))
		out["admin"] = url + "/administrator/"
	case "mediawiki":
		log.Printf("Setting MediaWiki up")
		if err := run(filepath.Join(s.DocRoot(), "maintenance", "run.php"), "install", "--dbtype=mysql", "--dbserver=localhost",
			"--dbname="+a.DBName, "--dbuser="+a.DBUser, "--dbpass="+a.DBPass, "--server="+url, "--scriptpath=", "--lang=en",
			"--pass="+a.Password, "--confpath="+s.DocRoot(), a.Title, "admin"); err != nil {
			return nil, err
		}
		out["admin"] = url + "/index.php?title=Special:UserLogin"
		tuneNewApp(ctx, s, []string{"mw-cron"}, log)
		out["cron"] = "mediawiki"
	case "nextcloud":
		data := filepath.Join(s.Root(), "nextcloud-data")
		if err := os.MkdirAll(data, 0o750); err != nil {
			return nil, err
		}
		sysx.Run(ctx, time.Minute, nil, "chown", s.SysUser+":"+s.SysUser, data)
		log.Printf("Setting Nextcloud up (this takes a minute or two)")
		occ := filepath.Join(s.DocRoot(), "occ")
		if err := run(occ, "maintenance:install", "--database=mysql", "--database-host=localhost", "--database-name="+a.DBName,
			"--database-user="+a.DBUser, "--database-pass="+a.DBPass, "--admin-user=admin", "--admin-pass="+a.Password, "--data-dir="+data); err != nil {
			return nil, err
		}
		for _, set := range [][]string{{"trusted_domains", "1", "--value=" + s.Domain}, {"overwrite.cli.url", "--value=" + url}, {"overwriteprotocol", "--value=" + validate.Scheme(s.Domain)}} {
			if err := run(occ, append([]string{"config:system:set"}, set...)...); err != nil {
				return nil, err
			}
		}
		out["admin"] = url + "/"
		tuneNewApp(ctx, s, []string{"nc-cron"}, log)
		out["cron"] = "nextcloud"
		out["phpMemoryMb"] = "512"
	case "venturi":
		// Venturi's own command-line installer, with the values on standard
		// input through the wrapper like every app's. It writes config.php
		// beside public/, and its owner signs in with the email address.
		log.Printf("Setting Venturi up")
		if err := runPHPWrapped(ctx, s, php, s.Root(), filepath.Join(s.Root(), "venturi"), []string{"install", "--url=" + url,
			"--db-host=localhost", "--db-name=" + a.DBName, "--db-user=" + a.DBUser, "--db-pass=" + a.DBPass,
			"--name=Owner", "--email=" + a.Email, "--password=" + a.Password, "--store=" + a.Title}, log); err != nil {
			return nil, err
		}
		out["user"] = strings.ToLower(a.Email)
		out["admin"] = url + "/studio/login"
		// emails, ad events, webhooks and reminders go out every minute
		out["cron"] = "venturi"
	default:
		// Finished in the browser: the files and the database are ready.
		out["finish"] = "browser"
		out["admin"] = url + "/"
	}
	log.Printf("%s is installed on %s", app.Title, s.Domain)
	return out, nil
}

// placePHPApp moves an unpacked app from tmp into a site (its folder root, and
// root's public folder docroot), and returns the paths it placed (for
// chown). Most apps go into the public folder whole. Venturi keeps its code,
// settings and data beside the public folder, out of the web server's
// reach: its public/ goes into the site's public folder, the rest into the
// site's folder, which mustn't have any of those names already.
func placePHPApp(app phpapps.App, domain, root, docroot, tmp string) ([]string, error) {
	type move struct{ from, to string }
	var moves []move
	entries, err := os.ReadDir(tmp)
	if err != nil {
		return nil, err
	}
	if app.Name != "venturi" {
		for _, e := range entries {
			moves = append(moves, move{filepath.Join(tmp, e.Name()), filepath.Join(docroot, e.Name())})
		}
	} else {
		pub, err := os.ReadDir(filepath.Join(tmp, "public"))
		if err != nil || !fileExists(filepath.Join(tmp, "venturi")) {
			return nil, errors.New("the Venturi download doesn't look like Venturi")
		}
		for _, e := range entries {
			n := e.Name()
			if n == "public" {
				continue
			}
			if siteOwn[n] || strings.HasPrefix(n, ".own-") {
				return nil, fmt.Errorf("the Venturi download has %s, a name the site keeps for itself", n)
			}
			if _, err := os.Lstat(filepath.Join(root, n)); err == nil {
				return nil, fmt.Errorf("%s's folder already has %s: install Venturi on a new site", domain, n)
			}
			moves = append(moves, move{filepath.Join(tmp, n), filepath.Join(root, n)})
		}
		for _, e := range pub {
			moves = append(moves, move{filepath.Join(tmp, "public", e.Name()), filepath.Join(docroot, e.Name())})
		}
	}
	os.Remove(filepath.Join(docroot, "index.html"))
	placed := []string{docroot}
	for _, m := range moves {
		if err := os.Rename(m.from, m.to); err != nil {
			return nil, err
		}
		if filepath.Dir(m.to) == root {
			placed = append(placed, m.to)
		}
	}
	return placed, nil
}

// runPHPWrapped runs a PHP script as the site's user with its arguments on
// standard input (see phpRunWrapper).
func runPHPWrapped(ctx context.Context, s ols.Site, php, dir, script string, args []string, log *logBuf) error {
	wrapper := filepath.Join(s.Root(), ".own-run.php")
	if err := writeFileAtomic(wrapper, []byte(phpRunWrapper), 0o644); err != nil {
		return err
	}
	defer os.Remove(wrapper)
	in, _ := json.Marshal(map[string]any{"script": script, "dir": dir, "args": args})
	r, err := asSiteInput(ctx, s, 20*time.Minute, dir, string(in), php, "-d", "memory_limit=512M", wrapper)
	if err != nil {
		log.Raw(sysx.Tail(r.Output, 12))
		return fmt.Errorf("the installer stopped: %s", sysx.Tail(r.Output, 3))
	}
	return nil
}

// asSiteInput is asSite with text on the program's standard input.
func asSiteInput(ctx context.Context, s ols.Site, timeout time.Duration, dir, input, name string, args ...string) (sysx.Result, error) {
	full := []string{"-u", s.SysUser, "--", "/usr/bin/env", "-i",
		"PATH=" + sitePath(s), "HOME=" + s.Root(), "LANG=C.UTF-8",
		"/bin/sh", "-c", `cd "$0" && exec "$@"`, dir, name}
	full = append(full, args...)
	return sysx.RunInput(ctx, timeout, input, "runuser", full...)
}

// ensureWPCLI downloads the pinned wp-cli, which installs WordPress.
func ensureWPCLI(ctx context.Context, log *logBuf) (string, error) {
	b := phpapps.WPCLI()
	path := filepath.Join("/opt/own/tools", "wp-cli-"+b.Version+".phar")
	if sha256File(path) == b.SHA256 {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	log.Printf("Downloading wp-cli %s", b.Version)
	if err := downloadChecked(ctx, b.URL, path+".download", b.SHA256); err != nil {
		os.Remove(path + ".download")
		return "", fmt.Errorf("couldn't download wp-cli: %w", err)
	}
	os.Chmod(path+".download", 0o644)
	return path, os.Rename(path+".download", path)
}
