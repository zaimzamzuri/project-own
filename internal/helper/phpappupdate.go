package helper

// Updating a one-click PHP app that doesn't replace its own files. That's
// Venturi: WordPress, Joomla, Nextcloud and Matomo do it from their own admin
// pages, and MediaWiki and Drupal have their own guides, as their extensions
// need a look with every new version.
//
// A safety snapshot comes first. Then the site's own user lays the new files
// out beside the old ones, and renames each into its place, so no visitor
// ever gets half a file: a few thousandths of a second for all of them. The
// file with the version number goes last: it's what tells Venturi to change
// its database, and by then the changes are there to be found. The files
// they replace are kept until the shop has answered, and go back if it
// doesn't. The database isn't taken back with them: Venturi's changes only
// add to it, and an order placed in that minute must not get lost.

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/applist"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/phpapps"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/sysx"
)

// PHPAppVersion is a PHP app that's updated from the panel, on one site.
type PHPAppVersion struct {
	App     string `json:"app"`     // venturi
	Title   string `json:"title"`   // Venturi
	Version string `json:"version"` // what the site runs
	Newest  string `json:"newest"`  // what the app list has
	Newer   bool   `json:"newer"`   // Newest is newer than Version
	// Unsafe is set when the version it runs has a security problem that a
	// newer one fixed.
	Unsafe bool `json:"unsafe,omitempty"`
	// Why says why it can't be updated yet, if it can't.
	Why string `json:"why,omitempty"`
}

type phpAppUpdateArgs struct {
	Site ols.Site `json:"site"`
	dbLists
}

// PHPAppUpdated is what an update did.
type PHPAppUpdated struct {
	App     string `json:"app"`
	From    string `json:"from"`
	Version string `json:"version"`
	Safety  string `json:"safetySnapshot,omitempty"`
}

