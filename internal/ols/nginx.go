package ols

// Nginx, a web server you can choose instead of OpenLiteSpeed. It serves the
// same sites the same way: each site's PHP runs as the site's own user (in a
// PHP-FPM pool of its own, with the same limits as OpenLiteSpeed's LSAPI),
// apps are forwarded with WebSockets, load balancers spread visitors and skip
// a backend that stops answering, and certificates and site logs are where
// they always were. Nginx runs as the same user as OpenLiteSpeed (nobody), so
// site files need no change when you switch.

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/projectownhq/own/internal/validate"
)

const (
	NginxRoot  = "/etc/nginx"
	NginxSites = NginxRoot + "/own" // one file per site, and the default one
	FPMSockets = "/run/php"
)

// Web servers to choose from.
const (
	OpenLiteSpeed = "openlitespeed"
	Nginx         = "nginx"
	Apache        = "apache"
)

// WebServers are the web servers Project OWN can run, the default first.
var WebServers = []string{OpenLiteSpeed, Nginx, Apache}

// FPMSocket is the socket of a site's PHP-FPM pool.
func FPMSocket(id string) string { return filepath.Join(FPMSockets, "own-"+id+".sock") }

// FPMPool is where a site's PHP-FPM pool is described, for its PHP version.
func FPMPool(version, id string) string {
	return filepath.Join("/etc/php", version, "fpm", "pool.d", "own-"+id+".conf")
}

// FPMBinary is the PHP command-line program for a version on Nginx or
// Apache (the PHP-FPM packages' own), such as /usr/bin/php8.4.
func FPMBinary(version string) string { return "/usr/bin/php" + version }

// RenderNginx returns every file Nginx needs, keyed by absolute path:
// nginx.conf itself, the default site, each site, and each PHP site's pool.
// HTTP2Directive is true for Nginx 1.25.1 and newer, which turn HTTP/2 on
// with "http2 on" rather than on the listen line.
func RenderNginx(c Config, http2Directive bool) (map[string][]byte, error) {
	sites, err := webSites(c)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	render := func(path string, t *template.Template, data any) error {
		var b bytes.Buffer
		if err := t.Execute(&b, data); err != nil {
			return err
		}
		files[path] = b.Bytes()
		return nil
	}
	if err := render(filepath.Join(NginxRoot, "nginx.conf"), nginxMainTmpl, nil); err != nil {
		return nil, err
	}
	if err := render(filepath.Join(NginxSites, "_default.conf"), nginxDefaultTmpl, map[string]any{"H2": http2Directive}); err != nil {
		return nil, err
	}
	for _, s := range sites {
		if s.Kind == "balancer" {
			if err := sameScheme(s); err != nil {
				return nil, fmt.Errorf("site %s: %w", s.Domain, err)
			}
		}
		if err := render(filepath.Join(NginxSites, s.ID+".conf"), nginxSiteTmpl, map[string]any{"S": s, "H2": http2Directive}); err != nil {
			return nil, err
		}
	}
	for path, text := range RenderFPMPools(c) {
		files[path] = text
	}
	return files, nil
}

// webSites checks the sites as Render does and leaves out workers.
func webSites(c Config) ([]Site, error) {
	if strings.ContainsAny(c.ServerName, " \t\n{};") {
		return nil, fmt.Errorf("bad server name %q", c.ServerName)
	}
	seen := map[string]string{}
	var out []Site
	for _, s := range c.Sites {
		if err := s.Validate(); err != nil {
			return nil, fmt.Errorf("site %s: %w", s.Domain, err)
		}
		for _, d := range append([]string{s.Domain}, s.Aliases...) {
			if other, dup := seen[d]; dup {
				return nil, fmt.Errorf("%s is used by two sites (%s and %s)", d, other, s.Domain)
			}
			seen[d] = s.Domain
		}
		if !s.Worker {
			out = append(out, s)
		}
	}
	return out, nil
}

// sameScheme: Nginx sends all of a load balancer's visitors with one scheme,
// so its backends must all be http:// or all https://.
func sameScheme(s Site) error {
	first := ""
	for _, b := range s.Backends {
		scheme, _, _, err := b.Parse()
		if err != nil {
			return err
		}
		if first == "" {
			first = scheme
		} else if scheme != first {
			return fmt.Errorf("with Nginx, a load balancer's backends must all be http:// or all https://")
		}
	}
	return nil
}

