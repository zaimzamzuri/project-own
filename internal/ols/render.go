// Package ols generates OpenLiteSpeed's configuration from the panel's state.
// The generated files are the whole configuration: the panel is the single
// place where settings live, and OpenLiteSpeed's own admin console is off.
package ols

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/template"

	"github.com/projectownhq/own/internal/balancer"
	"github.com/projectownhq/own/internal/runtimes"
	"github.com/projectownhq/own/internal/validate"
)

const (
	ServerRoot = "/usr/local/lsws"
	SitesRoot  = "/srv/own/sites"
	DefaultDir = "/srv/own/default"
	ACMERoot   = "/srv/own/acme"
	SSLRoot    = "/etc/own/ssl"
	WebUser    = "nobody"
	WebGroup   = "nogroup"
)

// Site is what the generator needs to know about one site.
type Site struct {
	ID      string   `json:"id"`
	Domain  string   `json:"domain"`
	Aliases []string `json:"aliases,omitempty"`
	// Kind is php, static, proxy (an app on this server that you run), or a
	// kind of app Project OWN runs for you (node, python, bun, deno, go,
	// java or command: see package runtimes).
	Kind       string `json:"kind"`
	PHPVersion string `json:"phpVersion,omitempty"`
	ProxyPort  int    `json:"proxyPort,omitempty"` // proxy and apps: the app's port on 127.0.0.1
	SysUser    string `json:"sysUser"`
	// App is the catalogue app (its ID) a proxy site is the front of: its
	// containers run in the site user's slice, held to the site's limits.
	App string `json:"app,omitempty"`
	// Runtime is an app's runtime version, such as node@22; empty runs it on
	// the server's own Node.js or Python package (or, for command, nothing).
	Runtime string `json:"runtime,omitempty"`
	// Worker is an app with no website, such as a Discord bot: it runs, but
	// the web server doesn't serve it.
	Worker bool `json:"worker,omitempty"`

	// A PHP site's tuning, from its Optimize card (package optimize).
	Tune

	// Backends are a load balancer's servers (kind balancer).
	Backends []balancer.Backend `json:"backends,omitempty"`
	// Drain takes backend number Drain (from 1) out of a load balancer for a
	// failover drill; 0 takes none out. It's never saved.
	Drain int `json:"drain,omitempty"`
	// Tasks are the site's own scheduled commands (cron jobs), each run as
	// the site's user on a timer.
	Tasks []Task `json:"tasks,omitempty"`
	// Limits are the site's share of the server's CPU, memory, processes
	// and PHP requests at once.
	Limits Limits `json:"limits,omitzero"`
	// Preview is an extra name the site answers to over plain HTTP, to try
	// it before its domain points at the server: SITEID.A-B-C-D.sslip.io (a
	// public wildcard DNS service), or SITEID under the owner's own wildcard
	// domain. Never given a certificate.
	Preview string `json:"preview,omitempty"`
	// CGroups has OpenLiteSpeed start the site's PHP in the site user's
	// systemd slice, where its limits apply and its use is counted. The
	// helper sets it when the server can (see Config.CGroups).
	CGroups bool `json:"-"`
}

// Tune is how a PHP site is tuned beyond the defaults every site gets.
type Tune struct {
	// BlockXMLRPC answers xmlrpc.php with 403 Forbidden at the web server,
	// before WordPress starts (Jetpack and old publishing apps need it).
	BlockXMLRPC bool `json:"blockXmlrpc,omitempty"`
	// KeepWarm keeps the site's PHP, and its OPcache, for 10 minutes after
	// the last visit instead of 1, so the next visit is fast. It costs memory.
	KeepWarm bool `json:"keepWarm,omitempty"`
	// PHPMemoryMB raises PHP's memory limit (256, 512 or 1024; 0 is PHP's own).
	PHPMemoryMB int `json:"phpMemoryMb,omitempty"`
	// Cron runs the background jobs of the PHP app on the site, every few
	// minutes as the site's user (see CronApps).
	Cron string `json:"cron,omitempty"`
}

