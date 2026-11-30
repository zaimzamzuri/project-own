package ols

import (
	"strings"
	"testing"

	"github.com/projectownhq/own/internal/balancer"
)

func webConfig() Config {
	return Config{ServerName: "own", Sites: []Site{
		{ID: "aaaaaaaaaaaa", Domain: "wp.example.com", Aliases: []string{"www.wp.example.com"}, Kind: "php", PHPVersion: "8.4", SysUser: SysUser("aaaaaaaaaaaa"),
			Tune: Tune{BlockXMLRPC: true, KeepWarm: true, PHPMemoryMB: 512}},
		{ID: "bbbbbbbbbbbb", Domain: "static.example.com", Kind: "static", SysUser: SysUser("bbbbbbbbbbbb")},
		{ID: "cccccccccccc", Domain: "api.example.com", Kind: "node", ProxyPort: 30001, SysUser: SysUser("cccccccccccc")},
		{ID: "dddddddddddd", Domain: "bot.example.com", Kind: "node", ProxyPort: 30002, Worker: true, SysUser: SysUser("dddddddddddd")},
		{ID: "eeeeeeeeeeee", Domain: "lb.example.com", Kind: "balancer", SysUser: SysUser("eeeeeeeeeeee"), Drain: 2,
			Backends: []balancer.Backend{{Address: "10.0.0.1:8080"}, {Address: "10.0.0.2:8080"}, {Address: "10.0.0.3:8080"}}},
	}}
}

func has(t *testing.T, name, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q:\n%s", name, w, text)
		}
	}
}

func TestRenderNginx(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		f, err := RenderNginx(webConfig(), h2)
		if err != nil {
			t.Fatal(err)
		}
		has(t, "nginx.conf", string(f["/etc/nginx/nginx.conf"]), "user nobody nogroup;", "include /etc/nginx/own/*.conf;", "server_tokens off;")
		wp := string(f["/etc/nginx/own/aaaaaaaaaaaa.conf"])
		has(t, "the PHP site", wp, "server_name wp.example.com www.wp.example.com;", "fastcgi_pass unix:/run/php/own-aaaaaaaaaaaa.sock;",
			"location = /xmlrpc.php {\n    return 403;", "try_files $uri $uri/ /index.php?$args;", "alias /srv/own/acme/wp.example.com/;",
			"access_log /srv/own/sites/wp.example.com/logs/access.log combined;", "ssl_certificate /etc/own/ssl/wp.example.com/fullchain.pem;",
			"location ~ /\\.(?!well-known/)")
		if h2 != strings.Contains(wp, "http2 on;") || h2 == strings.Contains(wp, "ssl http2") {
			t.Errorf("h2=%v: HTTP/2 set the wrong way:\n%s", h2, wp)
		}
		has(t, "the static site", string(f["/etc/nginx/own/bbbbbbbbbbbb.conf"]), "root /srv/own/sites/static.example.com/public;", "try_files $uri $uri/ =404;")
		if strings.Contains(string(f["/etc/nginx/own/bbbbbbbbbbbb.conf"]), "fastcgi") {
			t.Error("a static site runs PHP")
		}
		has(t, "the app", string(f["/etc/nginx/own/cccccccccccc.conf"]), "proxy_pass http://127.0.0.1:30001;", "proxy_set_header Connection $connection_upgrade;")
		if _, ok := f["/etc/nginx/own/dddddddddddd.conf"]; ok {
			t.Error("a worker got a website")
		}
		lb := string(f["/etc/nginx/own/eeeeeeeeeeee.conf"])
		has(t, "the load balancer", lb, "least_conn;", "server 10.0.0.1:8080 max_fails=1 fail_timeout=10s;", "server 10.0.0.3:8080", "proxy_pass http://own_eeeeeeeeeeee_lb;")
		if strings.Contains(lb, "10.0.0.2") {
			t.Error("the drained backend is still in")
		}
		pool := string(f["/etc/php/8.4/fpm/pool.d/own-aaaaaaaaaaaa.conf"])
		has(t, "the pool", pool, "[own_aaaaaaaaaaaa]", "user = own_aaaaaaaaaaaa", "listen.owner = nobody", "pm = ondemand", "pm.max_children = 10",
			"pm.process_idle_timeout = 600s", "php_admin_value[open_basedir] = /srv/own/sites/wp.example.com/:/usr/share/php/", "php_admin_value[error_log] = syslog",
			"php_value[memory_limit] = 512M")
		if len(RenderFPMPools(webConfig())) != 1 {
			t.Error("pools for sites that aren't PHP")
		}
	}
	mixed := webConfig()
	mixed.Sites[4].Backends[1].Address = "https://10.0.0.2:8443"
	if _, err := RenderNginx(mixed, true); err == nil {
		t.Error("Nginx took a load balancer with http and https backends")
	}
	bad := webConfig()
	bad.Sites[0].Domain = "wp.example.com; evil"
	if _, err := RenderNginx(bad, true); err == nil {
		t.Error("a bad domain got through")
	}
}

func TestRenderApache(t *testing.T) {
	c := webConfig()
	c.Sites[4].Backends[2].Address = "https://10.0.0.3:8443"
	f, err := RenderApache(c)
	if err != nil {
		t.Fatal(err)
	}
	has(t, "own.conf", string(f[ApacheConf]), "ServerTokens Prod", "Protocols h2 http/1.1", "ExpiresActive On")
	has(t, "the default site", string(f[ApacheSites+"/000-own-default.conf"]), "<VirtualHost *:80>", "SSLCertificateFile /etc/own/ssl/default/fullchain.pem")
	wp := string(f[ApacheSiteFile("aaaaaaaaaaaa")])
	has(t, "the PHP site", wp, "ServerName wp.example.com", "ServerAlias www.wp.example.com", `SetHandler "proxy:unix:/run/php/own-aaaaaaaaaaaa.sock|fcgi://own-aaaaaaaaaaaa"`,
		"AllowOverride All", `<Files "xmlrpc.php">`, "Alias /.well-known/acme-challenge/ /srv/own/acme/wp.example.com/", "SSLCertificateKeyFile /etc/own/ssl/wp.example.com/key.pem")
	if strings.Count(wp, "<VirtualHost") != 2 {
		t.Error("the PHP site isn't on both 80 and 443")
	}
	has(t, "the app", string(f[ApacheSiteFile("cccccccccccc")]), "ProxyPass / http://127.0.0.1:30001/ upgrade=websocket", "ProxyPass /.well-known/acme-challenge/ !")
	lb := string(f[ApacheSiteFile("eeeeeeeeeeee")])
	has(t, "the load balancer", lb, "BalancerMember http://10.0.0.1:8080 retry=10", "BalancerMember https://10.0.0.3:8443 retry=10", "lbmethod=bybusyness", "SSLProxyEngine on")
	if strings.Contains(lb, "10.0.0.2") {
		t.Error("the drained backend is still in")
	}
	if _, ok := f[ApacheSiteFile("dddddddddddd")]; ok {
		t.Error("a worker got a website")
	}
	if _, ok := f["/etc/php/8.4/fpm/pool.d/own-aaaaaaaaaaaa.conf"]; !ok {
		t.Error("no PHP-FPM pool")
	}
}