func backendScheme(s Site) string {
	if len(s.Backends) > 0 {
		if scheme, _, _, err := s.Backends[0].Parse(); err == nil {
			return scheme
		}
	}
	return "http"
}

// backendHosts are a load balancer's backends as host:port, less one taken
// out for a drill.
func backendHosts(s Site) []string {
	var out []string
	for i, b := range s.Backends {
		if i+1 == s.Drain {
			continue
		}
		addr := b.OLSAddress()
		out = append(out, strings.TrimPrefix(addr, "https://"))
	}
	return out
}

// RenderFPMPools describes a PHP-FPM pool for each PHP site, as its own user
// with the same limits as on OpenLiteSpeed: up to 10 PHP processes, started
// when needed and stopped after a minute idle (10 minutes when kept warm).
func RenderFPMPools(c Config) map[string][]byte {
	files := map[string][]byte{}
	for _, s := range c.Sites {
		if s.Kind != "php" || s.Worker || validate.PHPVersion(s.PHPVersion) != nil {
			continue
		}
		var b bytes.Buffer
		fpmPoolTmpl.Execute(&b, s)
		files[FPMPool(s.PHPVersion, s.ID)] = b.Bytes()
	}
	return files
}

var nginxFuncs = template.FuncMap{
	"domains":   func(s Site) string { return strings.Join(append([]string{s.Domain}, s.Aliases...), " ") },
	"key":       func(d string) string { k, _ := CertFiles(d); return k },
	"cert":      func(d string) string { _, c := CertFiles(d); return c },
	"fpm":       FPMSocket,
	"acme":      func() string { return ACMERoot },
	"default":   func() string { return DefaultDir },
	"scheme":    backendScheme,
	"backends":  backendHosts,
	"webuser":   func() string { return WebUser + " " + WebGroup },
	"staticExt": func() string { return staticExt },
}

const staticExt = `css|js|mjs|png|jpe?g|gif|webp|avif|svg|ico|woff2?|ttf|otf|eot`

var nginxMainTmpl = template.Must(template.New("nginx").Funcs(nginxFuncs).Parse(`# Generated by Project OWN. Don't edit: the panel rewrites this file.
user {{webuser}};
worker_processes auto;
pid /run/nginx.pid;
error_log /var/log/nginx/error.log warn;
include /etc/nginx/modules-enabled/*.conf;

events {
  worker_connections 4096;
}

http {
  sendfile on;
  tcp_nopush on;
  types_hash_max_size 2048;
  server_tokens off;
  include /etc/nginx/mime.types;
  default_type application/octet-stream;
  client_max_body_size 512m;
  ssl_protocols TLSv1.2 TLSv1.3;
  ssl_prefer_server_ciphers off;
  ssl_session_cache shared:own_ssl:10m;
  gzip on;
  gzip_comp_level 6;
  gzip_min_length 300;
  gzip_vary on;
  gzip_proxied any;
  gzip_types text/plain text/css text/xml application/json application/javascript text/javascript application/xml application/rss+xml image/svg+xml;
  access_log /var/log/nginx/access.log;
  map $http_upgrade $connection_upgrade {
    default upgrade;
    '' close;
  }
  include ` + NginxSites + `/*.conf;
}
`))

var nginxDefaultTmpl = template.Must(template.New("nginx-default").Funcs(nginxFuncs).Parse(`# Generated by Project OWN: answers for addresses that have no site yet.
server {
  listen 80 default_server;
  listen [::]:80 default_server;
  listen 443 ssl{{if not .H2}} http2{{end}} default_server;
  listen [::]:443 ssl{{if not .H2}} http2{{end}} default_server;
{{- if .H2}}
  http2 on;
{{- end}}
  server_name _;
  ssl_certificate {{cert "default"}};
  ssl_certificate_key {{key "default"}};
  root {{default}}/public;
  index index.html;
  location ^~ /.well-known/acme-challenge/ {
    alias {{acme}}/;
    default_type text/plain;
  }
  location / {
    try_files $uri $uri/ =404;
  }
}
`))

