package helper

// Tuning. Three parts:
//
//   - The server: OPcache in every PHP version, tuned for sites; MariaDB's
//     slow-query log and small-server caches; a memory cap for Valkey.
//     (tune.server, run after each update and when these are installed.)
//   - Background jobs of PHP apps: a systemd timer per site, run as the
//     site's user, kept in step with the sites on every web config apply.
//   - A site's Optimize card (package optimize): what's on, and turning
//     things on and off. Everything inside a site runs as the site's own
//     user (wp-cli, occ, Matomo's console), never as root, so a file a site
//     swapped for a link can't point root at something else.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/optimize"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

func init() {
	register("tune.server", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		return nil, tuneServer(ctx, log)
	})
	register("optimize.status", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		return optimizeStatus(ctx, a.Site)
	})
	register("optimize.apply", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
			Item string   `json:"item"`
			On   bool     `json:"on"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		return nil, optimizeApply(ctx, a.Site, a.Item, a.On, log)
	})
}

// ---- the server

const opcacheINI = "90-own-opcache.ini"

// opcacheSettings suit sites that change by SFTP and Git: files are checked
// for changes every 2 seconds, and comments are kept (Nextcloud and
// anything with annotations needs them). JIT stays off: it doesn't speed up
// web apps, and its buffer would be reserved again for every site's PHP.
const opcacheSettings = `; Written by Project OWN: OPcache tuned for sites. Changes are overwritten.
opcache.enable=1
opcache.memory_consumption=128
opcache.interned_strings_buffer=16
opcache.max_accelerated_files=20000
opcache.validate_timestamps=1
opcache.revalidate_freq=2
opcache.save_comments=1
opcache.jit=disable
`

func tuneServer(ctx context.Context, log *logBuf) error {
	if tunePHP(ctx, log) {
		// PHP reads its settings when it starts: a graceful restart starts
		// every site's PHP again on the next visit.
		restartPHP(ctx)
	}
	if err := tuneMariaDB(ctx, log); err != nil {
		log.Printf("MariaDB's settings weren't updated: %v", err)
	}
	tuneValkey(ctx, log)
	return nil
}

// tunePHP makes sure each installed PHP has OPcache, with Project OWN's
// settings. It reports whether anything changed.
func tunePHP(ctx context.Context, log *logBuf) bool {
	changed := false
	for _, v := range pkgs.PHPVersions {
		cli := phpCLI(v)
		if !fileExists(cli) {
			continue
		}
		mods, _ := sysx.Run(ctx, 30*time.Second, nil, cli, "-m")
		if !strings.Contains(mods.Output, "Zend OPcache") {
			pkg := opcachePackage(v)
			if aptAvailable(ctx, pkg) {
				log.Printf("Installing OPcache for PHP %s", v)
				if r, err := aptGet(ctx, 10*time.Minute, log, "install", "-y", "-q", "--no-install-recommends", "-o", "Dpkg::Options::=--force-confold", pkg); err != nil {
					log.Raw(sysx.Tail(r.Output, 4))
					continue
				}
				changed = true
			}
		}
		for _, dir := range phpINIDirs(ctx, v) {
			path := filepath.Join(dir, opcacheINI)
			if cur, err := os.ReadFile(path); err == nil && string(cur) == opcacheSettings {
				continue
			}
			if err := writeFileAtomic(path, []byte(opcacheSettings), 0o644); err != nil {
				log.Printf("Couldn't tune OPcache for PHP %s: %v", v, err)
				continue
			}
			log.Printf("OPcache tuned for PHP %s", v)
			changed = true
		}
	}
	return changed
}

// scanDir reads the folder PHP reads extra .ini files from out of `php --ini`.
func scanDir(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.HasPrefix(strings.TrimSpace(k), "Scan for additional .ini files in") {
			v = strings.TrimSpace(v)
			if strings.HasPrefix(v, "/usr/local/lsws/") && !strings.Contains(v, "..") {
				return v
			}
		}
	}
	return ""
}

// mariadbConfText is Project OWN's MariaDB settings for a server with memMB
// of memory.
func mariadbConfText(memMB int) string {
	pool := min(max(memMB/8, 32), 1024)
	small := ""
	if memMB <= 2048 {
		// MyISAM and Aria tables are rare on a site server: their caches
		// default to 128 MB each.
		small = "key_buffer_size         = 16M\naria_pagecache_buffer_size = 32M\n"
	}
	return fmt.Sprintf(`# Generated by Project OWN: settings sized for this server (%d MB of memory).
# Listens only inside the server.
[mysqld]
bind-address            = 127.0.0.1
skip-name-resolve       = 1
performance_schema      = OFF
max_connections         = 80
innodb_buffer_pool_size = %dM
table_open_cache        = 400
tmp_table_size          = 16M
max_heap_table_size     = 16M
%s# Queries slower than 2 seconds are written down, to find what slows a site.
slow_query_log          = 1
slow_query_log_file     = /var/log/mysql/mariadb-slow.log
long_query_time         = 2
`, memMB, pool, small)
}

// tuneMariaDB brings an existing MariaDB up to date with Project OWN's
// settings, without restarting it: the ones that can change while it runs
// change now, the rest at its next restart.
func tuneMariaDB(ctx context.Context, log *logBuf) error {
	if !fileExists("/usr/bin/mariadb") || !fileExists(mariadbConf) {
		return nil
	}
	memMB := meminfo()["MemTotal"] / 1024
	conf := mariadbConfText(memMB)
	if cur, err := os.ReadFile(mariadbConf); err == nil && string(cur) == conf {
		return nil
	}
	ensureMySQLLogDir(ctx)
	if err := writeFileAtomic(mariadbConf, []byte(conf), 0o644); err != nil {
		return err
	}
	sql := "SET GLOBAL slow_query_log_file='/var/log/mysql/mariadb-slow.log'; SET GLOBAL long_query_time=2; SET GLOBAL slow_query_log=1;"
	if memMB <= 2048 {
		sql += " SET GLOBAL key_buffer_size=16777216;"
	}
	if _, err := mariadb(ctx, sql); err != nil {
		return err
	}
	log.Printf("MariaDB now writes down slow queries (in /var/log/mysql/mariadb-slow.log)")
	return nil
}

func ensureMySQLLogDir(ctx context.Context) {
	if _, err := os.Stat("/var/log/mysql"); err == nil {
		return
	}
	os.MkdirAll("/var/log/mysql", 0o2750)
	sysx.Run(ctx, 30*time.Second, nil, "chown", "mysql:adm", "/var/log/mysql")
}

// tuneValkey caps Valkey's memory (it grows without limit otherwise).
// When full, it drops the least-used keys that have an expiry, so cache
// entries go but queues and sessions without one stay.
func tuneValkey(ctx context.Context, log *logBuf) {
	cli := ""
	for _, c := range []string{"/usr/bin/valkey-cli", "/usr/bin/redis-cli"} {
		if fileExists(c) {
			cli = c
			break
		}
	}
	if cli == "" {
		return
	}
	// Only the Valkey that apps use: the spam filter's own store (with this
	// package's service masked) has a limit of its own.
	if p, err := pkgs.Get("valkey"); err != nil || !packageInstalled(ctx, p) {
		return
	}
	memMB := meminfo()["MemTotal"] / 1024
	limit := "64mb"
	switch {
	case memMB >= 3900:
		limit = "256mb"
	case memMB >= 1900:
		limit = "128mb"
	}
	cur, err := sysx.Run(ctx, 10*time.Second, nil, cli, "-h", "127.0.0.1", "CONFIG", "GET", "maxmemory")
	if err != nil {
		return // not running
	}
	want := strconv.Itoa(parseMB(limit) * 1024 * 1024)
	if strings.Contains(cur.Output, "\n"+want) {
		return
	}
	for _, kv := range [][]string{{"maxmemory", limit}, {"maxmemory-policy", "volatile-lru"}} {
		if r, err := sysx.Run(ctx, 10*time.Second, nil, cli, "-h", "127.0.0.1", "CONFIG", "SET", kv[0], kv[1]); err != nil || !strings.Contains(r.Output, "OK") {
			log.Printf("Couldn't set Valkey's %s: %s", kv[0], strings.TrimSpace(r.Output))
			return
		}
	}
	sysx.Run(ctx, 10*time.Second, nil, cli, "-h", "127.0.0.1", "CONFIG", "REWRITE")
	log.Printf("Valkey may use up to %s", strings.TrimSuffix(limit, "mb")+" MB")
}

func parseMB(s string) int {
	n, _ := strconv.Atoi(strings.TrimSuffix(s, "mb"))
	return n
}

// ---- background jobs

func cronUnit(id string) string { return "own-cron-" + id }

// cronJob is what a PHP app's background-jobs timer runs, and how often.
func cronJob(s ols.Site, wpcli string) (args []string, every string, err error) {
	php, root := phpCLI(s.PHPVersion), s.DocRoot()
	switch s.Cron {
	case "wordpress":
		if wpcli == "" {
			return nil, "", errors.New("wp-cli isn't available")
		}
		return []string{php, wpcli, "cron", "event", "run", "--due-now", "--quiet", "--path=" + root}, "*:0/5", nil
	case "nextcloud":
		return []string{php, "-f", filepath.Join(root, "cron.php")}, "*:0/5", nil
	case "matomo":
		return []string{php, filepath.Join(root, "console"), "core:archive", "--url=" + validate.SiteURL(s.Domain) + "/"}, "hourly", nil
	case "mediawiki":
		return []string{php, filepath.Join(root, "maintenance", "run.php"), "runJobs", "--maxtime=240"}, "*:0/5", nil
	case "venturi":
		// every minute, as Venturi asks: a run stops after about 50 seconds
		return []string{php, filepath.Join(s.Root(), "venturi"), "worker"}, "*:*", nil
	}
	return nil, "", fmt.Errorf("no background jobs for %q", s.Cron)
}

// cronUnits are the service and timer files for a site's background jobs.
func cronUnits(s ols.Site, args []string, every string) (service, timer string) {
	service = fmt.Sprintf(`# Written by Project OWN: %[1]s's background jobs. Change it from the panel.
[Unit]
Description=Project OWN: background jobs of %[1]s
After=network.target mariadb.service valkey-server.service redis-server.service

[Service]
Type=oneshot
User=%[2]s
Group=%[2]s
%[6]sUMask=0027
WorkingDirectory=%[3]s
Environment=HOME=%[4]s
Environment=LANG=C.UTF-8
ExecStart=%[5]s
Nice=10
IOSchedulingClass=idle
TimeoutStartSec=50min
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=yes
ReadWritePaths=%[4]s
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
`, s.Domain, s.SysUser, s.DocRoot(), s.Root(), strings.Join(args, " "), siteSlice(s))
	timer = fmt.Sprintf(`# Written by Project OWN: when %[1]s's background jobs run.
[Unit]
Description=Project OWN: background jobs of %[1]s

[Timer]
OnCalendar=%[2]s
RandomizedDelaySec=%[3]d

[Install]
WantedBy=timers.target
`, s.Domain, every, cronDelay(every))
	return service, timer
}

// cronDelay spreads timers' starts, so sites' jobs don't all start at once:
// up to 5 minutes for hourly jobs, 30 seconds for every 5 minutes, and 5
// seconds for every minute.
func cronDelay(every string) int {
	switch every {
	case "hourly":
		return 300
	case "*:*":
		return 5
	}
	return 30
}

// reconcileCron makes the background-jobs timers match the sites: one for
// each PHP site with background jobs on, none for any other. It runs after
// every web config apply, so restores and recoveries bring them back. A
// timer that can't be set up is logged, not fatal: the sites still work.
func reconcileCron(ctx context.Context, sites []ols.Site, log *logBuf) {
	want := map[string]ols.Site{}
	for _, s := range sites {
		if s.Kind == "php" && s.Cron != "" {
			want[s.ID] = s
		}
	}
	reload := false
	have, _ := filepath.Glob(filepath.Join(unitDir, "own-cron-*.timer"))
	for _, t := range have {
		id := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(t), "own-cron-"), ".timer")
		if _, ok := want[id]; ok {
			continue
		}
		sysx.Run(ctx, time.Minute, nil, "systemctl", "disable", "--now", cronUnit(id)+".timer")
		os.Remove(t)
		os.Remove(filepath.Join(unitDir, cronUnit(id)+".service"))
		reload = true
	}
	var start []string
	wpcli := ""
	for _, s := range want {
		if s.Cron == "wordpress" && wpcli == "" {
			if p, err := ensureWPCLI(ctx, log); err == nil {
				wpcli = p
			} else {
				log.Printf("%s's background jobs can't run: %v", s.Domain, err)
				continue
			}
		}
		args, every, err := cronJob(s, wpcli)
		if err != nil {
			log.Printf("%s's background jobs can't run: %v", s.Domain, err)
			continue
		}
		service, timer := cronUnits(s, args, every)
		sp, tp := filepath.Join(unitDir, cronUnit(s.ID)+".service"), filepath.Join(unitDir, cronUnit(s.ID)+".timer")
		curS, _ := os.ReadFile(sp)
		curT, _ := os.ReadFile(tp)
		if string(curS) == service && string(curT) == timer {
			continue
		}
		if writeFileAtomic(sp, []byte(service), 0o644) != nil || writeFileAtomic(tp, []byte(timer), 0o644) != nil {
			log.Printf("Couldn't write %s's background-jobs timer", s.Domain)
			continue
		}
		reload = true
		start = append(start, cronUnit(s.ID)+".timer")
	}
	if !reload {
		return
	}
	sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload")
	for _, t := range start {
		if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", "--now", t); err != nil {
			log.Printf("Couldn't start %s: %s", t, sysx.Tail(r.Output, 2))
		}
	}
}

// ---- a site's Optimize card

// phpAppOf says which PHP app a site runs, from its files: wordpress,
// nextcloud, matomo, mediawiki, joomla, drupal, venturi, or php for
// anything else.
func phpAppOf(s ols.Site) string {
	root := s.DocRoot()
	has := func(p ...string) bool {
		_, err := os.Lstat(filepath.Join(append([]string{root}, p...)...))
		return err == nil
	}
	switch {
	case isVenturi(s):
		return "venturi"
	case has("wp-config.php") && has("wp-includes", "version.php"):
		return "wordpress"
	case has("occ") && has("lib", "versioncheck.php"):
		return "nextcloud"
	case has("console") && has("core", "Version.php") && has("matomo.php"):
		return "matomo"
	case has("maintenance", "run.php") && has("includes", "Defines.php"):
		return "mediawiki"
	case has("administrator") && has("libraries", "src"):
		return "joomla"
	case has("core", "lib", "Drupal.php"):
		return "drupal"
	}
	return "php"
}

// ItemState is how an item stands on a site.
type ItemState struct {
	On bool `json:"on"`
	// Value is a measurement, such as the size of autoloaded settings.
	Value string `json:"value,omitempty"`
	// Warn says the value calls for a look.
	Warn bool `json:"warn,omitempty"`
	// Unavailable says why it can't be used yet, if it can't.
	Unavailable string `json:"unavailable,omitempty"`
}

// wpStatusPHP reads everything the card needs from WordPress at once.
// Plugins and themes aren't loaded, so a broken one doesn't stop it.
const wpStatusPHP = `global $wpdb;
if (!function_exists('is_plugin_active')) { require_once ABSPATH . 'wp-admin/includes/plugin.php'; }
$others = array();
foreach (array('wp-rocket/wp-rocket.php', 'w3-total-cache/w3-total-cache.php', 'wp-super-cache/wp-cache.php', 'wp-fastest-cache/wpFastestCache.php', 'sg-cachepress/sg-cachepress.php', 'breeze/breeze.php') as $p) {
  if (is_plugin_active($p)) { $others[] = dirname($p); }
}
echo json_encode(array(
  'cache' => is_plugin_active('litespeed-cache/litespeed-cache.php'),
  'others' => $others,
  'wpcron_off' => defined('DISABLE_WP_CRON') && DISABLE_WP_CRON,
  'file_edit_off' => defined('DISALLOW_FILE_EDIT') && DISALLOW_FILE_EDIT,
  'revisions' => WP_POST_REVISIONS,
  'ping' => get_option('default_ping_status'),
  'pingback' => get_option('default_pingback_flag'),
  'autoload' => (int) $wpdb->get_var("SELECT SUM(LENGTH(option_value)) FROM {$wpdb->options} WHERE autoload IN ('yes','on','auto-on','auto')"),
));
`

// wpCleanupPHP empties spam and binned comments, binned posts and all
// revisions, through WordPress's own functions (so their metadata goes too).
const wpCleanupPHP = `$n = 0;
foreach (array('spam', 'trash') as $st) {
  foreach (get_comments(array('status' => $st, 'fields' => 'ids', 'number' => 0)) as $id) { if (wp_delete_comment($id, true)) { $n++; } }
}
foreach (get_posts(array('post_status' => 'trash', 'post_type' => 'any', 'numberposts' => -1, 'fields' => 'ids')) as $id) { if (wp_delete_post($id, true)) { $n++; } }
foreach (get_posts(array('post_type' => 'revision', 'post_status' => 'inherit', 'numberposts' => -1, 'fields' => 'ids')) as $id) { if (wp_delete_post_revision($id)) { $n++; } }
echo $n;
`

type wpState struct {
	Cache       bool     `json:"cache"`
	Others      []string `json:"others"`
	WPCronOff   bool     `json:"wpcron_off"`
	FileEditOff bool     `json:"file_edit_off"`
	Revisions   any      `json:"revisions"`
	Ping        string   `json:"ping"`
	Pingback    any      `json:"pingback"`
	Autoload    int      `json:"autoload"`
}

// siteRun runs a program as the site's user, in its web folder.
func siteRun(ctx context.Context, s ols.Site, timeout time.Duration, name string, args ...string) (string, error) {
	r, err := asSite(ctx, s, timeout, s.DocRoot(), nil, name, args...)
	if err != nil {
		return r.Output, fmt.Errorf("%s", sysx.Tail(r.Output, 3))
	}
	return r.Output, nil
}

// wp runs wp-cli on the site, as its user.
func wp(ctx context.Context, s ols.Site, args ...string) (string, error) {
	cli, err := ensureWPCLI(ctx, &logBuf{})
	if err != nil {
		return "", err
	}
	full := append([]string{"-d", "memory_limit=512M", cli}, args...)
	return siteRun(ctx, s, 10*time.Minute, phpCLI(s.PHPVersion), append(full, "--path="+s.DocRoot())...)
}

func wpStatus(ctx context.Context, s ols.Site) (wpState, error) {
	var st wpState
	out, err := wp(ctx, s, "eval", wpStatusPHP, "--skip-plugins", "--skip-themes")
	if err != nil {
		return st, fmt.Errorf("WordPress didn't answer: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &st); err != nil {
		return st, fmt.Errorf("WordPress answered something unexpected")
	}
	return st, nil
}

func optimizeStatus(ctx context.Context, s ols.Site) (any, error) {
	if s.Kind != "php" {
		return nil, errors.New("only PHP sites have these settings")
	}
	app := phpAppOf(s)
	states := map[string]ItemState{"php-warm": {On: s.KeepWarm}}
	switch app {
	case "wordpress":
		st, err := wpStatus(ctx, s)
		if err != nil {
			for _, it := range optimize.For("wordpress") {
				if it.ID != "php-warm" {
					states[it.ID] = ItemState{Unavailable: err.Error()}
				}
			}
			break
		}
		cache := ItemState{On: st.Cache}
		if len(st.Others) > 0 && !st.Cache {
			cache.Unavailable = "Another cache plugin is active (" + strings.Join(st.Others, ", ") + ")"
		}
		if web := activeWeb(); web != pkgs.OpenLiteSpeed {
			cache.Unavailable = "LiteSpeed Cache needs OpenLiteSpeed, and this server uses " + pkgs.Title(web)
		}
		states["wp-cache"] = cache
		states["wp-cron"] = ItemState{On: st.WPCronOff && s.Cron == "wordpress"}
		states["wp-file-edit"] = ItemState{On: st.FileEditOff}
		states["wp-revisions"] = ItemState{On: fmt.Sprint(st.Revisions) == "10"}
		states["wp-pingbacks"] = ItemState{On: st.Ping == "closed" && fmt.Sprint(st.Pingback) != "1"}
		states["wp-xmlrpc"] = ItemState{On: s.BlockXMLRPC}
		states["wp-autoload"] = ItemState{Value: fmt.Sprintf("%d KB", (st.Autoload+512)/1024), Warn: st.Autoload > 800*1024}
	case "nextcloud":
		out, err := siteRun(ctx, s, 2*time.Minute, phpCLI(s.PHPVersion), "-d", "memory_limit=512M", "occ", "config:app:get", "core", "backgroundjobs_mode")
		cron := ItemState{On: err == nil && strings.TrimSpace(out) == "cron" && s.Cron == "nextcloud"}
		if err != nil {
			cron.Unavailable = "Nextcloud didn't answer: " + err.Error()
		}
		states["nc-cron"] = cron
		states["nc-memory"] = ItemState{On: s.PHPMemoryMB >= 512}
	case "matomo":
		_, err := os.Lstat(filepath.Join(s.DocRoot(), "config", "config.ini.php"))
		if err != nil {
			states["mt-cron"] = ItemState{Unavailable: "Finish Matomo's setup in the browser first"}
			break
		}
		_, gerr := siteRun(ctx, s, 30*time.Second, "/bin/grep", "-Eq", "^browser_archiving_disabled_enforce *= *\"?1", "config/config.ini.php")
		states["mt-cron"] = ItemState{On: gerr == nil && s.Cron == "matomo"}
	case "mediawiki":
		_, gerr := siteRun(ctx, s, 30*time.Second, "/bin/grep", "-q", mwJobsMark, "LocalSettings.php")
		states["mw-cron"] = ItemState{On: gerr == nil && s.Cron == "mediawiki"}
	case "venturi":
		// the timer is all: without it, Venturi runs waiting jobs now and
		// then when Studio or the checkout is open
		states["vt-cron"] = ItemState{On: s.Cron == "venturi"}
	}
	return map[string]any{"app": app, "states": states}, nil
}

const mwJobsMark = "# Project OWN: background jobs run on a timer"

// optimizeApply changes an item inside the site's app. Web server items
// (and the timer itself) are the panel's, through the site's settings.
func optimizeApply(ctx context.Context, s ols.Site, id string, on bool, log *logBuf) error {
	it, ok := optimize.Get(id)
	if !ok {
		return fmt.Errorf("unknown item %q", id)
	}
	if s.Kind != "php" {
		return errors.New("only PHP sites have these settings")
	}
	app := phpAppOf(s)
	if !slices.Contains(it.Apps, app) {
		return fmt.Errorf("%s isn't for this site", it.Title)
	}
	if it.Web {
		return nil
	}
	php := phpCLI(s.PHPVersion)
	constant := func(name, value string) error {
		if on {
			_, err := wp(ctx, s, "config", "set", name, value, "--raw", "--type=constant")
			return err
		}
		if _, err := wp(ctx, s, "config", "has", name, "--type=constant"); err != nil {
			return nil // already gone
		}
		_, err := wp(ctx, s, "config", "delete", name, "--type=constant")
		return err
	}
	switch id {
	case "wp-cache":
		if !on {
			_, err := wp(ctx, s, "plugin", "uninstall", "litespeed-cache", "--deactivate")
			return err
		}
		st, err := wpStatus(ctx, s)
		if err != nil {
			return err
		}
		if len(st.Others) > 0 {
			return fmt.Errorf("another cache plugin is active (%s): turn it off first, as two page caches conflict", strings.Join(st.Others, ", "))
		}
		log.Printf("Installing LiteSpeed Cache from WordPress.org")
		if _, err := wp(ctx, s, "plugin", "install", "litespeed-cache"); err != nil {
			return fmt.Errorf("couldn't install LiteSpeed Cache: %v", err)
		}
		if _, err := wp(ctx, s, "plugin", "verify-checksums", "litespeed-cache"); err != nil {
			wp(ctx, s, "plugin", "delete", "litespeed-cache")
			return fmt.Errorf("LiteSpeed Cache didn't match WordPress.org's checksums, so it was removed: %v", err)
		}
		_, err = wp(ctx, s, "plugin", "activate", "litespeed-cache")
		return err
	case "wp-cron":
		return constant("DISABLE_WP_CRON", "true")
	case "wp-file-edit":
		return constant("DISALLOW_FILE_EDIT", "true")
	case "wp-revisions":
		return constant("WP_POST_REVISIONS", "10")
	case "wp-pingbacks":
		flag, status := "0", "closed"
		if !on {
			flag, status = "1", "open"
		}
		if _, err := wp(ctx, s, "option", "update", "default_pingback_flag", flag); err != nil {
			return err
		}
		_, err := wp(ctx, s, "option", "update", "default_ping_status", status)
		return err
	case "wp-transients":
		out, err := wp(ctx, s, "transient", "delete", "--expired")
		log.Raw(strings.TrimSpace(out))
		return err
	case "wp-cleanup":
		out, err := wp(ctx, s, "eval", wpCleanupPHP)
		if err == nil {
			log.Printf("Deleted %s comments, posts and revisions", strings.TrimSpace(out))
		}
		return err
	case "nc-cron":
		mode := "background:cron"
		if !on {
			mode = "background:ajax"
		}
		_, err := siteRun(ctx, s, 2*time.Minute, php, "-d", "memory_limit=512M", "occ", mode)
		return err
	case "nc-indices":
		out, err := siteRun(ctx, s, 30*time.Minute, php, "-d", "memory_limit=512M", "occ", "db:add-missing-indices")
		log.Raw(sysx.Tail(out, 6))
		return err
	case "mt-cron":
		v := "1"
		if !on {
			v = "0"
		}
		_, err := siteRun(ctx, s, 2*time.Minute, php, "console", "config:set", "--section=General", "--key=browser_archiving_disabled_enforce", "--value="+v)
		return err
	case "mw-cron":
		return mwJobs(ctx, s, on)
	case "vt-cron":
		return nil // nothing to change inside Venturi: the timer is the site's setting
	}
	return fmt.Errorf("%s can't be changed here", it.Title)
}

// mwJobs adds or removes MediaWiki's "no jobs during page views" setting,
// in a marked block at the end of LocalSettings.php, as the site's user.
func mwJobs(ctx context.Context, s ols.Site, on bool) error {
	code := `$f = 'LocalSettings.php'; $s = file_get_contents($f); if ($s === false) { exit(1); }
$mark = '` + mwJobsMark + `';
$block = "\n" . $mark . "\n" . '$wgJobRunRate = 0;' . "\n# Project OWN: end\n";
$i = strpos($s, "\n" . $mark);
if ($i !== false) { $j = strpos($s, "# Project OWN: end\n", $i); $s = substr($s, 0, $i) . ($j === false ? '' : substr($s, $j + 19)); }
if (getenv('OWN_ON') === '1') { $s = rtrim($s, "\n") . "\n" . $block; }
if (file_put_contents($f, $s) === false) { exit(1); }`
	v := "0"
	if on {
		v = "1"
	}
	r, err := asSite(ctx, s, time.Minute, s.DocRoot(), []string{"OWN_ON=" + v}, phpCLI(s.PHPVersion), "-r", code)
	if err != nil {
		return fmt.Errorf("couldn't change LocalSettings.php: %s", sysx.Tail(r.Output, 2))
	}
	return nil
}

// tuneNewApp turns on a newly installed app's recommended items. One that
// fails (say, WordPress.org is unreachable) is left for the Optimize card.
func tuneNewApp(ctx context.Context, s ols.Site, ids []string, log *logBuf) {
	var done []string
	for _, id := range ids {
		it, _ := optimize.Get(id)
		if err := optimizeApply(ctx, s, id, true, log); err != nil {
			log.Printf("%s: not done (%v); turn it on from the site's Optimize card", it.Title, err)
			continue
		}
		done = append(done, strings.ToLower(it.Title[:1])+it.Title[1:])
	}
	if len(done) > 0 {
		log.Printf("Tuned: %s", strings.Join(done, ", "))
	}
}
