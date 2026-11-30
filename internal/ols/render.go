// Package ols generates OpenLiteSpeed's configuration from the panel's state.
// The generated files are the whole configuration: the panel is the single
// place where settings live, and OpenLiteSpeed's own admin console is off.
package ols

import (
	"bytes"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"text/template"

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
	// Runtime is an app's runtime version, such as node@22; empty runs it on
	// the server's own Node.js or Python package (or, for command, nothing).
	Runtime string `json:"runtime,omitempty"`
	// Worker is an app with no website, such as a Discord bot: it runs, but
	// the web server doesn't serve it.
	Worker bool `json:"worker,omitempty"`
}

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
	if s.Worker && !s.RunsApp() {
		return fmt.Errorf("only an app Project OWN runs can be a worker")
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
		if err := vhostTmpl.Execute(&b, s); err != nil {
			return nil, err
		}
		files[filepath.Join(ServerRoot, "conf", "vhosts", s.ID, "vhconf.conf")] = b.Bytes()
	}
	return files, nil
}

var funcs = template.FuncMap{
	"domains": func(s Site) string { return strings.Join(append([]string{s.Domain}, s.Aliases...), ", ") },
	"key":     func(d string) string { k, _ := CertFiles(d); return k },
	"cert":    func(d string) string { _, c := CertFiles(d); return c },
	"php":     PHPBinary,
	// The version is in the socket name so that after a switch, no request
	// can reach a PHP process of the old version that is still shutting down.
	"phpv":    validate.PHPPackageVersion,
	"acme":    func() string { return ACMERoot + "/" },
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
  expiresByType           image/*=A604800,text/css=A604800,application/javascript=A604800,font/*=A604800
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

{{- if not .Forwards}}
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
{{if eq .Kind "php"}}
extprocessor own_{{.ID}} {
  type                    lsapi
  address                 uds://tmp/lshttpd/own_{{.ID}}_php{{phpv .PHPVersion}}.sock
  maxConns                10
  env                     PHP_LSAPI_CHILDREN=10
  env                     LSAPI_AVOID_FORK=200M
  env                     PHP_LSAPI_MAX_IDLE=60
  initTimeout             60
  retryTimeout            0
  persistConn             1
  respBuffer              0
  autoStart               2
  path                    {{php .PHPVersion}}
  extUser                 {{.SysUser}}
  extGroup                {{.SysUser}}
  extMaxIdleTime          60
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