var nginxSiteTmpl = template.Must(template.New("nginx-site").Funcs(nginxFuncs).Parse(`# Generated by Project OWN for {{.S.Domain}}. Don't edit: the panel rewrites this file.
{{- $s := .S}}
{{- if eq $s.Kind "balancer"}}
# A load balancer: each visitor goes to the least busy backend; one that
# stops answering is skipped, and tried again 10 seconds later.
upstream own_{{$s.ID}}_lb {
  least_conn;
{{- range backends $s}}
  server {{.}} max_fails=1 fail_timeout=10s;
{{- end}}
  keepalive 16;
}
{{- end}}

server {
  listen 80;
  listen [::]:80;
  listen 443 ssl{{if not .H2}} http2{{end}};
  listen [::]:443 ssl{{if not .H2}} http2{{end}};
{{- if .H2}}
  http2 on;
{{- end}}
  server_name {{domains $s}};
  ssl_certificate {{cert $s.Domain}};
  ssl_certificate_key {{key $s.Domain}};
  access_log {{$s.Root}}/logs/access.log combined;
  error_log {{$s.Root}}/logs/error.log warn;

  location ^~ /.well-known/acme-challenge/ {
    alias {{acme}}/{{$s.Domain}}/;
    default_type text/plain;
  }
{{- if or $s.Forwards (eq $s.Kind "balancer")}}

  # Forward everything (except certificate checks above), WebSockets too.
  location / {
{{- if eq $s.Kind "balancer"}}
    proxy_pass {{scheme $s}}://own_{{$s.ID}}_lb;
    proxy_next_upstream error timeout http_502 http_503 http_504;
    proxy_ssl_verify off;
    proxy_ssl_server_name on;
{{- else}}
    proxy_pass http://127.0.0.1:{{$s.ProxyPort}};
{{- end}}
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;
    proxy_buffering off;
  }
{{- else}}
  root {{$s.DocRoot}};
  index{{if eq $s.Kind "php"}} index.php{{end}} index.html;

  # Hidden files (.env, .git, .htaccess) are never served.
  location ~ /\.(?!well-known/) {
    deny all;
  }
  location ~* \.({{staticExt}})$ {
    expires 7d;
    try_files $uri {{if eq $s.Kind "php"}}/index.php?$args{{else}}=404{{end}};
  }
{{- if eq $s.Kind "php"}}
{{- if $s.BlockXMLRPC}}

  # XML-RPC is turned off on the site's Optimize card.
  location = /xmlrpc.php {
    return 403;
  }
{{- end}}

  # Pretty links (WordPress, Laravel and most PHP apps): what isn't a file
  # goes to index.php. Nginx doesn't read .htaccess files.
  location / {
    try_files $uri $uri/ /index.php?$args;
  }
  location ~ \.php$ {
    try_files $uri =404;
    fastcgi_split_path_info ^(.+\.php)(/.+)$;
    include fastcgi_params;
    fastcgi_param SCRIPT_FILENAME $document_root$fastcgi_script_name;
    fastcgi_param HTTPS $https if_not_empty;
    fastcgi_pass unix:{{fpm $s.ID}};
    fastcgi_read_timeout 300s;
  }
{{- else}}
  location / {
    try_files $uri $uri/ =404;
  }
{{- end}}
{{- end}}
}
`))

var fpmPoolTmpl = template.Must(template.New("fpm").Funcs(nginxFuncs).Parse(`; Generated by Project OWN for {{.Domain}}. Don't edit: the panel rewrites this file.
[own_{{.ID}}]
user = {{.SysUser}}
group = {{.SysUser}}
listen = {{fpm .ID}}
listen.owner = ` + WebUser + `
listen.group = ` + WebGroup + `
listen.mode = 0660
pm = ondemand
pm.max_children = {{.Limits.Workers}}
pm.process_idle_timeout = {{if .KeepWarm}}600s{{else}}60s{{end}}
pm.max_requests = 500
php_admin_value[open_basedir] = {{.Root}}/:/usr/share/php/
php_admin_value[upload_tmp_dir] = {{.Root}}/tmp
php_admin_value[session.save_path] = {{.Root}}/tmp
php_admin_value[sys_temp_dir] = {{.Root}}/tmp
php_admin_value[error_log] = syslog
; PHP as packaged never cleans up old sessions (gc_probability 0).
php_admin_value[session.gc_probability] = 1
; A phone photo is 3 to 5 MB; PHP's own limit is 2 MB. Apps may change these.
php_value[upload_max_filesize] = 64M
php_value[post_max_size] = 64M
{{- if .PHPMemoryMB}}
php_value[memory_limit] = {{.PHPMemoryMB}}M
{{- end}}
`))
