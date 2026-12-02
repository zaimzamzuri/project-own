package helper

// The web server: OpenLiteSpeed unless Nginx or Apache was chosen. Either
// of those serves the same sites the same way (see package ols), with each
// PHP site in a PHP-FPM pool of its own, as its own user. Switching installs
// the new server and its PHP without starting them, stops the old server,
// applies every site to the new one and starts it; if anything fails, the
// old server comes back as it was.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/sysx"
)

// webChoice holds the web server in use, when it isn't OpenLiteSpeed.
const webChoice = "/etc/own/webserver"

func activeWeb() string {
	b, err := os.ReadFile(webChoice)
	if v := strings.TrimSpace(string(b)); err == nil && pkgs.IsWebServer(v) {
		return v
	}
	return pkgs.OpenLiteSpeed
}

// webUnit is a web server's systemd service.
func webUnit(web string) string {
	switch web {
	case pkgs.Nginx:
		return "nginx"
	case pkgs.Apache:
		return "apache2"
	}
	return olsUnit()
}

// olsUnit is OpenLiteSpeed's own systemd service: lshttpd where LiteSpeed's
// package installs one (Ubuntu; lsws is only an alias there, which systemd
// starts but won't enable), and lsws, made from its init script, on Debian.
func olsUnit() string {
	for _, d := range []string{"/etc/systemd/system", "/lib/systemd/system", "/usr/lib/systemd/system"} {
		if fi, err := os.Lstat(filepath.Join(d, "lshttpd.service")); err == nil && fi.Mode().IsRegular() {
			return "lshttpd"
		}
	}
	return "lsws"
}

// webChoiceBlocked says why Nginx and Apache can't be chosen on this
// system, or "" when they can.
func webChoiceBlocked() string {
	if OSRelease()["VERSION_CODENAME"] == "resolute" {
		return "Nginx and Apache aren't available on Ubuntu 26.04 yet: the PHP they use comes from Ondřej Surý's packages, which are signed with a key Ubuntu 26.04 no longer accepts. OpenLiteSpeed works as usual"
	}
	return ""
}

// phpCLI is the command-line PHP for a version, for the web server in use.
func phpCLI(version string) string {
	if activeWeb() == pkgs.OpenLiteSpeed {
		return filepath.Join(filepath.Dir(ols.PHPBinary(version)), "php")
	}
	return ols.FPMBinary(version)
}

// phpBinDir is a folder whose `php` is a PHP version's command line: LiteSpeed's
// own, or one Project OWN keeps for PHP-FPM's (named php8.4 and so on).
func phpBinDir(version string) string {
	if activeWeb() == pkgs.OpenLiteSpeed {
		return filepath.Dir(ols.PHPBinary(version))
	}
	return filepath.Join(fpmBinRoot, version)
}

const fpmBinRoot = "/opt/own/php"

