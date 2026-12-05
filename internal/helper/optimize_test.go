package helper

import (
	"strings"
	"testing"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/optimize"
)

func TestScanDir(t *testing.T) {
	out := `Configuration File (php.ini) Path: /usr/local/lsws/lsphp84/etc/php/8.4/litespeed/
Loaded Configuration File:         /usr/local/lsws/lsphp84/etc/php/8.4/litespeed/php.ini
Scan for additional .ini files in: /usr/local/lsws/lsphp84/etc/php/8.4/mods-available/
Additional .ini files parsed:      /usr/local/lsws/lsphp84/etc/php/8.4/mods-available/10-opcache.ini`
	if got := scanDir(out); got != "/usr/local/lsws/lsphp84/etc/php/8.4/mods-available/" {
		t.Errorf("scanDir = %q", got)
	}
	// only PHP's own folders, never somewhere else
	for _, bad := range []string{"Scan for additional .ini files in: (none)", "Scan for additional .ini files in: /etc/php/8.4/conf.d", "Scan for additional .ini files in: /usr/local/lsws/../../etc"} {
		if got := scanDir(bad); got != "" {
			t.Errorf("scanDir(%q) = %q", bad, got)
		}
	}
	if !strings.Contains(opcacheSettings, "opcache.validate_timestamps=1") || !strings.Contains(opcacheSettings, "opcache.save_comments=1") || !strings.Contains(opcacheSettings, "opcache.jit=disable") {
		t.Error("OPcache must notice changed files, keep comments and leave JIT off")
	}
}

func TestCronUnits(t *testing.T) {
	s := ols.Site{ID: "abcdef123456", Domain: "blog.example.com", Kind: "php", PHPVersion: "8.4", SysUser: "own_abcdef123456", Tune: ols.Tune{Cron: "wordpress"}}
	if _, _, err := cronJob(s, ""); err == nil {
		t.Error("WordPress's jobs need wp-cli")
	}
	args, every, err := cronJob(s, "/opt/own/tools/wp-cli-2.12.0.phar")
	if err != nil || every != "*:0/5" || !strings.Contains(strings.Join(args, " "), "cron event run --due-now --quiet --path=/srv/own/sites/blog.example.com/public") {
		t.Fatalf("cronJob = %v %q %v", args, every, err)
	}
	service, timer := cronUnits(s, args, every)
	for _, want := range []string{"User=own_abcdef123456", "ReadWritePaths=/srv/own/sites/blog.example.com", "ProtectSystem=strict", "NoNewPrivileges=yes", "Type=oneshot", "ExecStart=/usr/local/lsws/lsphp84/bin/php /opt/own/tools/wp-cli"} {
		if !strings.Contains(service, want) {
			t.Errorf("service lacks %q", want)
		}
	}
	if !strings.Contains(timer, "OnCalendar=*:0/5") || !strings.Contains(timer, "WantedBy=timers.target") {
		t.Errorf("timer:\n%s", timer)
	}
	s.Cron = "matomo"
	args, every, _ = cronJob(s, "")
	if every != "hourly" || !strings.Contains(strings.Join(args, " "), "core:archive --url=https://blog.example.com/") {
		t.Errorf("matomo: %v %q", args, every)
	}
	// Venturi's worker, beside the public folder, every minute
	s.Cron = "venturi"
	args, every, _ = cronJob(s, "")
	if every != "*:*" || strings.Join(args, " ") != "/usr/local/lsws/lsphp84/bin/php /srv/own/sites/blog.example.com/venturi worker" {
		t.Errorf("venturi: %v %q", args, every)
	}
	if _, timer = cronUnits(s, args, every); !strings.Contains(timer, "OnCalendar=*:*\n") || !strings.Contains(timer, "RandomizedDelaySec=5\n") {
		t.Errorf("venturi's timer:\n%s", timer)
	}
	if cronDelay("hourly") != 300 || cronDelay("*:0/5") != 30 {
		t.Error("cronDelay")
	}
	if optimize.CronOf("vt-cron") != "venturi" || len(optimize.For("venturi")) != 2 {
		t.Error("Venturi's Optimize items: background jobs and keeping PHP ready")
	}
	for _, app := range ols.CronApps {
		s.Cron = app
		if _, _, err := cronJob(s, "/x.phar"); err != nil {
			t.Errorf("%s: %v", app, err)
		}
	}
}

func TestMariaDBConf(t *testing.T) {
	small, big := mariadbConfText(1000), mariadbConfText(8000)
	if !strings.Contains(small, "innodb_buffer_pool_size = 125M") || !strings.Contains(small, "key_buffer_size         = 16M") {
		t.Errorf("1 GB:\n%s", small)
	}
	if !strings.Contains(big, "innodb_buffer_pool_size = 1000M") || strings.Contains(big, "key_buffer_size") {
		t.Errorf("8 GB:\n%s", big)
	}
	for _, c := range []string{small, big} {
		if !strings.Contains(c, "slow_query_log          = 1") || !strings.Contains(c, "bind-address            = 127.0.0.1") {
			t.Error("slow-query log and loopback only")
		}
	}
}

func TestOptimizeItems(t *testing.T) {
	seen := map[string]bool{}
	for _, it := range optimize.Items {
		if seen[it.ID] || it.Title == "" || it.Why == "" || len(it.Apps) == 0 {
			t.Errorf("item %+v", it)
		}
		seen[it.ID] = true
		if it.Kind != "switch" && it.Kind != "action" && it.Kind != "info" {
			t.Errorf("%s: kind %q", it.ID, it.Kind)
		}
		if app := optimize.CronOf(it.ID); app != "" && !strings.Contains(strings.Join(ols.CronApps, " "), app) {
			t.Errorf("%s runs jobs for %s, which has no timer", it.ID, app)
		}
	}
	if len(optimize.For("wordpress")) < 8 || len(optimize.For("php")) != 1 {
		t.Error("For")
	}
	// the switches that would surprise someone stay off unless asked for
	for _, id := range []string{"wp-xmlrpc", "wp-cleanup", "php-warm"} {
		if it, _ := optimize.Get(id); it.Recommended {
			t.Errorf("%s mustn't be turned on by Apply recommended", id)
		}
	}
}
