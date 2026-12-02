package ols

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/projectownhq/own/internal/balancer"
)

func site(id, domain string) Site {
	return Site{ID: id, Domain: domain, Kind: "php", PHPVersion: "8.4", SysUser: SysUser(id)}
}

func TestRender(t *testing.T) {
	a := site("aaaaaa1", "shop.example.com")
	a.Aliases = []string{"www.shop.example.com"}
	b := Site{ID: "bbbbbb2", Domain: "static.example.com", Kind: "static", SysUser: SysUser("bbbbbb2")}
	files, err := Render(Config{ServerName: "box1", Sites: []Site{a, b}})
	if err != nil {
		t.Fatal(err)
	}
	server := string(files["/usr/local/lsws/conf/httpd_config.conf"])
	for _, want := range []string{
		"disableWebAdmin           1",
		"virtualHost aaaaaa1 {",
		"map                     aaaaaa1 shop.example.com, www.shop.example.com",
		"map                     bbbbbb2 static.example.com",
		"map                     _default *",
		"setUIDMode              2",
	} {
		if !strings.Contains(server, want) {
			t.Errorf("server config lacks %q", want)
		}
	}
	vh := string(files["/usr/local/lsws/conf/vhosts/aaaaaa1/vhconf.conf"])
	for _, want := range []string{"extUser                 own_aaaaaa1", "path                    /usr/local/lsws/lsphp84/bin/lsphp",
		"add                     lsapi:own_aaaaaa1 php", "address                 uds://tmp/lshttpd/own_aaaaaa1_php84.sock", "keyFile                 /etc/own/ssl/shop.example.com/key.pem", "open_basedir",
		"php_admin_value error_log syslog"} {
		if !strings.Contains(vh, want) {
			t.Errorf("vhost config lacks %q", want)
		}
	}
	st := string(files["/usr/local/lsws/conf/vhosts/bbbbbb2/vhconf.conf"])
	if strings.Contains(st, "extprocessor") || strings.Contains(st, "index.php") {
		t.Error("static site got PHP settings")
	}
	// hidden files (.env, .git) are refused on sites that serve their own files
	hidden := "context exp:/\\.(?!well-known/) {\n  allowBrowse             0\n}"
	if !strings.Contains(vh, hidden) || !strings.Contains(st, hidden) {
		t.Errorf("hidden files are served:\n%s", vh)
	}
}

func TestRenderRefusesBadInput(t *testing.T) {
	bad := []Site{
		{ID: "aaaaaa1", Domain: "x.com\nmap evil *", Kind: "static", SysUser: SysUser("aaaaaa1")},
		{ID: "aaaaaa1", Domain: "x.com", Kind: "php", PHPVersion: "8.4\nextUser root", SysUser: SysUser("aaaaaa1")},
		{ID: "aaaaaa1", Domain: "x.com", Kind: "static", SysUser: "root"},
		{ID: "../etc", Domain: "x.com", Kind: "static", SysUser: SysUser("../etc")},
	}
	for _, s := range bad {
		if _, err := Render(Config{ServerName: "box", Sites: []Site{s}}); err == nil {
			t.Errorf("accepted bad site %+v", s)
		}
	}
	dup := []Site{site("aaaaaa1", "a.example.com"), site("bbbbbb2", "a.example.com")}
	if _, err := Render(Config{ServerName: "box", Sites: dup}); err == nil {
		t.Error("accepted two sites with one domain")
	}
	if _, err := Render(Config{ServerName: "box {", Sites: nil}); err == nil {
		t.Error("accepted bad server name")
	}
}

func TestRenderProxy(t *testing.T) {
	p := Site{ID: "cccccc3", Domain: "photos.example.com", Kind: "proxy", ProxyPort: 2283, SysUser: SysUser("cccccc3")}
	files, err := Render(Config{ServerName: "box1", Sites: []Site{p}})
	if err != nil {
		t.Fatal(err)
	}
	vh := string(files["/usr/local/lsws/conf/vhosts/cccccc3/vhconf.conf"])
	for _, want := range []string{"type                    proxy", "address                 127.0.0.1:2283",
		"handler                 own_cccccc3_app", "websocket / {", "context /.well-known/acme-challenge/"} {
		if !strings.Contains(vh, want) {
			t.Errorf("proxy vhost lacks %q:\n%s", want, vh)
		}
	}
	if strings.Contains(vh, "lsapi") || strings.Contains(vh, "indexFiles") {
		t.Error("proxy vhost has PHP or index settings")
	}
	if strings.Contains(vh, "well-known/)") {
		t.Error("the app's own files are its business: no hidden-file rule in front of it")
	}
	for _, port := range []int{0, 80, 1023, 70000} {
		bad := p
		bad.ProxyPort = port
		if _, err := Render(Config{ServerName: "box1", Sites: []Site{bad}}); err == nil {
			t.Errorf("port %d accepted", port)
		}
	}
}