// ensureFPMBin makes phpBinDir's `php` for a PHP-FPM version.
func ensureFPMBin(version string) error {
	dir := filepath.Join(fpmBinRoot, version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	link := filepath.Join(dir, "php")
	if t, err := os.Readlink(link); err == nil && t == ols.FPMBinary(version) {
		return nil
	}
	os.Remove(link)
	return os.Symlink(ols.FPMBinary(version), link)
}

// phpInstalled says whether a PHP version is installed for the web server
// in use (LiteSpeed's PHP, or PHP-FPM).
func phpInstalled(version string) bool {
	if activeWeb() == pkgs.OpenLiteSpeed {
		return fileExists(ols.PHPBinary(version))
	}
	return fileExists("/usr/sbin/php-fpm" + version)
}

func init() {
	register("web.switch", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			To     string     `json:"to"`
			Config ols.Config `json:"config"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, switchWeb(ctx, a.To, a.Config, log)
	})
}

// applyWeb writes every site's settings for the web server in use.
func applyWeb(ctx context.Context, c ols.Config, log *logBuf) error {
	switch web := activeWeb(); web {
	case pkgs.Nginx, pkgs.Apache:
		return applyFPMWeb(ctx, web, c, log)
	}
	return applyOLS(ctx, c, log)
}

// prepareWebFiles makes what every web server needs before its settings:
// the default site, the certificate check folders and each domain's
// certificate (self-signed until a real one comes).
func prepareWebFiles(c ols.Config) error {
	if err := ensureDefaultSite(); err != nil {
		return err
	}
	if err := os.MkdirAll(ols.ACMERoot, 0o755); err != nil {
		return err
	}
	for _, d := range append([]string{"default"}, siteDomains(c.Sites)...) {
		if err := ensureCert(d); err != nil {
			return fmt.Errorf("couldn't make a certificate for %s: %w", d, err)
		}
	}
	for _, s := range c.Sites {
		if err := os.MkdirAll(filepath.Join(ols.ACMERoot, s.Domain), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// ownFiles are the files of ours (with our marker) a web server has now:
// its settings and every PHP-FPM pool.
func ownFiles(web string) []string {
	var globs []string
	switch web {
	case pkgs.Nginx:
		globs = []string{ols.NginxRoot + "/nginx.conf", ols.NginxSites + "/*.conf"}
	case pkgs.Apache:
		globs = []string{ols.ApacheConf, ols.ApacheSites + "/000-own-default.conf", ols.ApacheSites + "/own-*.conf"}
	}
	globs = append(globs, "/etc/php/*/fpm/pool.d/own-*.conf")
	var out []string
	for _, g := range globs {
		m, _ := filepath.Glob(g)
		out = append(out, m...)
	}
	return out
}

// fpmVersions are the PHP versions of a set of pool files.
func fpmVersions(paths []string) []string {
	var out []string
	for _, p := range paths {
		if rel, ok := strings.CutPrefix(p, "/etc/php/"); ok && strings.Contains(p, "/fpm/pool.d/") {
			if v, _, _ := strings.Cut(rel, "/"); !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	sort.Strings(out)
	return out
}

// applyFPMWeb writes Nginx's or Apache's settings and the sites' PHP-FPM
// pools, checks them, and reloads. On any failure the previous files come
// back.
func applyFPMWeb(ctx context.Context, web string, c ols.Config, log *logBuf) error {
	for _, s := range c.Sites {
		if s.Kind == "php" && !s.Worker && !phpInstalled(s.PHPVersion) {
			return fmt.Errorf("PHP %s isn't installed; install it from Packages first", s.PHPVersion)
		}
		if s.Kind == "php" && s.PHPVersion != "" {
			if err := ensureFPMBin(s.PHPVersion); err != nil {
				return err
			}
		}
	}
	var files map[string][]byte
	var err error
	if web == pkgs.Nginx {
		files, err = ols.RenderNginx(c, nginxHTTP2Directive(ctx))
	} else {
		files, err = ols.RenderApache(c)
	}
	if err != nil {
		return err
	}
	if err := prepareWebFiles(c); err != nil {
		return err
	}
	// what's there now, to put back
	backup := map[string][]byte{}
	current := ownFiles(web)
	for _, p := range current {
		if b, err := os.ReadFile(p); err == nil {
			backup[p] = b
		}
	}
	for p := range files {
		if b, err := os.ReadFile(p); err == nil {
			backup[p] = b
		}
	}
	changed := map[string]bool{}
	restore := func() {
		for p := range files {
			if _, had := backup[p]; !had {
				os.Remove(p)
			}
		}
		for p, b := range backup {
			os.MkdirAll(filepath.Dir(p), 0o755)
			writeFileAtomic(p, b, 0o644)
		}
	}
	for p, b := range files {
		if old, ok := backup[p]; ok && string(old) == string(b) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			restore()
			return err
		}
		if err := writeFileAtomic(p, b, 0o644); err != nil {
			restore()
			return err
		}
		changed[p] = true
	}
	// sites (and PHP versions) that are gone
	for _, p := range current {
		if _, keep := files[p]; !keep && strings.Contains(string(backup[p]), "Generated by Project OWN") {
			os.Remove(p)
			changed[p] = true
		}
	}
	var touched []string
	for p := range changed {
		touched = append(touched, p)
	}
	versions := fpmVersions(touched)
	for _, v := range versions {
		if r, err := sysx.Run(ctx, time.Minute, nil, "/usr/sbin/php-fpm"+v, "-t"); err != nil {
			restore()
			return fmt.Errorf("PHP %s's settings were refused, so nothing changed: %s", v, sysx.Tail(r.Output, 3))
		}
	}
	test := []string{"nginx", "-t"}
	if web == pkgs.Apache {
		test = []string{"apache2ctl", "configtest"}
	}
	if r, err := sysx.Run(ctx, time.Minute, nil, test[0], test[1:]...); err != nil {
		restore()
		return fmt.Errorf("the new web server settings were refused, so nothing changed: %s", sysx.Tail(r.Output, 3))
	}
	reload := func() error {
		for _, v := range versions {
			if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "reload-or-restart", "php"+v+"-fpm"); err != nil {
				return fmt.Errorf("PHP %s didn't reload: %s", v, sysx.Tail(r.Output, 2))
			}
		}
		if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "reload-or-restart", webUnit(web)); err != nil {
			return fmt.Errorf("the web server didn't reload: %s", sysx.Tail(r.Output, 2))
		}
		return nil
	}
	if err := reload(); err != nil {
		restore()
		reload()
		return fmt.Errorf("%v, so the old settings are back", err)
	}
	log.Printf("Web server settings applied for %s", count(len(c.Sites), "site", "sites"))
	reconcileCron(ctx, c.Sites, log)
	reconcileTasks(ctx, c.Sites, "", log)
	reconcileLimits(ctx, c.Sites, log)
	return nil
}

// nginxHTTP2Directive: Nginx 1.25.1 and newer turn HTTP/2 on with "http2 on".
func nginxHTTP2Directive(ctx context.Context) bool {
	r, _ := sysx.Run(ctx, 30*time.Second, nil, "nginx", "-v")
	v := r.Output
	if i := strings.Index(v, "nginx/"); i >= 0 {
		v = v[i+len("nginx/"):]
	}
	var major, minor, patch int
	fmt.Sscanf(strings.TrimSpace(v), "%d.%d.%d", &major, &minor, &patch)
	return major > 1 || minor > 25 || (minor == 25 && patch >= 1)
}

// withoutStarting runs fn (an install) with the given services kept from
// starting, through Debian's policy-rc.d: a new web server mustn't fight
// the running one for ports 80 and 443.
func withoutStarting(services []string, fn func() error) error {
	const policy = "/usr/sbin/policy-rc.d"
	old, hadOld := os.ReadFile(policy)
	script := "#!/bin/sh\n# Project OWN, while installing: these don't start yet.\ncase \"$1\" in " + strings.Join(services, "|") + ") exit 101 ;; esac\n"
	if hadOld == nil {
		script += "exec /bin/sh -c '" + strings.ReplaceAll(string(old), "'", `'\''`) + "' policy-rc.d \"$@\"\n"
	} else {
		script += "exit 0\n"
	}
	if err := writeFileAtomic(policy, []byte(script), 0o755); err != nil {
		return err
	}
	defer func() {
		if hadOld == nil {
			writeFileAtomic(policy, old, 0o755)
		} else {
			os.Remove(policy)
		}
	}()
	return fn()
}

// switchWeb moves every site to another web server.
func switchWeb(ctx context.Context, to string, c ols.Config, log *logBuf) error {
	if !pkgs.IsWebServer(to) {
		return fmt.Errorf("choose %s", strings.Join(ols.WebServers, ", "))
	}
	from := activeWeb()
	if to == from {
		return applyWeb(ctx, c, log)
	}
	if why := webChoiceBlocked(); why != "" && to != pkgs.OpenLiteSpeed {
		return errors.New(why)
	}
	// PHP for every version a site uses, built for the new server.
	names := []string{to}
	for _, s := range c.Sites {
		if s.Kind == "php" && !slices.Contains(names, "php"+s.PHPVersion) {
			names = append(names, "php"+s.PHPVersion)
		}
	}
	units := []string{webUnit(to)}
	for _, n := range names[1:] {
		units = append(units, strings.TrimPrefix(n, "php")+"-fpm", "php"+strings.TrimPrefix(n, "php")+"-fpm")
	}
	log.Printf("Installing %s and the PHP it needs, without starting it yet", pkgs.Title(to))
	if err := withoutStarting(units, func() error { return installPackagesFor(ctx, names, to, log) }); err != nil {
		return err
	}
	if err := takeOver(ctx, to, log); err != nil {
		return err
	}
	log.Printf("Stopping %s", pkgs.Title(from))
	stopped := stopWebServer(ctx, from)
	back := func() {
		stopWebServer(ctx, to)
		if from == pkgs.OpenLiteSpeed {
			os.Remove(webChoice)
		} else {
			writeFileAtomic(webChoice, []byte(from+"\n"), 0o644)
		}
		sysx.Run(ctx, 2*time.Minute, nil, "systemctl", "start", webUnit(from))
	}
	if stopped != nil {
		back()
		return stopped
	}
	if err := writeFileAtomic(webChoice, []byte(to+"\n"), 0o644); err != nil {
		back()
		return err
	}
	if to == pkgs.OpenLiteSpeed {
		// LiteSpeed runs PHP itself: PHP-FPM has nothing to do now.
		for _, v := range pkgs.PHPVersions {
			sysx.Run(ctx, time.Minute, nil, "systemctl", "disable", "--now", "php"+v+"-fpm")
		}
	} else {
		for _, v := range fpmVersionsOf(c) {
			sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", "--now", "php"+v+"-fpm")
		}
	}
	if r, err := sysx.Run(ctx, 2*time.Minute, nil, "systemctl", "enable", "--now", webUnit(to)); err != nil {
		back()
		return fmt.Errorf("%s didn't start, so %s is back: %s", pkgs.Title(to), pkgs.Title(from), sysx.Tail(r.Output, 3))
	}
	if err := applyWeb(ctx, c, log); err != nil {
		back()
		return fmt.Errorf("%v; %s is back", err, pkgs.Title(from))
	}
	sysx.Run(ctx, time.Minute, nil, "systemctl", "disable", webUnit(from))
	if to == pkgs.OpenLiteSpeed {
		olsUnderSystemd(ctx)
	}
	log.Printf("Your sites are on %s now. %s is stopped and stays installed, so switching back is quick.", pkgs.Title(to), pkgs.Title(from))
	return nil
}

// olsUnderSystemd makes sure systemd knows OpenLiteSpeed is running (Doctor
// asks it): on Debian its service comes from an old-style init script, and
// a server started outside it shows as stopped. If so, it's stopped and
// started again through systemd.
func olsUnderSystemd(ctx context.Context) {
	unit := olsUnit()
	if r, _ := sysx.Run(ctx, 10*time.Second, nil, "systemctl", "is-active", unit); strings.TrimSpace(r.Output) == "active" {
		return
	}
	sysx.Run(ctx, time.Minute, nil, olsCtl, "stop")
	waitPortsFree(ctx, webPorts, 15*time.Second)
	sysx.Run(ctx, 2*time.Minute, nil, "systemctl", "start", unit)
	waitRunning(ctx)
}

// webPorts are the ports every web server listens on.
var webPorts = []int{80, 443}

// webProcesses are the programs a web server runs, by name, for when its
// service has stopped but they haven't (OpenLiteSpeed's old-style service
// returns while it's still shutting down, holding ports 80 and 443).
var webProcesses = map[string][]string{
	pkgs.OpenLiteSpeed: {"litespeed", "lshttpd", "openlitespeed"},
	pkgs.Nginx:         {"nginx"},
	pkgs.Apache:        {"apache2"},
}

// stopWebServer stops a web server and waits until ports 80 and 443 are
// free for the next one: up to 15 seconds, then its leftover processes are
// ended.
func stopWebServer(ctx context.Context, web string) error {
	sysx.Run(ctx, 2*time.Minute, nil, "systemctl", "stop", webUnit(web))
	if web == pkgs.OpenLiteSpeed && olsInstalled() {
		sysx.Run(ctx, time.Minute, nil, olsCtl, "stop")
	}
	if waitPortsFree(ctx, webPorts, 15*time.Second) {
		return nil
	}
	for _, p := range webProcesses[web] {
		sysx.Run(ctx, 10*time.Second, nil, "pkill", "-KILL", "-x", p)
	}
	if waitPortsFree(ctx, webPorts, 5*time.Second) {
		return nil
	}
	return fmt.Errorf("ports 80 and 443 are still in use after stopping %s, so it's back as it was", pkgs.Title(web))
}

// waitPortsFree says whether every port can be listened on, waiting up to d.
func waitPortsFree(ctx context.Context, ports []int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		free := true
		for _, p := range ports {
			l, err := net.Listen("tcp", fmt.Sprintf(":%d", p))
			if err != nil {
				free = false
				break
			}
			l.Close()
		}
		if free {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func fpmVersionsOf(c ols.Config) []string {
	var out []string
	for _, s := range c.Sites {
		if s.Kind == "php" && !slices.Contains(out, s.PHPVersion) {
			out = append(out, s.PHPVersion)
		}
	}
	return out
}

// takeOver makes a freshly installed web server ready for Project OWN's
// settings.
func takeOver(ctx context.Context, web string, log *logBuf) error {
	switch web {
	case pkgs.Apache:
		// The same user as OpenLiteSpeed, so site files need no change.
		if b, err := os.ReadFile(ols.ApacheRoot + "/envvars"); err == nil {
			text := string(b)
			for _, kv := range [][2]string{{"APACHE_RUN_USER", ols.WebUser}, {"APACHE_RUN_GROUP", ols.WebGroup}} {
				lines := strings.Split(text, "\n")
				for i, l := range lines {
					if strings.HasPrefix(strings.TrimSpace(l), "export "+kv[0]+"=") {
						lines[i] = "export " + kv[0] + "=" + kv[1]
					}
				}
				text = strings.Join(lines, "\n")
			}
			writeFileAtomic(ols.ApacheRoot+"/envvars", []byte(text), 0o644)
		}
		sysx.Run(ctx, time.Minute, nil, "a2dismod", "-q", "-f", "mpm_prefork", "php*")
		sysx.Run(ctx, time.Minute, nil, "a2enmod", "-q", "mpm_event")
		if r, err := sysx.Run(ctx, time.Minute, nil, "a2enmod", append([]string{"-q"}, ols.ApacheModules...)...); err != nil {
			return fmt.Errorf("couldn't turn on Apache's modules: %s", sysx.Tail(r.Output, 3))
		}
		os.Remove(ols.ApacheSites + "/000-default.conf")
		os.Remove(ols.ApacheSites + "/default-ssl.conf")
	case pkgs.Nginx:
		os.Remove(ols.NginxRoot + "/sites-enabled/default")
	}
	return nil
}

// reloadWeb makes the web server in use read its settings and
// certificates again.
func reloadWeb(ctx context.Context) error {
	switch web := activeWeb(); web {
	case pkgs.Nginx, pkgs.Apache:
		if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "reload-or-restart", webUnit(web)); err != nil {
			return fmt.Errorf("%s", sysx.Tail(r.Output, 2))
		}
		return nil
	}
	if !olsInstalled() {
		return nil
	}
	if _, err := sysx.Run(ctx, 2*time.Minute, nil, olsCtl, "restart"); err != nil {
		return err
	}
	waitRunning(ctx)
	return nil
}

// restartPHP starts every site's PHP again, so it reads new settings: a
// graceful restart of OpenLiteSpeed, or of each PHP-FPM.
func restartPHP(ctx context.Context) {
	if activeWeb() == pkgs.OpenLiteSpeed {
		if olsInstalled() {
			sysx.Run(ctx, 2*time.Minute, nil, olsCtl, "restart")
		}
		return
	}
	for _, v := range pkgs.PHPVersions {
		if phpInstalled(v) {
			sysx.Run(ctx, time.Minute, nil, "systemctl", "restart", "php"+v+"-fpm")
		}
	}
}

// phpINIDirs are the folders a PHP version reads extra .ini files from: its
// command line's, and PHP-FPM's too with Nginx or Apache.
func phpINIDirs(ctx context.Context, version string) []string {
	ini, _ := sysx.Run(ctx, 30*time.Second, nil, phpCLI(version), "--ini")
	dir := scanDir(ini.Output)
	if dir == "" {
		return nil
	}
	dirs := []string{dir}
	if activeWeb() != pkgs.OpenLiteSpeed {
		if fpm := filepath.Join("/etc/php", version, "fpm", "conf.d"); fpm != dir && fileExists(fpm) {
			dirs = append(dirs, fpm)
		}
	}
	return dirs
}

// opcachePackage is a PHP version's OPcache package for the web server in use.
func opcachePackage(version string) string {
	if activeWeb() == pkgs.OpenLiteSpeed {
		return "lsphp" + strings.ReplaceAll(version, ".", "") + "-opcache"
	}
	return "php" + version + "-opcache"
}