// Task is a command a site runs on a schedule.
type Task struct {
	ID      string `json:"id"`
	Command string `json:"command"`       // one line, run by /bin/sh in the site's public folder
	Every   string `json:"every"`         // minute, 5m, 15m, 30m, hourly, daily or weekly
	At      string `json:"at,omitempty"`  // HH:MM, server time, for daily and weekly (weekly: Mondays)
	Off     bool   `json:"off,omitempty"` // kept, not run
}

var (
	taskIDRe = regexp.MustCompile(`^[a-z0-9]{12}$`)
	taskAtRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

// Calendar is the task's schedule as systemd's OnCalendar takes it.
func (t Task) Calendar() string {
	switch t.Every {
	case "minute":
		return "*:*:00"
	case "5m", "15m", "30m":
		return "*:0/" + strings.TrimSuffix(t.Every, "m") + ":00"
	case "hourly":
		return "*:00:00"
	case "daily":
		return "*-*-* " + t.At + ":00"
	case "weekly":
		return "Mon *-*-* " + t.At + ":00"
	}
	return ""
}

// Validate checks a task: its command is one line, and its schedule one of
// those offered.
func (t Task) Validate() error {
	if !taskIDRe.MatchString(t.ID) {
		return fmt.Errorf("invalid task id")
	}
	if c := strings.TrimSpace(t.Command); c == "" || len(c) > 1000 || strings.ContainsAny(c, "\n\r\x00") {
		return fmt.Errorf("a task's command is one line, up to 1,000 characters")
	}
	if t.Calendar() == "" {
		return fmt.Errorf("a task runs every minute, every 5, 15 or 30 minutes, hourly, daily or weekly")
	}
	if (t.Every == "daily" || t.Every == "weekly") && !taskAtRe.MatchString(t.At) {
		return fmt.Errorf("give the time it runs, such as 03:30")
	}
	return nil
}

// CronApps are the PHP apps whose background jobs Project OWN can run.
var CronApps = []string{"wordpress", "nextcloud", "matomo", "mediawiki", "venturi"}

// Root is the site's directory; DocRoot is what the web serves.
func (s Site) Root() string    { return filepath.Join(SitesRoot, s.Domain) }
func (s Site) DocRoot() string { return filepath.Join(s.Root(), "public") }

// Forwards says whether the site hands its visitors to an app on a port.
func (s Site) Forwards() bool { return (s.Kind == "proxy" || s.RunsApp()) && !s.Worker }

// RunsApp says whether Project OWN runs the site's app (Node.js or Python).
func (s Site) RunsApp() bool { _, ok := runtimes.KindOf(s.Kind); return ok }

// Validate checks every field that ends up in a config file.
func (s Site) Validate() error {
	if err := validate.ID(s.ID); err != nil {
		return err
	}
	if err := validate.Domain(s.Domain); err != nil {
		return err
	}
	for _, a := range s.Aliases {
		if err := validate.Domain(a); err != nil {
			return err
		}
	}
	if s.SysUser != SysUser(s.ID) {
		return fmt.Errorf("unexpected system user %q", s.SysUser)
	}
	if s.App != "" {
		if s.Kind != "proxy" {
			return fmt.Errorf("only an app's own site fronts it")
		}
		if err := validate.ID(s.App); err != nil {
			return err
		}
	}
	if s.Worker && !s.RunsApp() {
		return fmt.Errorf("only an app Project OWN runs can be a worker")
	}
	if (len(s.Backends) > 0 || s.Drain != 0) && s.Kind != "balancer" {
		return fmt.Errorf("only a load balancer has backends")
	}
	if s.Tune != (Tune{}) && s.Kind != "php" {
		return fmt.Errorf("only a PHP site has these settings")
	}
	if err := s.Limits.Validate(); err != nil {
		return err
	}
	if s.Preview != "" && !PreviewOK(s.ID, s.Preview) {
		return fmt.Errorf("bad preview address %q", s.Preview)
	}
	if s.Limits.PHPWorkers != 0 && s.Kind != "php" {
		return fmt.Errorf("only a PHP site serves PHP requests")
	}
	switch s.PHPMemoryMB {
	case 0, 256, 512, 1024:
	default:
		return fmt.Errorf("PHP's memory limit can be 256, 512 or 1024 MB, not %d", s.PHPMemoryMB)
	}
	if s.Cron != "" && !slices.Contains(CronApps, s.Cron) {
		return fmt.Errorf("unknown app %q for background jobs", s.Cron)
	}
	if s.RunsApp() {
		if s.ProxyPort < 1024 || s.ProxyPort > 65535 {
			return fmt.Errorf("the app's port must be between 1024 and 65535, not %d", s.ProxyPort)
		}
		if _, _, err := runtimes.Parse(s.Kind, s.Runtime); err != nil {
			return err
		}
		return nil
	} else if s.Runtime != "" {
		return fmt.Errorf("only an app has a runtime")
	}
	switch s.Kind {
	case "static":
	case "balancer":
		if err := balancer.Check(s.Backends, "/", 0); err != nil {
			return err
		}
		if s.Drain < 0 || s.Drain > len(s.Backends) || (s.Drain > 0 && len(s.Backends) < 2) {
			return fmt.Errorf("no backend %d to take out", s.Drain)
		}
	case "proxy":
		if s.ProxyPort < 1024 || s.ProxyPort > 65535 {
			return fmt.Errorf("the app's port must be between 1024 and 65535, not %d", s.ProxyPort)
		}
	case "php":
		if err := validate.PHPVersion(s.PHPVersion); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown site kind %q", s.Kind)
	}
	return nil
}

// SysUser is the Linux account a site's files and PHP run as.
func SysUser(id string) string { return "own_" + id }

// PHPBinary is the LSAPI PHP for a version such as 8.4.
func PHPBinary(version string) string {
	return filepath.Join(ServerRoot, "lsphp"+validate.PHPPackageVersion(version), "bin", "lsphp")
}

// CertFiles returns the key and certificate paths for a domain ("default" for the fallback).
func CertFiles(domain string) (key, cert string) {
	return filepath.Join(SSLRoot, domain, "key.pem"), filepath.Join(SSLRoot, domain, "fullchain.pem")
}

// Config is the whole desired web server setup.
type Config struct {
	ServerName string
	Sites      []Site
	// CGroups says the server can run each site's PHP in its user's
	// systemd slice (cgroups v2 under systemd). Only the helper knows, so
	// it sets this just before rendering.
	CGroups bool `json:"-"`
}

// Files returns every file to write, keyed by absolute path.
func Render(c Config) (map[string][]byte, error) {
	sites := append([]Site(nil), c.Sites...)
	sort.Slice(sites, func(i, j int) bool { return sites[i].Domain < sites[j].Domain })
	seen := map[string]string{}
	for _, s := range sites {
		if err := s.Validate(); err != nil {
			return nil, fmt.Errorf("site %s: %w", s.Domain, err)
		}
		for _, d := range append([]string{s.Domain}, s.Aliases...) {
			if other, dup := seen[d]; dup {
				return nil, fmt.Errorf("%s is used by two sites (%s and %s)", d, other, s.Domain)
			}
			seen[d] = s.Domain
		}
	}
	// Workers have no website: they run, but the web server leaves them out.
	web := sites[:0:0]
	for _, s := range sites {
		if !s.Worker {
			web = append(web, s)
		}
	}
	sites = web
	if strings.ContainsAny(c.ServerName, " \t\n{}") {
		return nil, fmt.Errorf("bad server name %q", c.ServerName)
	}
	files := map[string][]byte{}
	var buf bytes.Buffer
	if err := serverTmpl.Execute(&buf, map[string]any{"C": c, "Sites": sites}); err != nil {
		return nil, err
	}
	files[filepath.Join(ServerRoot, "conf", "httpd_config.conf")] = buf.Bytes()
	buf = bytes.Buffer{}
	if err := defaultVhostTmpl.Execute(&buf, nil); err != nil {
		return nil, err
	}
	files[filepath.Join(ServerRoot, "conf", "vhosts", "_default", "vhconf.conf")] = buf.Bytes()
	for _, s := range sites {
		var b bytes.Buffer
		s.CGroups = c.CGroups
		if err := vhostTmpl.Execute(&b, s); err != nil {
			return nil, err
		}
		files[filepath.Join(ServerRoot, "conf", "vhosts", s.ID, "vhconf.conf")] = b.Bytes()
	}
	return files, nil
}

var funcs = template.FuncMap{
	"domains": func(s Site) string { return strings.Join(s.Names(), ", ") },
	"key":     func(d string) string { k, _ := CertFiles(d); return k },
	"cert":    func(d string) string { _, c := CertFiles(d); return c },
	"php":     PHPBinary,
	// The version is in the socket name so that after a switch, no request
	// can reach a PHP process of the old version that is still shutting down.
	"phpv": validate.PHPPackageVersion,
	"acme": func() string { return ACMERoot + "/" },
	// workers are a load balancer's backends, less one taken out for a drill.
	"workers": func(s Site) string {
		var w []string
		for i := range s.Backends {
			if i+1 != s.Drain {
				w = append(w, fmt.Sprintf("proxy::own_%s_b%d", s.ID, i))
			}
		}
		return strings.Join(w, ", ")
	},
	"default": func() string { return DefaultDir + "/" },
}

var serverTmpl = template.Must(template.New("server").Funcs(funcs).Parse(`# Generated by Project OWN. Don't edit: the panel rewrites this file.
serverName                {{.C.ServerName}}
user                      ` + WebUser + `
group                     ` + WebGroup + `
priority                  0
autoRestart               1
chrootPath                /
enableChroot              0
inMemBufSize              32M
swappingDir               /tmp/lshttpd/swap
autoFix503                1
gracefulRestartTimeout    300
mime                      conf/mime.properties
showVersionNumber         0
adminEmails               root@localhost
indexFiles                index.html, index.php
disableWebAdmin           1

errorlog logs/error.log {
  logLevel                WARN
  debugLevel              0
  rollingSize             10M
  enableStderrLog         1
}

accessLog logs/access.log {
  rollingSize             10M
  keepDays                14
  compressArchive         1
  logReferer              1
  logUserAgent            1
}

expires {
  enableExpires           1
  expiresByType           image/*=A604800,text/css=A604800,text/javascript=A604800,application/javascript=A604800,application/x-javascript=A604800,font/*=A604800,application/font-woff=A604800,application/x-font-woff=A604800,application/x-font-ttf=A604800,application/vnd.ms-fontobject=A604800
}

tuning {
  maxConnections          4000
  maxSSLConnections       4000
  connTimeout             300
  maxKeepAliveReq         1000
  keepAliveTimeout        5
  eventDispatcher         best
  maxCachedFileSize       4096
  totalInMemCacheSize     16M
  maxMMapFileSize         256K
  totalMMapCacheSize      32M
  useSendfile             1
  fileETag                28
  maxReqURLLen            32768
  maxReqHeaderSize        65536
  maxReqBodySize          512M
  maxDynRespHeaderSize    32768
  maxDynRespSize          2047M
  enableGzipCompress      1
  enableBrCompress        4
  enableDynGzipCompress   1
  gzipCompressLevel       6
  brStaticCompressLevel   6
  compressibleTypes       default
  gzipAutoUpdateStatic    1
  gzipMinFileSize         300
  quicEnable              1
  quicShmDir              /dev/shm/ols
}

accessDenyDir {
  dir                     /
  dir                     /etc/*
  dir                     /dev/*
  dir                     conf/*
  dir                     admin/conf/*
}

fileAccessControl {
  followSymbolLink        1
  checkSymbolLink         0
  requiredPermissionMask  000
  restrictedPermissionMask 000
}

perClientConnLimit {
  staticReqPerSec         0
  dynReqPerSec            0
  outBandwidth            0
  inBandwidth             0
  softLimit               10000
  hardLimit               10000
  gracePeriod             15
  banPeriod               300
}

CGIRLimit {
{{- if .C.CGroups}}
  cgroups                 1
{{- end}}
  maxCGIInstances         20
  minUID                  11
  minGID                  10
  priority                0
  CPUSoftLimit            10
  CPUHardLimit            50
  memSoftLimit            2047M
  memHardLimit            2047M
  procSoftLimit           400
  procHardLimit           450
}

accessControl {
  allow                   ALL
}

module cache {
  ls_enabled              1
  checkPrivateCache       1
  checkPublicCache        1
  maxCacheObjSize         10000000
  maxStaleAge             200
  qsCache                 1
  reqCookieCache          1
  respCookieCache         1
  ignoreReqCacheCtrl      1
  ignoreRespCacheCtrl     0
  enableCache             0
  expireInSeconds         3600
  enablePrivateCache      0
  privateExpireInSeconds  3600
}

virtualHost _default {
  vhRoot                  {{default}}
  allowSymbolLink         0
  enableScript            0
  restrained              1
  setUIDMode              0
  configFile              conf/vhosts/_default/vhconf.conf
}
{{range .Sites}}
virtualHost {{.ID}} {
  vhRoot                  {{.Root}}/
  allowSymbolLink         1
  enableScript            {{if eq .Kind "php"}}1{{else}}0{{end}}
  restrained              1
  setUIDMode              2
  configFile              conf/vhosts/{{.ID}}/vhconf.conf
}
{{end}}
listener HTTP {
  address                 *:80
  secure                  0
{{- range .Sites}}
  map                     {{.ID}} {{domains .}}
{{- end}}
  map                     _default *
}

listener HTTPS {
  address                 *:443
  secure                  1
  keyFile                 {{key "default"}}
  certFile                {{cert "default"}}
  certChain               1
  sslProtocol             24
  enableQuic              1
{{- range .Sites}}
  map                     {{.ID}} {{domains .}}
{{- end}}
  map                     _default *
}
`))

var vhostTmpl = template.Must(template.New("vhost").Funcs(funcs).Parse(`# Generated by Project OWN for {{.Domain}}. Don't edit: the panel rewrites this file.
docRoot                   $VH_ROOT/public/
enableGzip                1
enableBr                  1
{{- if and .CGroups (eq .Kind "php")}}
cgroups                   2
{{- end}}

errorlog $VH_ROOT/logs/error.log {
  useServer               0
  logLevel                WARN
  rollingSize             10M
}

accessLog $VH_ROOT/logs/access.log {
  useServer               0
  rollingSize             10M
  keepDays                14
  compressArchive         1
  logReferer              1
  logUserAgent            1
}

{{- if not (or .Forwards (eq .Kind "balancer"))}}
index {
  useServer               0
  indexFiles              {{if eq .Kind "php"}}index.php, {{end}}index.html
  autoIndex               0
}
{{end}}

context /.well-known/acme-challenge/ {
  location                {{acme}}{{.Domain}}/
  allowBrowse             1
}
{{- if not (or .Forwards (eq .Kind "balancer"))}}

# Hidden files (.env, .git, .htaccess) are never served; /.well-known/ is.
context exp:/\.(?!well-known/) {
  allowBrowse             0
}
{{- end}}
{{- if .BlockXMLRPC}}

# XML-RPC is turned off on the site's Optimize card.
context exp:^/xmlrpc\.php {
  allowBrowse             0
}
{{- end}}

rewrite {
  enable                  1
  autoLoadHtaccess        1
}
{{if .Forwards}}
# Forward everything (except certificate checks above) to the app, which
# listens only on 127.0.0.1, including WebSocket connections.
extprocessor own_{{.ID}}_app {
  type                    proxy
  address                 127.0.0.1:{{.ProxyPort}}
  maxConns                100
  pcKeepAliveTimeout      60
  initTimeout             60
  retryTimeout            0
  respBuffer              0
}

context / {
  type                    proxy
  handler                 own_{{.ID}}_app
  addDefaultCharset       off
}

websocket / {
  address                 127.0.0.1:{{.ProxyPort}}
}
{{end}}
{{if eq .Kind "balancer"}}
# A load balancer: each visitor goes to the least busy backend; one that
# stops answering is skipped, and tried again 10 seconds later.
{{- range $i, $b := .Backends}}

extprocessor own_{{$.ID}}_b{{$i}} {
  type                    proxy
  address                 {{$b.OLSAddress}}
  maxConns                200
  pcKeepAliveTimeout      60
  initTimeout             10
  retryTimeout            10
  respBuffer              0
}
{{- end}}

extprocessor own_{{.ID}}_lb {
  type                    loadbalancer
  workers                 {{workers .}}
}

context / {
  type                    loadbalancer
  handler                 own_{{.ID}}_lb
  addDefaultCharset       off
}
{{end}}
{{if eq .Kind "php"}}
extprocessor own_{{.ID}} {
  type                    lsapi
  address                 uds://tmp/lshttpd/own_{{.ID}}_php{{phpv .PHPVersion}}.sock
  maxConns                {{.Limits.Workers}}
  env                     PHP_LSAPI_CHILDREN={{.Limits.Workers}}
  env                     LSAPI_AVOID_FORK=200M
  env                     LSAPI_MAX_IDLE=60
  initTimeout             60
  retryTimeout            0
  persistConn             1
  respBuffer              0
  autoStart               2
  path                    {{php .PHPVersion}}
  extUser                 {{.SysUser}}
  extGroup                {{.SysUser}}
  extMaxIdleTime          {{if .KeepWarm}}600{{else}}60{{end}}
  memSoftLimit            2047M
  memHardLimit            2047M
  procSoftLimit           400
  procHardLimit           500
}

scripthandler {
  add                     lsapi:own_{{.ID}} php
}

phpIniOverride {
  php_admin_value open_basedir "{{.Root}}/:/usr/share/php/"
  php_admin_value upload_tmp_dir "{{.Root}}/tmp"
  php_admin_value session.save_path "{{.Root}}/tmp"
  php_admin_value sys_temp_dir "{{.Root}}/tmp"
  php_admin_value error_log syslog
  # PHP as packaged never cleans up old sessions (gc_probability 0).
  php_admin_value session.gc_probability 1
  # A phone photo is 3 to 5 MB; PHP's own limit is 2 MB. Apps may change these.
  php_value upload_max_filesize 64M
  php_value post_max_size 64M
{{- if .PHPMemoryMB}}
  php_value memory_limit {{.PHPMemoryMB}}M
{{- end}}
}
{{end}}
vhssl {
  keyFile                 {{key .Domain}}
  certFile                {{cert .Domain}}
  certChain               1
  sslProtocol             24
  enableQuic              1
}
`))

var defaultVhostTmpl = template.Must(template.New("default").Funcs(funcs).Parse(`# Generated by Project OWN: answers for addresses that have no site yet.
docRoot                   $VH_ROOT/public/
index {
  useServer               0
  indexFiles              index.html
  autoIndex               0
}
context /.well-known/acme-challenge/ {
  location                {{acme}}
  allowBrowse             1
}
`))