func TestWorkersAndRuntimes(t *testing.T) {
	bot := Site{ID: "abcdef123456", Domain: "mybot.worker", Kind: "bun", Runtime: "bun@1", ProxyPort: 30001, SysUser: "own_abcdef123456", Worker: true}
	web := Site{ID: "bcdefa123456", Domain: "api.example.com", Kind: "node", Runtime: "node@22", ProxyPort: 30002, SysUser: "own_bcdefa123456"}
	for _, s := range []Site{bot, web} {
		if err := s.Validate(); err != nil {
			t.Fatalf("%s: %v", s.Domain, err)
		}
	}
	files, err := Render(Config{ServerName: "test", Sites: []Site{bot, web}})
	if err != nil {
		t.Fatal(err)
	}
	all := ""
	for _, b := range files {
		all += string(b)
	}
	if strings.Contains(all, "mybot") || !strings.Contains(all, "api.example.com") {
		t.Error("a worker must have no website, and an app site must")
	}
	if bot.Forwards() || !web.Forwards() {
		t.Error("Forwards")
	}
	for _, bad := range []Site{
		{ID: "abcdef123456", Domain: "x.example.com", Kind: "php", PHPVersion: "8.4", SysUser: "own_abcdef123456", Worker: true},
		{ID: "abcdef123456", Domain: "x.example.com", Kind: "php", PHPVersion: "8.4", SysUser: "own_abcdef123456", Runtime: "node@22"},
		{ID: "abcdef123456", Domain: "x.example.com", Kind: "node", Runtime: "node@1", ProxyPort: 30001, SysUser: "own_abcdef123456"},
	} {
		if bad.Validate() == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

func TestTune(t *testing.T) {
	plain := Site{ID: "abcdef123456", Domain: "plain.example.com", Kind: "php", PHPVersion: "8.4", SysUser: "own_abcdef123456"}
	tuned := Site{ID: "bcdefa123456", Domain: "blog.example.com", Kind: "php", PHPVersion: "8.4", SysUser: "own_bcdefa123456",
		Tune: Tune{BlockXMLRPC: true, KeepWarm: true, PHPMemoryMB: 512, Cron: "wordpress"}}
	files, err := Render(Config{ServerName: "test", Sites: []Site{plain, tuned}})
	if err != nil {
		t.Fatal(err)
	}
	vh := func(s Site) string {
		return string(files[filepath.Join(ServerRoot, "conf", "vhosts", s.ID, "vhconf.conf")])
	}
	server := string(files[filepath.Join(ServerRoot, "conf", "httpd_config.conf")])
	// every site: browsers keep scripts and fonts (OLS calls JavaScript
	// text/javascript), old sessions are cleaned up, phone photos upload,
	// and PHP's idle setting is one PHP reads
	for _, want := range []string{"text/javascript=A604800", "application/font-woff=A604800", "application/x-font-ttf=A604800"} {
		if !strings.Contains(server, want) {
			t.Errorf("server config lacks %s", want)
		}
	}
	for _, s := range []Site{plain, tuned} {
		for _, want := range []string{"session.gc_probability 1", "php_value upload_max_filesize 64M", "env                     LSAPI_MAX_IDLE=60"} {
			if !strings.Contains(vh(s), want) {
				t.Errorf("%s lacks %q", s.Domain, want)
			}
		}
		if strings.Contains(vh(s), "PHP_LSAPI_MAX_IDLE") {
			t.Errorf("%s still sets PHP_LSAPI_MAX_IDLE, which PHP doesn't read", s.Domain)
		}
	}
	if p := vh(plain); strings.Contains(p, "xmlrpc") || !strings.Contains(p, "extMaxIdleTime          60\n") || strings.Contains(p, "memory_limit") {
		t.Errorf("an untuned site got tuning:\n%s", p)
	}
	p := vh(tuned)
	for _, want := range []string{`context exp:^/xmlrpc\.php {` + "\n  allowBrowse             0", "extMaxIdleTime          600\n", "php_value memory_limit 512M"} {
		if !strings.Contains(p, want) {
			t.Errorf("the tuned site lacks %q", want)
		}
	}
	for _, bad := range []Site{
		{ID: "abcdef123456", Domain: "x.example.com", Kind: "php", PHPVersion: "8.4", SysUser: "own_abcdef123456", Tune: Tune{PHPMemoryMB: 300}},
		{ID: "abcdef123456", Domain: "x.example.com", Kind: "php", PHPVersion: "8.4", SysUser: "own_abcdef123456", Tune: Tune{Cron: "joomla"}},
		{ID: "abcdef123456", Domain: "x.example.com", Kind: "static", SysUser: "own_abcdef123456", Tune: Tune{KeepWarm: true}},
	} {
		if bad.Validate() == nil {
			t.Errorf("%+v was accepted", bad.Tune)
		}
	}
}

func TestBalancer(t *testing.T) {
	lb := Site{ID: "abcdef123456", Domain: "www.example.com", Kind: "balancer", SysUser: "own_abcdef123456",
		Backends: []balancer.Backend{{Address: "10.0.0.5:80"}, {Address: "https://10.0.0.6:443"}}}
	if err := lb.Validate(); err != nil {
		t.Fatal(err)
	}
	render := func(s Site) string {
		files, err := Render(Config{ServerName: "test", Sites: []Site{s}})
		if err != nil {
			t.Fatal(err)
		}
		return string(files[filepath.Join(ServerRoot, "conf", "vhosts", s.ID, "vhconf.conf")])
	}
	v := render(lb)
	for _, want := range []string{
		"extprocessor own_abcdef123456_b0 {\n  type                    proxy\n  address                 10.0.0.5:80",
		"address                 https://10.0.0.6:443",
		"type                    loadbalancer\n  workers                 proxy::own_abcdef123456_b0, proxy::own_abcdef123456_b1",
		"context / {\n  type                    loadbalancer\n  handler                 own_abcdef123456_lb",
		"context /.well-known/acme-challenge/",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("balancer lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "indexFiles") || strings.Contains(v, "lsapi") {
		t.Error("a balancer serves no files of its own")
	}
	// a drill takes one backend out of the workers, and only one
	lb.Drain = 1
	if v := render(lb); !strings.Contains(v, "workers                 proxy::own_abcdef123456_b1\n") {
		t.Errorf("drain:\n%s", v)
	}
	for _, bad := range []Site{
		{ID: "abcdef123456", Domain: "x.example.com", Kind: "balancer", SysUser: "own_abcdef123456"},
		{ID: "abcdef123456", Domain: "x.example.com", Kind: "balancer", SysUser: "own_abcdef123456", Backends: []balancer.Backend{{Address: "10.0.0.5:80"}}, Drain: 1},
		{ID: "abcdef123456", Domain: "x.example.com", Kind: "php", PHPVersion: "8.4", SysUser: "own_abcdef123456", Backends: []balancer.Backend{{Address: "10.0.0.5:80"}}},
	} {
		if bad.Validate() == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

func TestLimitsRender(t *testing.T) {
	a := site("aaaaaa1", "shop.example.com")
	a.Limits = Limits{CPU: 50, MemoryMB: 512, Processes: 128, PHPWorkers: 4}
	b := Site{ID: "bbbbbb2", Domain: "static.example.com", Kind: "static", SysUser: SysUser("bbbbbb2")}
	files, err := Render(Config{ServerName: "box1", Sites: []Site{a, b}, CGroups: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(files["/usr/local/lsws/conf/httpd_config.conf"]), "CGIRLimit {\n  cgroups                 1\n") {
		t.Error("the server doesn't allow cgroups")
	}
	vh := string(files["/usr/local/lsws/conf/vhosts/aaaaaa1/vhconf.conf"])
	for _, want := range []string{"cgroups                   2", "maxConns                4", "PHP_LSAPI_CHILDREN=4"} {
		if !strings.Contains(vh, want) {
			t.Errorf("vhost config lacks %q", want)
		}
	}
	if st := string(files["/usr/local/lsws/conf/vhosts/bbbbbb2/vhconf.conf"]); strings.Contains(st, "cgroups") {
		t.Error("a static site got PHP's cgroups setting")
	}
	// a server that can't: PHP stays where OpenLiteSpeed starts it, 10 requests at once by default
	files, _ = Render(Config{ServerName: "box1", Sites: []Site{site("aaaaaa1", "shop.example.com")}})
	if vh := string(files["/usr/local/lsws/conf/vhosts/aaaaaa1/vhconf.conf"]); strings.Contains(vh, "cgroups") || !strings.Contains(vh, "PHP_LSAPI_CHILDREN=10") {
		t.Errorf("without cgroups:\n%s", vh)
	}
	drop := a.Limits.SliceDropIn(a.Domain)
	for _, want := range []string{"[Slice]\n", "CPUQuota=50%\n", "MemoryHigh=460M\n", "MemoryMax=512M\n", "MemorySwapMax=0\n", "TasksMax=128\n"} {
		if !strings.Contains(drop, want) {
			t.Errorf("drop-in lacks %q:\n%s", want, drop)
		}
	}
	if d := (Limits{CPU: 200}).SliceDropIn("x"); strings.Contains(d, "Memory") || strings.Contains(d, "Tasks") {
		t.Errorf("unset limits written:\n%s", d)
	}
	for _, bad := range []Limits{{CPU: 5}, {MemoryMB: 32}, {Processes: 2}, {PHPWorkers: 300}, {CPU: -1}} {
		if bad.Validate() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
	nf, err := RenderNginx(Config{ServerName: "box1", Sites: []Site{a}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if pool := string(nf["/etc/php/8.4/fpm/pool.d/own-aaaaaa1.conf"]); !strings.Contains(pool, "pm.max_children = 4\n") {
		t.Errorf("pool:\n%s", pool)
	}
	b.Limits = Limits{PHPWorkers: 3}
	if b.Validate() == nil {
		t.Error("a static site took PHP requests at once")
	}
}

func TestPreview(t *testing.T) {
	if h := PreviewHost("aaaaaa1", "", "203.0.113.9"); h != "aaaaaa1.203-0-113-9.sslip.io" {
		t.Errorf("sslip: %s", h)
	}
	if h := PreviewHost("aaaaaa1", "preview.example.com", ""); h != "aaaaaa1.preview.example.com" {
		t.Errorf("own domain: %s", h)
	}
	if h := PreviewHost("aaaaaa1", "", "2001:db8::1"); h != "" {
		t.Errorf("IPv6: %s", h)
	}
	for host, ok := range map[string]bool{
		"aaaaaa1.203-0-113-9.sslip.io": true, "aaaaaa1.preview.example.com": true,
		"bbbbbb2.203-0-113-9.sslip.io": false, "aaaaaa1.999-0-113-9.sslip.io": false, "aaaaaa1.sslip.io": false,
		"aaaaaa1.com": false, "aaaaaa1.x y.com": false, "aaaaaa1.example.com\nmap x": false,
	} {
		if PreviewOK("aaaaaa1", host) != ok {
			t.Errorf("PreviewOK(%q) = %v", host, !ok)
		}
	}
	a := site("aaaaaa1", "shop.example.com")
	a.Preview = "aaaaaa1.203-0-113-9.sslip.io"
	files, err := Render(Config{ServerName: "box1", Sites: []Site{a}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(files["/usr/local/lsws/conf/httpd_config.conf"]), "map                     aaaaaa1 shop.example.com, aaaaaa1.203-0-113-9.sslip.io") {
		t.Error("OpenLiteSpeed doesn't answer the preview address")
	}
	nf, _ := RenderNginx(Config{ServerName: "box1", Sites: []Site{a}}, true)
	ap, _ := RenderApache(Config{ServerName: "box1", Sites: []Site{a}})
	var n, ap2 string
	for _, b := range nf {
		n += string(b)
	}
	for _, b := range ap {
		ap2 += string(b)
	}
	if !strings.Contains(n, "server_name shop.example.com aaaaaa1.203-0-113-9.sslip.io;") || !strings.Contains(ap2, "ServerAlias aaaaaa1.203-0-113-9.sslip.io") {
		t.Errorf("Nginx or Apache doesn't answer it")
	}
	a.Preview = "bbbbbb2.203-0-113-9.sslip.io"
	if a.Validate() == nil {
		t.Error("another site's preview address was taken")
	}
}