func init() {
	// The versions of the apps on these sites that are updated from the
	// panel, by site ID. Sites with none are left out.
	register("phpapp.versions", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Sites []ols.Site `json:"sites"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		out := map[string]PHPAppVersion{}
		for _, s := range a.Sites {
			if err := s.Validate(); err != nil {
				return nil, err
			}
			if v, ok := phpAppVersion(ctx, s); ok {
				out[s.ID] = v
			}
		}
		return out, nil
	})
	register("phpapp.update", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a phpAppUpdateArgs
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		if err := a.dbLists.validate(); err != nil {
			return nil, err
		}
		defer lockSite(a.Site.ID)()
		return venturiUpdate(ctx, a, log)
	})
}

var venturiVersionRe = regexp.MustCompile(`const VENTURI_VERSION = '([0-9]{1,4}(?:\.[0-9]{1,4}){1,2})'`)

// venturiVersion is the version of Venturi whose code is in a site, or "".
// It's read as the site's own user, like everything of a site's.
func venturiVersion(ctx context.Context, s ols.Site) string {
	r, err := asSite(ctx, s, 20*time.Second, s.Root(), nil, "head", "-c", "20000", "app/boot.php")
	if err != nil {
		return ""
	}
	if m := venturiVersionRe.FindStringSubmatch(r.Output); m != nil {
		return m[1]
	}
	return ""
}

func phpAppVersion(ctx context.Context, s ols.Site) (PHPAppVersion, bool) {
	if !isVenturi(s) {
		return PHPAppVersion{}, false
	}
	have := venturiVersion(ctx, s)
	app, build, err := phpapps.Get("venturi")
	if have == "" || err != nil {
		return PHPAppVersion{}, false
	}
	v := PHPAppVersion{App: app.Name, Title: app.Title, Version: have, Newest: build.Version,
		Newer: applist.Newer(have, build.Version), Unsafe: applist.Current().Unsafe("venturi", have)}
	if v.Newer && phpLess(s.PHPVersion, app.MinPHP) {
		v.Why = fmt.Sprintf("%s %s needs PHP %s or newer, and this site has PHP %s: change it on the site's page first", app.Title, app.Version, app.MinPHP, s.PHPVersion)
	}
	return v, true
}

// The folders of an update, in the site's own folder while it runs. The new
// files are in the first; the ones they replaced, and a list of those that
// weren't there before, in the second.
const (
	updateNew = ".own-update-new"
	updateOld = ".own-update-old"
)

// placeScript runs with the site's own PHP, as the site's user, in the
// site's folder: "put NEW OLD LAST" puts the files of NEW in their places,
// LAST at the end, and "back NEW OLD" takes that back. A file that's there
// already gets a second name in OLD first (a hard link, or a copy where
// there are none), so it's never missing, not even for a moment.
const placeScript = `<?php
error_reporting(E_ALL);
set_error_handler(function ($n, $why) { if (error_reporting() & $n) { fwrite(STDERR, "$why\n"); exit(1); } });
[$what, $new, $old] = [$argv[1], $argv[2], $argv[3]];
$there = fn(string $p): bool => file_exists($p) || is_link($p);
if ($what === 'back') {
    $added = json_decode((string) @file_get_contents("$old/.added"), true);
    if (!is_array($added)) { exit(0); } // nothing was replaced yet
    foreach ($added as $f) { if ($there($f)) { unlink($f); } }
    $n = 0;
    $walk = function (string $dir) use (&$walk, &$n, $old) {
        foreach (scandir("$old/$dir") as $e) {
            if ($e === '.' || $e === '..' || ($dir === '' && $e === '.added')) { continue; }
            $p = $dir === '' ? $e : "$dir/$e";
            if (is_dir("$old/$p") && !is_link("$old/$p")) { $walk($p); } else { rename("$old/$p", $p); $n++; }
        }
    };
    $walk('');
    echo "$n files put back\n";
    exit(0);
}
$last = $argv[4];
$dirs = $files = [];
$walk = function (string $dir) use (&$walk, &$dirs, &$files, $new) {
    foreach (scandir("$new/$dir") as $e) {
        if ($e === '.' || $e === '..') { continue; }
        $p = $dir === '' ? $e : "$dir/$e";
        if (is_link("$new/$p")) { continue; }
        if (is_dir("$new/$p")) { $dirs[] = $p; $walk($p); } else { $files[] = $p; }
    }
};
$walk('');
if (!in_array($last, $files, true)) { fwrite(STDERR, "$last isn't in the new version\n"); exit(1); }
// room first: everything that can go wrong should, before a file is replaced
mkdir($old, 0700);
foreach ($dirs as $d) {
    if (!is_dir($d)) { mkdir($d, 0750, true); }
    mkdir("$old/$d", 0700, true);
}
$added = [];
foreach ($files as $f) {
    if (!$there($f)) { $added[] = $f; continue; }
    if (is_dir($f) && !is_link($f)) { fwrite(STDERR, "$f is a folder here\n"); exit(1); }
    if (!@link($f, "$old/$f")) { copy($f, "$old/$f"); }
}
file_put_contents("$old/.added", json_encode($added));
foreach ($files as $f) { if ($f !== $last) { rename("$new/$f", $f); } }
rename("$new/$last", $last);
echo count($files), " files, ", count($added), " of them new\n";
`

// venturiPlace runs placeScript for a site.
func venturiPlace(ctx context.Context, s ols.Site, args ...string) (string, error) {
	r, err := asSiteInput(ctx, s, 2*time.Minute, s.Root(), placeScript, phpCLI(s.PHPVersion), append([]string{"--"}, args...)...)
	if err != nil {
		return "", errors.New(sysx.Tail(r.Output, 3))
	}
	return strings.TrimSpace(r.Output), nil
}

func venturiUpdate(ctx context.Context, a phpAppUpdateArgs, log *logBuf) (any, error) {
	s := a.Site
	have, ok := phpAppVersion(ctx, s)
	switch {
	case !ok:
		return nil, fmt.Errorf("%s doesn't run an app that's updated from here", s.Domain)
	case have.Why != "":
		return nil, errors.New(have.Why)
	}
	app, build, err := phpapps.Get("venturi")
	if err != nil {
		return nil, err
	}
	res := &PHPAppUpdated{App: app.Title, From: have.Version, Version: have.Version}
	if !have.Newer {
		log.Printf("%s already runs %s %s, the newest", s.Domain, app.Title, have.Version)
		return res, nil
	}
	if !fileExists("/usr/bin/restic") {
		return nil, errors.New("an update takes a safety snapshot of the site first: install Backups (restic) from Packages")
	}
	dir, err := venturiUnpack(ctx, build, log)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	log.Printf("Taking a safety snapshot of %s first, so this can be undone", s.Domain)
	if res.Safety, err = backupSite(ctx, backupArgs{Site: s, dbLists: a.dbLists, Kind: "safety"}, log); err != nil {
		return nil, fmt.Errorf("the safety snapshot failed, so nothing was changed: %w", err)
	}
	before, _ := sitePage(ctx, s.Domain, "/studio/login")

	clean := func() {
		asSite(context.WithoutCancel(ctx), s, 5*time.Minute, s.Root(), nil, "rm", "-rf", "--", updateNew, updateOld)
	}
	clean()
	defer clean()
	// the site's user copies them in, so they're the site's from the start,
	// with the web server's group from the folder they're in
	if r, err := asSite(ctx, s, 5*time.Minute, s.Root(), nil, "sh", "-c",
		`umask 027 && mkdir "$2" && cp -r -- "$1/." "$2"`, "copy", dir, updateNew); err != nil {
		return nil, fmt.Errorf("couldn't copy the new version's files in, so nothing was changed: %s", sysx.Tail(r.Output, 2))
	}
	waitForCron(ctx, s.ID, log)

	log.Printf("Updating %s from %s to %s", app.Title, have.Version, build.Version)
	if err := venturiSwap(ctx, s, build.Version, before, log); err != nil {
		// a job that ran out of time or was stopped still puts it back
		ctx := context.WithoutCancel(ctx)
		log.Printf("It didn't work out (%v); putting %s's files back", err, have.Version)
		if _, err2 := venturiPlace(ctx, s, "back", updateNew, updateOld); err2 != nil {
			return res, fmt.Errorf("the update failed (%v), and so did putting the files back (%v): restore safety snapshot %s from the site's Backups", err, err2, res.Safety[:8])
		}
		freshPHP(ctx)
		return res, fmt.Errorf("the update failed, so the shop runs %s again, with every order in it: %w", have.Version, err)
	}
	res.Version = build.Version
	log.Printf("%s runs %s %s. Its orders, pages, pictures and settings are as they were", s.Domain, app.Title, build.Version)
	return res, nil
}

// venturiUnpack gets the release and unpacks it into a folder of its own that
// sites' users can read, without what stays the site's: its settings, its
// data and its pictures.
func venturiUnpack(ctx context.Context, build phpapps.Build, log *logBuf) (string, error) {
	if err := os.MkdirAll(phpAppCache, 0o700); err != nil {
		return "", err
	}
	archive := filepath.Join(phpAppCache, "venturi-"+build.Version+".zip")
	if sha256File(archive) != build.SHA256 {
		log.Printf("Downloading Venturi %s", build.Version)
		if err := downloadChecked(ctx, build.URL, archive, build.SHA256); err != nil {
			os.Remove(archive)
			return "", fmt.Errorf("couldn't download Venturi: %w", err)
		}
	}
	dir, err := os.MkdirTemp(ols.SitesRoot, ".own-update-")
	if err != nil {
		return "", err
	}
	fail := func(err error) (string, error) {
		os.RemoveAll(dir)
		return "", err
	}
	if err := unzip(archive, dir, 1); err != nil {
		return fail(fmt.Errorf("couldn't unpack Venturi: %w", err))
	}
	for _, keep := range []string{"config.php", "storage", filepath.Join("public", "media")} {
		if err := os.RemoveAll(filepath.Join(dir, keep)); err != nil {
			return fail(err)
		}
	}
	boot, _ := os.ReadFile(filepath.Join(dir, "app", "boot.php"))
	if m := venturiVersionRe.FindSubmatch(boot); m == nil || string(m[1]) != build.Version ||
		!fileExists(filepath.Join(dir, "venturi")) || !fileExists(filepath.Join(dir, "public", "index.php")) {
		return fail(errors.New("the Venturi download doesn't look like Venturi " + build.Version))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fail(err)
	}
	for _, e := range entries {
		if n := e.Name(); siteOwn[n] || strings.HasPrefix(n, ".own-") {
			return fail(fmt.Errorf("the Venturi download has %s, a name the site keeps for itself", n))
		}
	}
	return dir, os.Chmod(dir, 0o755)
}

// venturiSwap puts the new files in their places, lets Venturi change its
// database and publish its pages, and sees that the shop answers. before is
// what its sign-in page answered before the update.
func venturiSwap(ctx context.Context, s ols.Site, version string, before int, log *logBuf) error {
	n, err := venturiPlace(ctx, s, "put", updateNew, updateOld, "app/boot.php")
	if err != nil {
		return fmt.Errorf("couldn't put the new files in place: %w", err)
	}
	log.Printf("New files in place (%s)", n)
	php := phpCLI(s.PHPVersion)
	run := func(what string) error {
		r, err := asSiteInput(ctx, s, 20*time.Minute, s.Root(), "", php, "venturi", what)
		if out := strings.TrimSpace(r.Output); out != "" {
			log.Raw(sysx.Tail(out, 6))
		}
		if err != nil {
			return fmt.Errorf("`venturi %s` stopped: %s", what, sysx.Tail(r.Output, 2))
		}
		return nil
	}
	if err := run("migrate"); err != nil {
		return err
	}
	freshPHP(ctx)
	if err := run("publish"); err != nil {
		return err
	}
	r, err := asSiteInput(ctx, s, 2*time.Minute, s.Root(), "", php, "venturi", "status")
	if err != nil || !strings.Contains(r.Output, "Venturi "+version+" ") || !strings.Contains(r.Output, "Database is up to date") {
		return fmt.Errorf("it doesn't say it's up to date: %s", sysx.Tail(r.Output, 4))
	}
	if before == 0 || before >= 500 {
		log.Printf("Its sign-in page didn't answer before the update either (%s), so that can't be checked", answered(before))
		return nil
	}
	var after int
	for try := 0; try < 10; try++ {
		// what it answered before, for a page that was there; no error, for
		// one that sent people elsewhere
		if after, err = sitePage(ctx, s.Domain, "/studio/login"); err == nil && (after == before || (before != http.StatusOK && after < 500)) {
			log.Printf("Checked: the shop answers")
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	if err != nil {
		return fmt.Errorf("its sign-in page doesn't answer: %w", err)
	}
	return fmt.Errorf("its sign-in page answers %s, and before it was %s", answered(after), answered(before))
}

// freshPHP has PHP forget the files it has read. OpenLiteSpeed starts again
// without dropping a visitor, which it needs anyway to read a new .htaccess;
// PHP-FPM, whose restart would cut off every site's visitors, looks at each
// file again by itself after two seconds (opcacheSettings).
func freshPHP(ctx context.Context) {
	if activeWeb() == pkgs.OpenLiteSpeed {
		restartPHP(ctx)
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
	}
}

func answered(status int) string {
	if status == 0 {
		return "no answer"
	}
	return fmt.Sprintf("%d %s", status, http.StatusText(status))
}

// waitForCron waits for a site's background jobs to be done, a minute at
// most, so none of them meets half an update.
func waitForCron(ctx context.Context, siteID string, log *logBuf) {
	for i := 0; i < 60; i++ {
		r, _ := sysx.Run(ctx, 10*time.Second, nil, "systemctl", "is-active", cronUnit(siteID)+".service")
		if st := strings.TrimSpace(r.Output); st != "active" && st != "activating" {
			return
		}
		if i == 0 {
			log.Printf("Waiting for the shop's background jobs to finish")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// sitePage asks this server itself for a page of a site and returns the
// answer's status, over HTTPS if that's where the site sends visitors.
func sitePage(ctx context.Context, domain, path string) (int, error) {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	client := &http.Client{Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{DisableKeepAlives: true,
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: domain}, //nolint:gosec // this server itself, by its loopback address
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				_, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
			}}}
	get := func(url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "ProjectOWN")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		return resp, nil
	}
	resp, err := get("http://" + domain + path)
	if err != nil {
		return 0, err
	}
	if to := resp.Header.Get("Location"); resp.StatusCode >= 300 && resp.StatusCode < 400 && strings.HasPrefix(to, "https://"+domain) {
		if resp, err = get("https://" + domain + path); err != nil {
			return 0, err
		}
	}
	return resp.StatusCode, nil
}
