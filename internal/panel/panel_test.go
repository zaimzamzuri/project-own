package panel

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/projectownhq/own/internal/apps"
	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/balancer"
	"github.com/projectownhq/own/internal/cpanel"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/mail"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/store"
)

// fakeHelper stands in for the privileged helper and records every call.
type fakeHelper struct {
	mu     sync.Mutex
	calls  []string
	shares []helper.Share
	sftpOn bool
	keys   map[string]string // backup keys, by site ID

	mailCfg  mail.Config // the last email settings applied
	mailFail bool        // the mail servers refuse the next settings

	optimized []string // optimize.apply calls, as item:on

	args map[string]json.RawMessage // the last arguments of each action

	tweak     func(*helper.SystemInfo) // changes what system.info says
	useCalls  int                      // limits.usage calls: each adds 30 s of CPU and a stopped process
	local     []string                 // backup stores on the server (backup.local)
	published []helper.Published       // ports Docker publishes (docker.published)
	langs     []helper.RuntimeHere     // language versions on the server (runtimes.list)
	fail      map[string]error         // actions that go wrong

	appHas  string                          // the version app.status finds in an app's compose file
	phpHere map[string]helper.PHPAppVersion // phpapp.versions, by site ID
}

func (f *fakeHelper) Call(ctx context.Context, action string, args any) (helper.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, action)
	if f.args == nil {
		f.args = map[string]json.RawMessage{}
	}
	f.args[action], _ = json.Marshal(args)
	bad := f.fail[action]
	f.mu.Unlock()
	if bad != nil {
		return helper.Response{}, bad
	}
	var res any
	switch action {
	case "system.info":
		res = helper.SystemInfo{Hostname: "test", OS: "Debian GNU/Linux 13", Supported: true, MemTotalMB: 1024, MemAvailMB: 600,
			DiskTotalMB: 20000, DiskFreeMB: 15000, Packages: map[string]bool{"openlitespeed": true, "php8.4": true, "mail": true}, Services: map[string]string{"lsws": "active"}}
		f.mu.Lock()
		tw := f.tweak
		f.mu.Unlock()
		if tw != nil {
			si := res.(helper.SystemInfo)
			tw(&si)
			res = si
		}
	case "mail.apply":
		var c mail.Config
		b, _ := json.Marshal(args)
		json.Unmarshal(b, &c)
		if err := c.Validate(); err != nil {
			return helper.Response{}, err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.mailFail {
			f.mailFail = false
			return helper.Response{}, fmt.Errorf("postfix refused the settings")
		}
		f.mailCfg = c
	case "docker.published":
		f.mu.Lock()
		res = f.published
		f.mu.Unlock()
	case "mail.dkim":
		res = map[string]string{"key": "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA"}
	case "mail.usage":
		res = map[string]helper.MailboxUsage{"alice@shop.example.com": {UsedMB: 12, LimitMB: 1024}}
	case "limits.usage":
		var a struct {
			Sites []struct {
				ID string `json:"id"`
			} `json:"sites"`
		}
		f.mu.Lock()
		json.Unmarshal(f.args[action], &a)
		f.useCalls++
		n := uint64(f.useCalls)
		f.mu.Unlock()
		var list []helper.SiteUse
		for _, x := range a.Sites {
			list = append(list, helper.SiteUse{ID: x.ID, Counted: true, CPUUsec: n * 30e6, MemoryBytes: 200 << 20, Processes: 4, OOMKills: int(n)})
		}
		res = map[string]any{"ready": true, "phpCounted": true, "sites": list}
	case "backup.list":
		res = []helper.Snapshot{}
	case "site.trash":
		res = map[string]string{"trash": "/srv/own/trash/x"}
	case "net.publicip":
		res = "203.0.113.9"
	case "firewall.status":
		res = map[string]any{"active": true, "sshPorts": []int{22}}
	case "tailscale.status", "tailscale.up":
		res = helper.TailscaleStatus{Installed: true, State: "Running", IPs: []string{"100.101.102.103", "fd7a:115c:a1e0::1"}, Name: "own.tail1234.ts.net"}
	case "tunnel.status":
		f.mu.Lock()
		shares := append([]helper.Share{}, f.shares...)
		f.mu.Unlock()
		res = helper.TunnelStatus{Installed: true, Shares: shares}
	case "tunnel.set":
		res = helper.TunnelStatus{Installed: true, Configured: true, TunnelID: "6ff42ae2-765d-4adf-8112-31c55c1551ef"}
	case "share.start":
		var a struct{ Site string }
		b, _ := json.Marshal(args)
		json.Unmarshal(b, &a)
		sh := helper.Share{Site: a.Site, URL: "https://quick-test-link.trycloudflare.com"}
		f.mu.Lock()
		f.shares = append(f.shares, sh)
		f.mu.Unlock()
		res = sh
	case "balancer.probe":
		var a struct{ Backends []balancer.Backend }
		b, _ := json.Marshal(args)
		json.Unmarshal(b, &a)
		var probes []balancer.Probe
		for _, x := range a.Backends {
			p := balancer.Probe{Address: x.Address, OK: true, Status: 200, Millis: 12, Hash: "aaaa"}
			if strings.Contains(x.Address, "10.0.0.9") { // a backend that is down
				p = balancer.Probe{Address: x.Address, Problem: "Nothing is listening on port 80 at 10.0.0.9", Advice: "Make sure the app is running"}
			}
			if strings.Contains(x.Address, "10.0.0.7") { // another app, with sessions
				p.Hash, p.Sessions = "bbbb", []string{"PHPSESSID"}
			}
			probes = append(probes, p)
		}
		res = probes
	case "optimize.status":
		var a struct{ Site ols.Site }
		b, _ := json.Marshal(args)
		json.Unmarshal(b, &a)
		f.mu.Lock()
		on := map[string]bool{}
		for _, o := range f.optimized {
			item, v, _ := strings.Cut(o, ":")
			on[item] = v == "true"
		}
		f.mu.Unlock()
		res = map[string]any{"app": "wordpress", "states": map[string]helper.ItemState{
			"wp-cache": {On: on["wp-cache"]}, "wp-cron": {On: on["wp-cron"] && a.Site.Cron == "wordpress"}, "wp-file-edit": {On: true},
			"wp-revisions": {On: on["wp-revisions"]}, "wp-pingbacks": {On: on["wp-pingbacks"]}, "wp-xmlrpc": {On: a.Site.BlockXMLRPC},
			"wp-autoload": {Value: "900 KB", Warn: true}, "php-warm": {On: a.Site.KeepWarm}}}
	case "optimize.apply":
		var a struct {
			Item string
			On   bool
		}
		b, _ := json.Marshal(args)
		json.Unmarshal(b, &a)
		f.mu.Lock()
		f.optimized = append(f.optimized, fmt.Sprintf("%s:%v", a.Item, a.On))
		f.mu.Unlock()
	case "app.status":
		f.mu.Lock()
		res = helper.AppStatus{Running: true, Services: []string{"web: running"}, Version: f.appHas}
		f.mu.Unlock()
	case "app.install", "app.update", "appbackup.recover":
		var a struct{ Name string }
		b, _ := json.Marshal(args)
		json.Unmarshal(b, &a)
		out := helper.AppUpdated{Version: "custom"}
		if app, err := apps.Get(a.Name); err == nil {
			out.Version = app.Version
		}
		f.mu.Lock()
		if action == "app.update" {
			out.From, out.Safety, f.appHas = f.appHas, "0123456789abcdef", ""
		}
		f.mu.Unlock()
		res = out
	case "phpapp.versions":
		var a struct{ Sites []struct{ ID string } }
		b, _ := json.Marshal(args)
		json.Unmarshal(b, &a)
		out := map[string]helper.PHPAppVersion{}
		f.mu.Lock()
		for _, x := range a.Sites {
			if v, ok := f.phpHere[x.ID]; ok {
				out[x.ID] = v
			}
		}
		f.mu.Unlock()
		res = out
	case "phpapp.update":
		res = helper.PHPAppUpdated{App: "Venturi", From: "0.11.2", Version: "0.12.0", Safety: "0123456789abcdef"}
	case "app.logs":
		res = map[string]string{"logs": "started"}
	case "phpapp.install":
		res = map[string]string{"url": "https://blog.example.com/", "admin": "https://blog.example.com/wp-admin/", "user": "admin", "version": "7.1.2"}
	case "app.ports":
		res = map[string][]string{"ports": {"2456/udp", "2457/udp", "bad"}}
	case "app.secret":
		res = map[string]string{"value": "Relay_key_0123456789abcd"}
	case "deploy.key":
		res = map[string]string{"publicKey": "ssh-ed25519 AAAAtest project-own deploy"}
	case "deploy.run":
		res = helper.DeployResult{Release: "20261129-120000", Commit: "abc123", Message: "first", Author: "me"}
	case "deploy.releases":
		res = helper.Releases{Current: "20261129-120000", List: []string{"20261129-120000"}}
	case "sftp.status":
		f.mu.Lock()
		on := f.sftpOn
		f.mu.Unlock()
		res = helper.SFTPStatus{Enabled: on, User: "own_x", Port: 22, Keys: []string{}}
	case "sftp.enable":
		f.mu.Lock()
		f.sftpOn = true
		f.mu.Unlock()
	case "sftp.disable":
		f.mu.Lock()
		f.sftpOn = false
		f.mu.Unlock()
	case "runtime.status":
		res = helper.AppState{Installed: true, State: "failed", Restarts: 5}
	case "runtimes.list":
		f.mu.Lock()
		res = append([]helper.RuntimeHere{}, f.langs...)
		f.mu.Unlock()
	case "runtimes.update":
		res = map[string]string{"version": "22.99.0"}
	case "runtime.env.get":
		res = map[string]string{"API_KEY": "secret-value-1"}
	case "appbackup.run":
		res = map[string]string{"snapshot": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	case "appbackup.list":
		res = []helper.Snapshot{}
	case "appbackup.restore":
		res = map[string]string{"safetySnapshot": "fedcba9876543210"}
	case "cpanel.inspect":
		res = helper.Inspection{DBSites: map[string]string{"acme_wp": "acme.example.com"}, Account: &cpanel.Account{User: "acme", MainDomain: "acme.example.com", Mailboxes: 2,
			Domains: []cpanel.Domain{{Name: "acme.example.com", Aliases: []string{"www.acme.example.com"}, DocRoot: "public_html", Kind: "main", PHPVersion: "8.1"},
				{Name: "old.example.com", DocRoot: "old", Kind: "addon", PHPVersion: "5.6"}},
			Databases: []string{"acme_wp", "acme_shop"},
			DBUsers:   []cpanel.DBUser{{Name: "acme_wp", Databases: []string{"acme_wp"}}, {Name: "acme_shop", Databases: []string{"acme_shop"}, NeedsPass: true}},
			MailAccounts: []cpanel.MailAccount{{Address: "info@acme.example.com", QuotaMB: 250}, {Address: "old@acme.example.com", NeedsPass: true},
				{Address: "x@old.example.com"}},
			Forwards: []cpanel.Forward{{Address: "sales@acme.example.com", To: []string{"info@acme.example.com"}}}}}
	case "cpanel.mailhashes":
		res = map[string]string{"info@acme.example.com": "{SHA512-CRYPT}$6$rounds=5000$saltsalt$" + strings.Repeat("a", 86)}
	case "cpanel.db":
		res = []helper.ImportedUser{{Name: "acme_wp"}}
	case "site.logs":
		res = helper.SiteLog{Log: "php", Text: "PHP Fatal error: Uncaught Error: Call to undefined function wp() in /srv/own/sites/a.example.com/public/index.php:3"}
	case "offsite.key":
		res = map[string]string{"publicKey": "ssh-ed25519 AAAAtest project-own backups"}
	case "offsite.list":
		res = []string{"recov123abcd"}
	case "backup.local":
		f.mu.Lock()
		res = append([]string{}, f.local...)
		f.mu.Unlock()
	case "backup.keys":
		f.mu.Lock()
		res = f.keys
		f.mu.Unlock()
	case "backup.recover":
		res = helper.RecoverResult{Snapshot: "0123456789abcdef", Loads: true}
	case "security.audit":
		res = helper.Audit{Score: 70, Warnings: []helper.Finding{}, Suggestions: []helper.Finding{}}
	case "security.scan":
		res = helper.MalwareScan{Files: 10, Found: []helper.MalwareHit{}}
	case "security.status":
		res = helper.SecurityStatus{Fail2ban: true, Running: true, Jails: []helper.Jail{{Name: "sshd", Banned: []string{"203.0.113.9"}, Total: 3}}}
	case "self.check":
		res = helper.Release{Tag: "v9.9.9", URL: "https://example.com/r", Notes: "new things"}
	case "share.stop":
		f.mu.Lock()
		f.shares = nil
		f.mu.Unlock()
	}
	b, _ := json.Marshal(res)
	return helper.Response{OK: true, Result: b, Log: action + " ok\n"}, nil
}

// times is how often an action was asked for.
func (f *fakeHelper) times(action string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == action {
			n++
		}
	}
	return n
}

func (f *fakeHelper) saw(action string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == action {
			return true
		}
	}
	return false
}

type client struct {
	t    *testing.T
	base string
	hc   *http.Client
	csrf string
	auth string // bearer token
}

func newClient(t *testing.T, base string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: base, hc: &http.Client{Jar: jar}}
}

func (c *client) do(method, path string, body any) (int, map[string]any) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.csrf != "" {
		req.Header.Set(csrfHeader, c.csrf)
	}
	if c.auth != "" {
		req.Header.Set("Authorization", "Bearer "+c.auth)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	if len(raw) > 0 && raw[0] == '{' {
		json.Unmarshal(raw, &out)
	} else if len(raw) > 0 && raw[0] == '[' {
		var arr []any
		json.Unmarshal(raw, &arr)
		out["list"] = arr
	}
	return resp.StatusCode, out
}

func (c *client) must(method, path string, body any, want int) map[string]any {
	c.t.Helper()
	code, out := c.do(method, path, body)
	if code != want {
		c.t.Fatalf("%s %s: got %d %v, want %d", method, path, code, out, want)
	}
	return out
}

func waitJob(t *testing.T, c *client, id string) map[string]any {
	t.Helper()
	j := jobEnd(t, c, id)
	if j["status"] != "done" {
		t.Fatalf("job failed: %v", j)
	}
	return j
}

// jobEnd waits for a job to end, well or not.
func jobEnd(t *testing.T, c *client, id string) map[string]any {
	t.Helper()
	for i := 0; i < 200; i++ {
		if j := c.must("GET", "/api/jobs/"+id, nil, 200); j["status"] != "running" {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job didn't finish")
	return nil
}

func setup(t *testing.T) (*Server, *fakeHelper, *httptest.Server, *client) {
	dir := t.TempDir()
	fh := &fakeHelper{}
	s, err := New(Config{DataDir: dir, Listen: ":8443", Helper: fh, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	os.WriteFile(filepath.Join(dir, "setup-token"), []byte("good-token\n"), 0o600)
	owner := newClient(t, ts.URL)
	if out := owner.must("GET", "/api/setup/status", nil, 200); out["hasOwner"] != false {
		t.Fatal("fresh panel claims an owner")
	}
	owner.must("POST", "/api/setup/begin", map[string]string{"token": "bad"}, 403)
	owner.must("POST", "/api/setup/begin", map[string]string{"token": "good-token"}, 200)
	owner.must("POST", "/api/setup/owner", map[string]string{"username": "boss", "password": "short"}, 400)
	out := owner.must("POST", "/api/setup/owner", map[string]string{"username": "Boss", "password": "correct horse battery"}, 200)
	if !strings.HasPrefix(out["qr"].(string), "data:image/png;base64,") {
		t.Fatal("no QR code")
	}
	code, _ := auth.TOTPCode(out["secret"].(string), time.Now())
	owner.must("POST", "/api/setup/totp", map[string]string{"code": "000000"}, 400)
	out = owner.must("POST", "/api/setup/totp", map[string]string{"code": code}, 200)
	owner.csrf = out["csrf"].(string)
	return s, fh, ts, owner
}

func TestSetupAndSecurity(t *testing.T) {
	_, _, ts, owner := setup(t)
	me := owner.must("GET", "/api/me", nil, 200)
	if me["username"] != "boss" || me["role"] != "owner" || me["totpEnabled"] != true {
		t.Fatalf("me = %v", me)
	}
	// setup can't run twice
	again := newClient(t, ts.URL)
	again.must("POST", "/api/setup/begin", map[string]string{"token": "good-token"}, 409)
	// changes need the CSRF header
	csrf := owner.csrf
	owner.csrf = ""
	owner.must("POST", "/api/setup/preset", map[string]string{"preset": "minimal"}, 403)
	owner.csrf = csrf
	owner.must("POST", "/api/setup/preset", map[string]string{"preset": "minimal"}, 200)
	// unauthenticated access is refused
	anon := newClient(t, ts.URL)
	anon.must("GET", "/api/sites", nil, 401)
	// security headers
	resp, _ := http.Get(ts.URL + "/")
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'self'") || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Error("security headers missing")
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "/app.js") {
		t.Error("index page not served")
	}
	// unknown JSON fields are refused
	owner.must("POST", "/api/databases", map[string]any{"name": "x", "evil": true}, 400)
}

func TestSitesPermissionsAndTokens(t *testing.T) {
	s, fh, ts, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "Shop.Example.com", "www": true, "kind": "php", "phpVersion": "8.4", "database": true}, 200)
	j := waitJob(t, owner, out["job"].(string))
	siteID := out["siteId"].(string)
	db := j["result"].(map[string]any)["database"].(map[string]any)
	if !strings.HasPrefix(db["name"].(string), "shop_") || len(db["password"].(string)) < 20 {
		t.Fatalf("database result = %v", db)
	}
	for _, a := range []string{"site.prepare", "ols.apply", "db.create"} {
		if !fh.saw(a) {
			t.Errorf("helper never asked to %s", a)
		}
	}
	owner.must("POST", "/api/sites", map[string]any{"domain": "www.shop.example.com"}, 409)
	owner.must("POST", "/api/sites", map[string]any{"domain": "not a domain"}, 400)
	site := owner.must("GET", "/api/sites/"+siteID, nil, 200)
	if site["domain"] != "shop.example.com" || site["level"] != "manage" {
		t.Fatalf("site = %v", site)
	}

	// a member with view access
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member",
		"sites": map[string]string{siteID: "view"}}, 200)
	mem := newClient(t, ts.URL)
	out = mem.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)
	mem.csrf = out["csrf"].(string)
	list := mem.must("GET", "/api/sites", nil, 200)["list"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["level"] != "view" {
		t.Fatalf("member sees %v", list)
	}
	mem.must("PATCH", "/api/sites/"+siteID, map[string]any{"phpVersion": "8.3"}, 403)
	mem.must("POST", "/api/sites/"+siteID+"/backups", nil, 403)
	mem.must("DELETE", "/api/sites/"+siteID, nil, 403)
	mem.must("GET", "/api/users", nil, 403)
	mem.must("GET", "/api/packages", nil, 403)
	mem.must("POST", "/api/sites", map[string]any{"domain": "x.example.com"}, 403)
	// refused changes are logged, refused reads are not
	denied := map[string]bool{}
	for _, e := range s.audit.Recent(100) {
		if e.Action == "denied" && e.Actor == "viewer" {
			denied[e.Target] = true
		}
	}
	for _, want := range []string{"PATCH /api/sites/" + siteID, "DELETE /api/sites/" + siteID, "POST /api/sites"} {
		if !denied[want] {
			t.Errorf("refused %s wasn't logged (logged: %v)", want, denied)
		}
	}
	if denied["GET /api/users"] {
		t.Error("a refused read was logged")
	}
	// a token can't exceed its owner
	mem.must("POST", "/api/tokens", map[string]any{"name": "too much", "sites": map[string]string{siteID: "manage"}}, 403)
	tok := mem.must("POST", "/api/tokens", map[string]any{"name": "status page", "sites": map[string]string{siteID: "view"}, "expiresDays": 30}, 200)
	bot := newClient(t, ts.URL)
	bot.auth = tok["token"].(string)
	bot.must("GET", "/api/sites/"+siteID, nil, 200)
	bot.must("PATCH", "/api/sites/"+siteID, map[string]any{"phpVersion": "8.3"}, 403)
	bot.auth = tok["token"].(string) + "x"
	bot.must("GET", "/api/sites", nil, 401)

	// an owner token limited to one site at view level can't act as admin
	otok := owner.must("POST", "/api/tokens", map[string]any{"name": "ci", "sites": map[string]string{siteID: "deploy"}}, 200)
	ci := newClient(t, ts.URL)
	ci.auth = otok["token"].(string)
	ci.must("POST", "/api/sites/"+siteID+"/backups", nil, 200)
	ci.must("GET", "/api/users", nil, 403)
	ci.must("DELETE", "/api/sites/"+siteID, nil, 403)

	// bin: delete and restore
	owner.must("DELETE", "/api/sites/"+siteID, nil, 200)
	if l := owner.must("GET", "/api/sites", nil, 200)["list"].([]any); len(l) != 0 {
		t.Fatal("deleted site still listed")
	}
	owner.must("POST", "/api/bin/"+siteID+"/restore", nil, 200)
	owner.must("GET", "/api/sites/"+siteID, nil, 200)

	// audit log recorded the work
	var actions []string
	for _, e := range s.audit.Recent(50) {
		actions = append(actions, e.Action)
	}
	joined := strings.Join(actions, ",")
	for _, a := range []string{"site.create", "user.create", "token.create", "site.delete", "site.restore", "login"} {
		if !strings.Contains(joined, a) {
			t.Errorf("audit log lacks %s (has %s)", a, joined)
		}
	}
}

func TestAdminNeedsTwoFactorAndOwnerSafety(t *testing.T) {
	_, _, ts, owner := setup(t)
	owner.must("POST", "/api/users", map[string]any{"username": "helper", "password": "admin password 123", "role": "admin"}, 200)
	adm := newClient(t, ts.URL)
	out := adm.must("POST", "/api/login", map[string]string{"username": "helper", "password": "admin password 123"}, 200)
	if out["needTotpSetup"] != true {
		t.Fatal("admin without two-factor not asked to set it up")
	}
	adm.csrf = out["csrf"].(string)
	adm.must("GET", "/api/sites", nil, 403)
	tb := adm.must("POST", "/api/me/totp/begin", nil, 200)
	code, _ := auth.TOTPCode(tb["secret"].(string), time.Now())
	adm.must("POST", "/api/me/totp/verify", map[string]string{"code": code}, 200)
	adm.must("GET", "/api/sites", nil, 200)
	// admins can't touch owners
	adm.must("POST", "/api/users", map[string]any{"username": "boss2", "password": "owner password 123", "role": "owner"}, 403)
	users := owner.must("GET", "/api/users", nil, 200)["list"].([]any)
	var ownerID string
	for _, u := range users {
		if m := u.(map[string]any); m["role"] == "owner" {
			ownerID = m["id"].(string)
		}
	}
	adm.must("PATCH", "/api/users/"+ownerID, map[string]any{"disabled": true}, 403)
	// the last owner is protected
	owner.must("PATCH", "/api/users/"+ownerID, map[string]any{"role": "admin"}, 409)
	owner.must("DELETE", "/api/users/"+ownerID, nil, 409)
}

func TestLoginRateLimit(t *testing.T) {
	_, _, ts, _ := setup(t)
	c := newClient(t, ts.URL)
	got429 := false
	for i := 0; i < 8; i++ {
		code, _ := c.do("POST", "/api/login", map[string]string{"username": "boss", "password": fmt.Sprintf("wrong %d", i)})
		if code == 429 {
			got429 = true
			break
		}
		if code != 401 {
			t.Fatalf("unexpected code %d", code)
		}
	}
	if !got429 {
		t.Error("repeated wrong passwords were never slowed down")
	}
}

func TestPackagesStillNeeded(t *testing.T) {
	_, fh, _, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "shop.example.com", "kind": "php", "phpVersion": "8.4", "database": true}, 200)
	waitJob(t, owner, out["job"].(string))
	for name, want := range map[string]string{
		"php8.4":        "shop.example.com uses PHP 8.4",
		"mariadb":       "databases still exist",
		"openlitespeed": "sites still use the web server",
		"restic":        "backup schedules",
	} {
		code, body := owner.do("POST", "/api/packages/remove", map[string]string{"name": name})
		if code != 409 || !strings.Contains(fmt.Sprint(body["error"]), want) {
			t.Errorf("removing %s: got %d %v, want 409 mentioning %q", name, code, body["error"], want)
		}
	}
	if fh.saw("pkg.remove") {
		t.Error("the helper was asked to remove a package that is still needed")
	}
	// a PHP version no site uses can go
	out = owner.must("POST", "/api/packages/remove", map[string]string{"name": "php8.2"}, 200)
	waitJob(t, owner, out["job"].(string))
	if !fh.saw("pkg.remove") {
		t.Error("an unused PHP version wasn't removed")
	}
}

func TestSessionsSurviveRestart(t *testing.T) {
	s, fh, ts, owner := setup(t)
	owner.must("GET", "/api/me", nil, 200)
	s.sessions.flush()

	// a second panel on the same data, as after a restart or upgrade
	s2, err := New(Config{DataDir: s.cfg.DataDir, Listen: ":8443", Helper: fh, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	ts2 := httptest.NewServer(s2.Handler())
	defer ts2.Close()
	owner.base = ts2.URL
	if me := owner.must("GET", "/api/me", nil, 200); me["username"] != "boss" {
		t.Fatalf("me after restart = %v", me)
	}
	// the CSRF token still works for changes
	owner.must("POST", "/api/setup/preset", map[string]string{"preset": "minimal"}, 200)

	// the file holds hashes, never the cookie itself
	raw, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, "sessions.json"))
	u, _ := url.Parse(ts.URL)
	for _, c := range owner.hc.Jar.Cookies(u) {
		if c.Name == sessionCookie && strings.Contains(string(raw), c.Value) {
			t.Fatal("sessions.json contains a raw session cookie")
		}
	}
	if fi, _ := os.Stat(filepath.Join(s.cfg.DataDir, "sessions.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("sessions.json mode = %v", fi.Mode().Perm())
	}

	// signing out is remembered too: replay the old cookie after a restart
	var old *http.Cookie
	for _, c := range owner.hc.Jar.Cookies(u) {
		if c.Name == sessionCookie {
			old = c
		}
	}
	if old == nil {
		t.Fatal("no session cookie")
	}
	owner.must("POST", "/api/logout", nil, 200)
	s3, _ := New(Config{DataDir: s.cfg.DataDir, Listen: ":8443", Helper: fh, Version: "test"})
	ts3 := httptest.NewServer(s3.Handler())
	defer ts3.Close()
	req, _ := http.NewRequest("GET", ts3.URL+"/api/me", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: old.Value})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("a signed-out session came back after a restart: %d", resp.StatusCode)
	}
}

func TestSessionsExpireOnDisk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	ss := newSessionStore(path)
	cookie, _ := ss.create("u1", "1.2.3.4", false)
	ss.mu.Lock()
	for _, s := range ss.m {
		s.seen = time.Now().Add(-3 * time.Hour)
	}
	ss.saveLocked() // expired sessions are dropped on save
	ss.mu.Unlock()
	if again := newSessionStore(path); again.get(cookie) != nil {
		t.Fatal("an idle-expired session came back after a restart")
	}
}

func TestRemoteAccess(t *testing.T) {
	s, fh, ts, owner := setup(t)
	rv := owner.must("GET", "/api/remote", nil, 200)
	if rv["panelUrl"] != "https://100.101.102.103:8443" || !strings.HasPrefix(rv["panelQr"].(string), "data:image/png") || rv["viaTailscale"] != false {
		t.Fatalf("remote view = %v", rv)
	}
	// limiting the panel to Tailscale from outside Tailscale would lock the owner out
	owner.must("PUT", "/api/remote/panel-access", map[string]bool{"tailscaleOnly": true}, 409)
	owner.must("PUT", "/api/remote/panel-access", map[string]bool{"tailscaleOnly": false}, 200)
	owner.must("POST", "/api/remote/tailscale", map[string]string{"authKey": "tskey-auth-abc123-0123456789"}, 200)
	owner.must("POST", "/api/remote/tailscale/logout", nil, 200)

	// the tunnel token is never written to the activity log
	token := "eyJhIjoiMDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWYiLCJ0IjoiNmZmNDJhZTItNzY1ZC00YWRmLTgxMTItMzFjNTVjMTU1MWVmIiwicyI6ImMyVmpjbVYwIn0="
	owner.must("PUT", "/api/remote/tunnel", map[string]string{"token": token}, 200)
	for _, e := range s.audit.Recent(50) {
		if strings.Contains(e.Target+e.Detail, token[:20]) {
			t.Fatal("tunnel token leaked into the activity log")
		}
	}
	if !fh.saw("tunnel.set") {
		t.Error("helper never asked to set the tunnel")
	}
	owner.must("DELETE", "/api/remote/tunnel", nil, 200)

	// share links: manage level can start one, view level can only look
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "share.example.com", "kind": "static"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	owner.must("POST", "/api/users", map[string]any{"username": "watcher", "password": "watcher password 123", "role": "member",
		"sites": map[string]string{id: "view"}}, 200)
	mem := newClient(t, ts.URL)
	lo := mem.must("POST", "/api/login", map[string]string{"username": "watcher", "password": "watcher password 123"}, 200)
	mem.csrf = lo["csrf"].(string)
	mem.must("POST", "/api/sites/"+id+"/share", nil, 403)
	mem.must("GET", "/api/remote", nil, 403)
	mem.must("PUT", "/api/remote/tunnel", map[string]string{"token": token}, 403)
	if sh := mem.must("GET", "/api/sites/"+id+"/share", nil, 200); sh["available"] != true || sh["url"] != nil {
		t.Fatalf("share before start = %v", sh)
	}
	sh := owner.must("POST", "/api/sites/"+id+"/share", nil, 200)
	if sh["url"] != "https://quick-test-link.trycloudflare.com" || !strings.HasPrefix(sh["qr"].(string), "data:image/png") {
		t.Fatalf("share = %v", sh)
	}
	if got := mem.must("GET", "/api/sites/"+id+"/share", nil, 200); got["url"] != sh["url"] {
		t.Fatalf("member doesn't see the share: %v", got)
	}
	rv = owner.must("GET", "/api/remote", nil, 200)
	if shares := rv["shares"].([]any); len(shares) != 1 || shares[0].(map[string]any)["domain"] != "share.example.com" {
		t.Fatalf("remote shares = %v", rv["shares"])
	}
	owner.must("DELETE", "/api/sites/"+id+"/share", nil, 200)
	if got := owner.must("GET", "/api/sites/"+id+"/share", nil, 200); got["url"] != nil {
		t.Fatalf("share still there after stop: %v", got)
	}
}

func TestTailscaleAllowlist(t *testing.T) {
	if !ipAllowed("100.101.102.103", []string{"tailscale"}) || !ipAllowed("fd7a:115c:a1e0::5", []string{"tailscale"}) {
		t.Error("Tailscale address not allowed")
	}
	if ipAllowed("203.0.113.9", []string{"tailscale"}) || ipAllowed("100.128.0.1", []string{"tailscale"}) {
		t.Error("non-Tailscale address allowed")
	}
}

func TestScheduledBackupSkipsAfterManualOne(t *testing.T) {
	s, fh, _, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "sched.example.com", "kind": "static"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	s.store.Update(func(st *store.State) error {
		st.Plans = append(st.Plans, &store.BackupPlan{SiteID: id, Schedule: "daily", KeepLast: 14})
		return nil
	})
	count := func() int {
		fh.mu.Lock()
		defer fh.mu.Unlock()
		n := 0
		for _, c := range fh.calls {
			if c == "backup.run" {
				n++
			}
		}
		return n
	}
	before := count()
	// a manual backup holds the lock while the scheduler decides the site is due...
	s.jobs.busy.Lock()
	done := make(chan struct{})
	go func() { s.runDueBackups(context.Background()); close(done) }()
	time.Sleep(50 * time.Millisecond)
	// ...and finishes, recording its run
	s.store.Update(func(st *store.State) error {
		now := time.Now().UTC()
		st.PlanFor(id).LastRun = &now
		return nil
	})
	s.jobs.busy.Unlock()
	<-done
	if got := count() - before; got != 0 {
		t.Fatalf("scheduler ran %d extra backup(s) right after a manual one", got)
	}
	// once it's really due, it runs
	s.store.Update(func(st *store.State) error {
		old := time.Now().Add(-25 * time.Hour)
		st.PlanFor(id).LastRun = &old
		return nil
	})
	s.runDueBackups(context.Background())
	if got := count() - before; got != 1 {
		t.Fatalf("due backup ran %d times, want 1", got)
	}
}

func TestNewerVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"0.1.1", "v0.1.2", true}, {"0.1.2", "v0.1.2", false}, {"0.2.0", "v0.1.9", false},
		{"0.9.0", "v0.10.0", true}, {"0.1.0-test", "v0.1.0", true}, {"0.1.0", "v0.1.0-rc.1", false},
		{"1.0.0", "v0.99.99", false}, {"0.1.0-dev", "v0.2.0", true},
	}
	for _, c := range cases {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("newerVersion(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestUpdates(t *testing.T) {
	_, fh, ts, owner := setup(t)
	u := owner.must("GET", "/api/update", nil, 200)
	if u["current"] != "test" || u["latest"] != nil {
		t.Fatalf("update view before any check = %v", u)
	}
	if fh.saw("self.check") || fh.saw("applist.refresh") {
		t.Fatal("GitHub was asked without anyone clicking")
	}
	if l := u["appList"].(map[string]any); l["from"] != "program" || l["made"] == nil || l["error"] != nil {
		t.Errorf("the app list, before any check = %v", l)
	}
	// The app list not being there doesn't stop the check.
	fh.fail = map[string]error{"applist.refresh": errors.New("HTTP 404")}
	u = owner.must("POST", "/api/update/check", nil, 200)
	if l := u["appList"].(map[string]any); l["error"] != "HTTP 404" {
		t.Errorf("the app list, when it couldn't be had = %v", l)
	}
	fh.fail = nil
	u = owner.must("POST", "/api/update/check", nil, 200)
	if l := u["appList"].(map[string]any); l["error"] != nil {
		t.Errorf("the app list, after a good check = %v", l)
	}
	if u["newer"] != true || u["latest"].(map[string]any)["tag"] != "v9.9.9" {
		t.Fatalf("after check = %v", u)
	}
	owner.must("PUT", "/api/update/settings", map[string]bool{"autoCheck": true}, 200)
	out := owner.must("POST", "/api/update", map[string]string{"tag": "v9.9.9"}, 200)
	waitJob(t, owner, out["job"].(string))
	if !fh.saw("self.update") {
		t.Error("helper never asked to update")
	}
	// members can't see or install updates
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member"}, 200)
	mem := newClient(t, ts.URL)
	lo := mem.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)
	mem.csrf = lo["csrf"].(string)
	mem.must("GET", "/api/update", nil, 403)
	mem.must("POST", "/api/update/check", nil, 403)
	mem.must("POST", "/api/update", map[string]string{"tag": "v9.9.9"}, 403)
}

func TestSecurity(t *testing.T) {
	_, fh, ts, owner := setup(t)
	sec := owner.must("GET", "/api/security", nil, 200)
	if jails := sec["jails"].([]any); len(jails) != 1 {
		t.Fatalf("security = %v", sec)
	}
	owner.must("POST", "/api/security/unban", map[string]string{"ip": "203.0.113.9"}, 200)
	if !fh.saw("security.unban") {
		t.Error("helper never asked to unban")
	}
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member"}, 200)
	mem := newClient(t, ts.URL)
	lo := mem.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)
	mem.csrf = lo["csrf"].(string)
	mem.must("GET", "/api/security", nil, 403)
	mem.must("POST", "/api/security/unban", map[string]string{"ip": "203.0.113.9"}, 403)
	mem.must("POST", "/api/security/scan", nil, 403)
	mem.must("PUT", "/api/security/settings", map[string]bool{"weekly": true}, 403)

	// the check-up and the scan run as jobs, one at a time
	for _, kind := range []string{"audit", "scan"} {
		out := owner.must("POST", "/api/security/"+kind, nil, 200)
		waitJob(t, owner, out["job"].(string))
		if !fh.saw("security." + kind) {
			t.Errorf("helper never asked to run security.%s", kind)
		}
	}
	if sec := owner.must("PUT", "/api/security/settings", map[string]bool{"weekly": true}, 200); sec["weekly"] != true {
		t.Errorf("weekly not on: %v", sec)
	}
}

func TestWeeklySecurity(t *testing.T) {
	s, _, _, _ := setup(t)
	runAt := func() (t time.Time) {
		s.store.View(func(st *store.State) { t = st.Settings.SecurityRunAt })
		return
	}
	night := time.Date(2026, 12, 6, 3, 0, 0, 0, time.Local)
	s.weeklySecurity(context.Background(), night)
	if !runAt().IsZero() {
		t.Fatal("ran without being turned on")
	}
	s.store.Update(func(st *store.State) error { st.Settings.WeeklySecurity = true; return nil })
	s.weeklySecurity(context.Background(), night.Add(-2*time.Hour)) // 1 am: not at night yet
	if !runAt().IsZero() {
		t.Fatal("ran outside the night window")
	}
	s.weeklySecurity(context.Background(), night)
	if !runAt().Equal(night.UTC()) {
		t.Fatalf("didn't run at night: %v", runAt())
	}
	waitUnlocked(t)
	s.weeklySecurity(context.Background(), night.Add(24*time.Hour))
	if !runAt().Equal(night.UTC()) {
		t.Fatal("ran again the next day")
	}
	s.weeklySecurity(context.Background(), night.Add(7*24*time.Hour))
	if !runAt().Equal(night.Add(7 * 24 * time.Hour).UTC()) {
		t.Fatal("didn't run a week later")
	}
	waitUnlocked(t)
}

// waitUnlocked waits for a background security run to finish.
func waitUnlocked(t *testing.T) {
	for i := 0; i < 200; i++ {
		if securityRun.TryLock() {
			securityRun.Unlock()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the security run never finished")
}

func TestSecurityChecks(t *testing.T) {
	if c := securityChecks(helper.SecurityStatus{}); len(c) != 0 {
		t.Errorf("nothing installed, yet %v", c)
	}
	st := helper.SecurityStatus{ClamAV: true, Definitions: true, Lynis: true,
		Scan:  &helper.MalwareScan{Found: []helper.MalwareHit{{Path: "/srv/own/sites/a/public/x.php", Signature: "Php.Webshell"}}},
		Audit: &helper.Audit{Warnings: []helper.Finding{{ID: "PKGS-7392", Text: "vulnerable packages"}}}}
	if c := securityChecks(st); !hasCheck(c, "malware") || !hasCheck(c, "audit-warnings") || hasCheck(c, "malware-definitions") {
		t.Errorf("checks %v", c)
	}
	if c := securityChecks(helper.SecurityStatus{ClamAV: true}); !hasCheck(c, "malware-definitions") {
		t.Errorf("no warning about missing definitions: %v", c)
	}
}

func TestSFTP(t *testing.T) {
	_, fh, ts, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "files.example.com", "kind": "static"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	st := owner.must("GET", "/api/sites/"+id+"/sftp", nil, 200)
	if st["enabled"] != false || st["host"] != "files.example.com" {
		t.Fatalf("sftp before = %v", st)
	}
	on := owner.must("POST", "/api/sites/"+id+"/sftp", map[string]any{}, 200)
	if pw, _ := on["password"].(string); len(pw) < 20 || on["enabled"] != true {
		t.Fatalf("turning SFTP on gave %v", on)
	}
	// adding a key doesn't make a new password
	if k := owner.must("POST", "/api/sites/"+id+"/sftp", map[string]any{"key": "ssh-ed25519 AAAA"}, 200); k["password"] != nil {
		t.Fatal("adding a key changed the password")
	}
	if again := owner.must("POST", "/api/sites/"+id+"/sftp", map[string]any{"newPassword": true}, 200); again["password"] == nil {
		t.Fatal("no new password")
	}
	// passwords never reach the activity log
	for _, e := range owner.auditFor(t) {
		if strings.Contains(e, on["password"].(string)) {
			t.Fatal("SFTP password in the activity log")
		}
	}
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member", "sites": map[string]string{id: "view"}}, 200)
	mem := newClient(t, ts.URL)
	lo := mem.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)
	mem.csrf = lo["csrf"].(string)
	mem.must("GET", "/api/sites/"+id+"/sftp", nil, 200)
	mem.must("POST", "/api/sites/"+id+"/sftp", map[string]any{"newPassword": true}, 403)
	mem.must("DELETE", "/api/sites/"+id+"/sftp", nil, 403)
	owner.must("DELETE", "/api/sites/"+id+"/sftp", nil, 200)
	if !fh.saw("sftp.disable") {
		t.Error("helper never asked to turn SFTP off")
	}
}

// auditFor returns the activity log entries as raw JSON strings.
func (c *client) auditFor(t *testing.T) []string {
	out := c.must("GET", "/api/audit", nil, 200)
	var lines []string
	for _, e := range out["list"].([]any) {
		b, _ := json.Marshal(e)
		lines = append(lines, string(b))
	}
	return lines
}

func TestDeployAPIAndWebhook(t *testing.T) {
	s, fh, ts, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "app.example.com", "kind": "php", "phpVersion": "8.4"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	if d := owner.must("GET", "/api/sites/"+id+"/deploy", nil, 200); d["connected"] != false {
		t.Fatalf("deploy before connecting = %v", d)
	}
	owner.must("POST", "/api/sites/"+id+"/deploy", nil, 409) // nothing connected yet
	owner.must("PUT", "/api/sites/"+id+"/deploy", map[string]any{"repo": "https://user:pw@github.com/me/app.git"}, 400)
	d := owner.must("PUT", "/api/sites/"+id+"/deploy", map[string]any{"repo": "git@github.com:me/app.git", "branch": "main",
		"webDir": "/public/", "build": "composer install --no-dev", "shared": []string{".env", " storage/ "}, "auto": true}, 200)
	if d["webDir"] != "public" || d["webhookSecret"] == "" || d["webhookUrl"] == nil {
		t.Fatalf("deploy settings = %v", d)
	}
	secret := d["webhookSecret"].(string)
	j := owner.must("POST", "/api/sites/"+id+"/deploy", nil, 200)
	waitJob(t, owner, j["job"].(string))
	if !fh.saw("deploy.run") {
		t.Fatal("helper never asked to deploy")
	}
	var hist []store.DeployRun
	s.store.View(func(st *store.State) { hist = st.DeployFor(id).History })
	if len(hist) != 1 || !hist[0].OK || hist[0].By != "boss" {
		t.Fatalf("history = %+v", hist)
	}

	hook := func(headers map[string]string, body string) int {
		req, _ := http.NewRequest("POST", ts.URL+"/api/hooks/deploy/"+id, strings.NewReader(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	sign := func(body string) string {
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(body))
		return "sha256=" + hex.EncodeToString(m.Sum(nil))
	}
	push := `{"ref":"refs/heads/main"}`
	if c := hook(map[string]string{"X-Hub-Signature-256": sign("other body")}, push); c != 403 {
		t.Fatalf("badly signed webhook got %d", c)
	}
	if c := hook(map[string]string{}, push); c != 403 {
		t.Fatalf("unsigned webhook got %d", c)
	}
	if c := hook(map[string]string{"X-Gitlab-Token": "wrong"}, push); c != 403 {
		t.Fatalf("wrong GitLab token got %d", c)
	}
	if c := hook(map[string]string{"X-Hub-Signature-256": sign(push), "X-GitHub-Event": "ping"}, push); c != 200 {
		t.Fatalf("ping got %d", c)
	}
	other := `{"ref":"refs/heads/dev"}`
	if c := hook(map[string]string{"X-Hub-Signature-256": sign(other)}, other); c != 200 {
		t.Fatalf("push to another branch got %d", c)
	}
	if c := hook(map[string]string{"X-Hub-Signature-256": sign(push)}, push); c != 200 {
		t.Fatalf("good GitHub webhook got %d", c)
	}
	if c := hook(map[string]string{"X-Gitlab-Token": secret}, push); c != 200 {
		t.Fatalf("good GitLab webhook got %d", c)
	}
	time.Sleep(200 * time.Millisecond)
	s.store.View(func(st *store.State) { hist = st.DeployFor(id).History })
	if len(hist) < 2 || hist[0].By != "push" {
		t.Fatalf("webhook deploys not recorded: %+v", hist)
	}
	owner.must("POST", "/api/sites/"+id+"/deploy/rollback", map[string]string{"release": "20261129-120000"}, 200)
	if !fh.saw("deploy.switch") {
		t.Error("rollback never reached the helper")
	}
	// a member who can only view can't deploy or see the secret
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member", "sites": map[string]string{id: "view"}}, 200)
	mem := newClient(t, ts.URL)
	lo := mem.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)
	mem.csrf = lo["csrf"].(string)
	if v := mem.must("GET", "/api/sites/"+id+"/deploy", nil, 200); v["webhookSecret"] != nil {
		t.Fatal("a viewer can see the webhook secret")
	}
	mem.must("POST", "/api/sites/"+id+"/deploy", nil, 403)
	mem.must("PUT", "/api/sites/"+id+"/deploy", map[string]any{"repo": "git@github.com:me/x.git"}, 403)
	// a deploy-level API token can deploy (for CI)
	tok := owner.must("POST", "/api/tokens", map[string]any{"name": "ci", "sites": map[string]string{id: "deploy"}}, 200)
	ci := newClient(t, ts.URL)
	ci.auth = tok["token"].(string)
	ci.must("POST", "/api/sites/"+id+"/deploy", nil, 200)
	ci.must("PUT", "/api/sites/"+id+"/deploy", map[string]any{"repo": "git@github.com:me/x.git"}, 403)
}

func TestApps(t *testing.T) {
	s, fh, ts, owner := setup(t)
	cat := owner.must("GET", "/api/apps", nil, 200)
	byName := map[string]map[string]any{}
	for _, x := range cat["catalog"].([]any) {
		m := x.(map[string]any)
		byName[m["name"].(string)] = m
	}
	// the fake server has 1 GB: Immich doesn't fit, Uptime Kuma does
	if byName["immich"]["fits"] != false || byName["uptime-kuma"]["fits"] != true {
		t.Fatalf("fit = %v / %v", byName["immich"]["fits"], byName["uptime-kuma"]["fits"])
	}
	owner.must("POST", "/api/apps", map[string]any{"name": "immich", "domain": "photos.example.com"}, 409)
	owner.must("POST", "/api/apps", map[string]any{"name": "nope", "domain": "x.example.com"}, 400)
	owner.must("POST", "/api/apps", map[string]any{"name": "vaultwarden", "domain": "not a domain"}, 400)
	out := owner.must("POST", "/api/apps", map[string]any{"name": "vaultwarden", "domain": "https://Vault.Example.com/"}, 200)
	j := waitJob(t, owner, out["job"].(string))
	res := j["result"].(map[string]any)
	if res["url"] != "https://vault.example.com" {
		t.Fatalf("result = %v", res)
	}
	login := res["login"].([]any)
	if len(login) != 1 || len(login[0].(map[string]any)["value"].(string)) < 20 {
		t.Fatalf("login = %v", login)
	}
	var site *store.Site
	var app *store.App
	s.store.View(func(st *store.State) {
		app = st.Apps[0]
		site = st.SiteByID(app.SiteID)
	})
	if site == nil || site.Kind != "proxy" || site.ProxyPort != app.Port || app.Port < 20000 || site.AppID != app.ID {
		t.Fatalf("site %+v app %+v", site, app)
	}
	// its containers run as its site's, so the site's limits hold the app
	if a := mustJSON(fh.lastArgs(t, "app.install")); !strings.Contains(a, `"sysUser":"`+site.SysUser+`"`) {
		t.Errorf("app.install = %s", a)
	}
	owner.must("PUT", "/api/sites/"+site.ID+"/limits", map[string]any{"memoryMb": 256, "phpWorkers": 4}, 400)
	owner.must("PUT", "/api/sites/"+site.ID+"/limits", map[string]any{"memoryMb": 256, "cpu": 50}, 200)
	if a := mustJSON(fh.lastArgs(t, "ols.apply")); !strings.Contains(a, `"app":"`+app.ID+`"`) || !strings.Contains(a, `"memoryMb":256`) {
		t.Errorf("ols.apply = %s", a)
	}
	// its site can't be deleted on its own
	owner.must("DELETE", "/api/sites/"+site.ID, nil, 409)
	// the same domain can't be used twice
	owner.must("POST", "/api/apps", map[string]any{"name": "uptime-kuma", "domain": "vault.example.com"}, 409)
	list := owner.must("GET", "/api/apps", nil, 200)
	if inst := list["installed"].([]any); len(inst) != 1 || inst[0].(map[string]any)["status"].(map[string]any)["running"] != true {
		t.Fatalf("installed = %v", list["installed"])
	}
	owner.must("GET", "/api/apps/"+app.ID+"/logs", nil, 200)
	// updates: it was installed at the catalogue's version, so there's none yet
	if app.Version == "" || list["installed"].([]any)[0].(map[string]any)["updateAvailable"] != false {
		t.Fatalf("version %q, installed %v", app.Version, list["installed"])
	}
	newest := app.Version
	s.store.Update(func(st *store.State) error { st.Apps[0].Version = "0.0.1"; return nil })
	list = owner.must("GET", "/api/apps", nil, 200)
	if inst := list["installed"].([]any)[0].(map[string]any); inst["updateAvailable"] != true || inst["version"] != "0.0.1" {
		t.Fatalf("after a catalogue change: %v", inst)
	}
	if !hasCheck(s.runDoctor(context.Background()), "apps-update") {
		t.Error("Doctor doesn't mention the app update")
	}
	// what's really here counts, not what was saved: a restore brings an
	// older version back
	s.store.Update(func(st *store.State) error { st.Apps[0].Version = newest; return nil })
	fh.mu.Lock()
	fh.appHas = "1.0.0"
	fh.mu.Unlock()
	list = owner.must("GET", "/api/apps", nil, 200)
	if inst := list["installed"].([]any)[0].(map[string]any); inst["updateAvailable"] != true || inst["version"] != "1.0.0" || inst["latest"] != newest {
		t.Fatalf("after a restore of an older version: %v", inst)
	}
	// an update asks for the newest list, and wants Backups for its snapshot
	s.updates.listTry = time.Time{}
	asked, installs := fh.times("applist.refresh"), fh.times("pkg.install")
	up := owner.must("POST", "/api/apps/"+app.ID+"/update", nil, 200)
	ran := waitJob(t, owner, up["job"].(string))
	if l := ran["log"].(string); !strings.Contains(l, "Installing Backups (restic) first") || !strings.Contains(l, "now runs "+newest) || !strings.Contains(l, "safety snapshot from before") {
		t.Errorf("the update's log:\n%s", l)
	}
	if fh.times("applist.refresh") != asked+1 || fh.times("pkg.install") != installs+1 {
		t.Error("the update didn't ask for the newest app list, or for Backups")
	}
	if a := mustJSON(fh.lastArgs(t, "app.status")); !strings.Contains(a, `"name":"vaultwarden"`) {
		t.Errorf("app.status = %s", a)
	}
	s.store.View(func(st *store.State) {
		if st.Apps[0].Version != newest {
			t.Errorf("after the update it runs %q", st.Apps[0].Version)
		}
	})
	if !fh.saw("app.update") || hasCheck(s.runDoctor(context.Background()), "apps-update") {
		t.Error("the update didn't reach the helper, or Doctor still lists it")
	}
	rm := owner.must("DELETE", "/api/apps/"+app.ID+"?deleteData=1", nil, 200)
	waitJob(t, owner, rm["job"].(string))
	s.store.View(func(st *store.State) {
		if len(st.Apps) != 0 || st.SiteByID(site.ID) != nil {
			t.Error("app or its site left behind")
		}
	})
	if !fh.saw("app.remove") {
		t.Error("helper never asked to remove the app")
	}
	// a manual proxy site for your own app
	owner.must("POST", "/api/sites", map[string]any{"domain": "node.example.com", "kind": "proxy", "proxyPort": 22000}, 400)
	ps := owner.must("POST", "/api/sites", map[string]any{"domain": "node.example.com", "kind": "proxy", "proxyPort": 3000}, 200)
	waitJob(t, owner, ps["job"].(string))
	// a proxy to an app of yours runs nothing of Project OWN's to limit
	owner.must("PUT", "/api/sites/"+ps["siteId"].(string)+"/limits", map[string]any{"memoryMb": 256}, 400)
	// members can't touch apps
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member"}, 200)
	mem := newClient(t, ts.URL)
	lo := mem.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)
	mem.csrf = lo["csrf"].(string)
	mem.must("GET", "/api/apps", nil, 403)
	mem.must("POST", "/api/apps", map[string]any{"name": "uptime-kuma", "domain": "k.example.com"}, 403)
}

func TestReserveApp(t *testing.T) {
	s, _, _, _ := setup(t)
	p1, release1, err := s.reserveApp("a.example.com")
	if err != nil {
		t.Fatal(err)
	}
	// a second install started before the first is saved gets another port
	p2, release2, err := s.reserveApp("b.example.com")
	if err != nil || p2 == p1 {
		t.Fatalf("second port %d (first %d), err %v", p2, p1, err)
	}
	// and can't take a domain that's still being installed
	if _, _, err := s.reserveApp("a.example.com"); err == nil {
		t.Fatal("the same domain was reserved twice")
	}
	release1()
	release2()
	if _, release, err := s.reserveApp("a.example.com"); err != nil {
		t.Fatalf("not released: %v", err)
	} else {
		release()
	}
}

func hasCheck(checks []Check, id string) bool {
	for _, c := range checks {
		if c.ID == id {
			return true
		}
	}
	return false
}

func TestAppFit(t *testing.T) {
	a := &apps.App{Title: "Big", MinMemoryMB: 2048, DiskMB: 3000}
	for _, c := range []struct {
		si           helper.SystemInfo
		memory, disk bool
	}{
		{helper.SystemInfo{MemTotalMB: 4096, DiskTotalMB: 50000, DiskFreeMB: 20000}, false, false},
		{helper.SystemInfo{MemTotalMB: 1024, DiskTotalMB: 50000, DiskFreeMB: 20000}, true, false},
		{helper.SystemInfo{MemTotalMB: 4096, DiskTotalMB: 50000, DiskFreeMB: 3500}, false, true}, // 3000 + 1024 spare
		{helper.SystemInfo{}, false, false}, // unknown: don't block
	} {
		memory, disk := tooSmall(a, c.si)
		if (memory != "") != c.memory || (disk != "") != c.disk {
			t.Errorf("%+v: memory %q, disk %q", c.si, memory, disk)
		}
	}
}

func TestMemoryFits(t *testing.T) {
	for _, c := range []struct {
		total, need int
		fits        bool
	}{
		{952, 1024, true},   // a "1 GB" cloud server
		{1967, 2048, true},  // a "2 GB" one
		{3910, 4096, true},  // a "4 GB" one
		{952, 2048, false},  // 1 GB isn't 2 GB
		{1967, 4096, false}, // nor is 2 GB 4 GB
		{0, 4096, true},     // unknown: don't block
		{952, 0, true},      // no minimum
	} {
		if got := memoryFits(c.total, c.need); got != c.fits {
			t.Errorf("memoryFits(%d, %d) = %v", c.total, c.need, got)
		}
	}
}

func (f *fakeHelper) count(action string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == action {
			n++
		}
	}
	return n
}

func TestOffsite(t *testing.T) {
	s, fh, ts, owner := setup(t)
	if d := owner.must("GET", "/api/backups/offsite", nil, 200); d["offsite"] != nil || d["kitAt"] != nil {
		t.Fatalf("fresh server: %v", d)
	}
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "shop.example.com", "kind": "php", "phpVersion": "8.4", "database": true}, 200)
	waitJob(t, owner, out["job"].(string))
	siteID := out["siteId"].(string)
	fh.mu.Lock()
	fh.keys = map[string]string{siteID: "k3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3y"}
	fh.mu.Unlock()

	// bad settings are refused before anything runs
	owner.must("PUT", "/api/backups/offsite", map[string]any{"kind": "s3", "bucket": "Bad_Bucket", "accessKey": "k", "secretKey": "secret123"}, 400)
	owner.must("PUT", "/api/backups/offsite", map[string]any{"kind": "ftp"}, 400)
	// connecting copies every site's backups straight away
	cfg := map[string]any{"kind": "s3", "endpoint": "https://s3.example.com", "bucket": "my-backups", "accessKey": "AKIA1", "secretKey": "very-secret-1", "path": "own/test"}
	j := owner.must("PUT", "/api/backups/offsite", cfg, 200)
	waitJob(t, owner, j["job"].(string))
	if !fh.saw("offsite.configure") || fh.count("offsite.copy") != 1 {
		t.Fatalf("configure %v, copies %d", fh.saw("offsite.configure"), fh.count("offsite.copy"))
	}
	var st store.State
	s.store.View(func(x *store.State) { st = *x })
	if st.Settings.Offsite == nil || st.Settings.Offsite.Bucket != "my-backups" {
		t.Fatalf("offsite = %+v", st.Settings.Offsite)
	}
	raw, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, "state.json"))
	if strings.Contains(string(raw), "very-secret-1") {
		t.Fatal("the secret key is in the panel's state")
	}
	audit, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, "audit.log"))
	if strings.Contains(string(audit), "very-secret-1") {
		t.Fatal("the secret key is in the activity log")
	}
	d := owner.must("GET", "/api/backups/offsite", nil, 200)
	if sites := d["sites"].([]any); len(sites) != 1 || sites[0].(map[string]any)["lastOffsite"] == nil {
		t.Fatalf("sites = %v", d["sites"])
	}
	// every backup is copied right after it's taken
	b := owner.must("POST", "/api/sites/"+siteID+"/backups", nil, 200)
	waitJob(t, owner, b["job"].(string))
	if fh.count("offsite.copy") != 2 {
		t.Fatalf("copies after a backup: %d", fh.count("offsite.copy"))
	}

	// until the kit is downloaded, Doctor asks for it
	if !hasCheck(s.runDoctor(context.Background()), "recovery-kit") {
		t.Error("Doctor doesn't ask for the recovery kit")
	}
	kit := owner.must("GET", "/api/backups/kit", nil, 200)
	ks := kit["sites"].([]any)
	if kit["kind"] != kitKind || len(ks) != 1 || ks[0].(map[string]any)["key"] == "" || len(ks[0].(map[string]any)["databases"].([]any)) != 1 {
		t.Fatalf("kit = %v", kit)
	}
	if hasCheck(s.runDoctor(context.Background()), "recovery-kit") {
		t.Error("Doctor still asks for the kit after it was downloaded")
	}

	// only owners get the keys or change where copies go
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member"}, 200)
	mem := newClient(t, ts.URL)
	lo := mem.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)
	mem.csrf = lo["csrf"].(string)
	mem.must("GET", "/api/backups/kit", nil, 403)
	mem.must("GET", "/api/backups/offsite", nil, 403)
	mem.must("PUT", "/api/backups/offsite", cfg, 403)
	mem.must("POST", "/api/backups/recover", map[string]any{}, 403)

	// bringing a site back from a kit
	old := map[string]any{"id": "recov123abcd", "domain": "old.example.com", "kind": "php", "phpVersion": "8.3",
		"databases": []string{"old_db"}, "key": "k3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3y"}
	owner.must("POST", "/api/backups/recover", map[string]any{"kit": map[string]any{"kind": "something-else", "version": 1}, "sites": []string{"recov123abcd"}}, 400)
	clash := map[string]any{"id": "other12345ab", "domain": "shop.example.com", "kind": "static", "key": "x"}
	owner.must("POST", "/api/backups/recover", map[string]any{"kit": map[string]any{"kind": kitKind, "version": 1, "sites": []any{clash}}, "sites": []string{"other12345ab"}}, 409)
	bad := map[string]any{"id": "../../etc", "domain": "x.example.com", "kind": "static", "key": "x"}
	owner.must("POST", "/api/backups/recover", map[string]any{"kit": map[string]any{"kind": kitKind, "version": 1, "sites": []any{bad}}, "sites": []string{"../../etc"}}, 400)
	rj := owner.must("POST", "/api/backups/recover", map[string]any{"kit": map[string]any{"kind": kitKind, "version": 1, "sites": []any{old}}, "sites": []string{"recov123abcd"}}, 200)
	waitJob(t, owner, rj["job"].(string))
	s.store.View(func(x *store.State) {
		site := x.SiteByID("recov123abcd")
		if site == nil || site.Domain != "old.example.com" || site.PHPVersion != "8.3" {
			t.Fatalf("recovered site = %+v", site)
		}
		if db := x.DatabaseByName("old_db"); db == nil || db.SiteID != "recov123abcd" || db.User != "old_db" {
			t.Errorf("recovered database = %+v", db)
		}
		if x.PlanFor("recov123abcd") == nil {
			t.Error("no backup plan for the recovered site")
		}
	})
	if !fh.saw("backup.recover") || !fh.saw("pkg.install") {
		t.Error("recovery didn't install PHP 8.3 and MariaDB, or never restored")
	}
	// its key is the one in the kit it came from, so no new kit is needed
	rb := owner.must("POST", "/api/sites/recov123abcd/backups", nil, 200)
	waitJob(t, owner, rb["job"].(string))
	if hasCheck(s.runDoctor(context.Background()), "recovery-kit") {
		t.Error("Doctor asks for a new kit because of a site that came from one")
	}
	// but a new site with a backup isn't in any kit yet
	ns := owner.must("POST", "/api/sites", map[string]any{"domain": "new.example.com", "kind": "static"}, 200)
	waitJob(t, owner, ns["job"].(string))
	if hasCheck(s.runDoctor(context.Background()), "recovery-kit") {
		t.Error("Doctor asks for the kit before the new site has a backup (and so a key)")
	}
	nb := owner.must("POST", "/api/sites/"+ns["siteId"].(string)+"/backups", nil, 200)
	waitJob(t, owner, nb["job"].(string))
	if !hasCheck(s.runDoctor(context.Background()), "recovery-kit") {
		t.Error("Doctor doesn't ask for a new kit once the new site has a backup")
	}

	// turning it off
	owner.must("DELETE", "/api/backups/offsite", nil, 200)
	s.store.View(func(x *store.State) {
		if x.Settings.Offsite != nil {
			t.Error("still on")
		}
	})
}

func TestNodeSite(t *testing.T) {
	s, fh, ts, owner := setup(t)
	// a start command must be one line
	owner.must("POST", "/api/sites", map[string]any{"domain": "api.example.com", "kind": "node", "start": "npm start\nrm -rf /"}, 400)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "api.example.com", "kind": "node"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	var site store.Site
	s.store.View(func(st *store.State) { site = *st.SiteByID(id) })
	if site.Kind != "node" || site.Start != "npm start" || site.ProxyPort < 30000 || site.ProxyPort >= 40000 {
		t.Fatalf("site = %+v", site)
	}
	if !fh.saw("pkg.install") || !fh.saw("runtime.apply") {
		t.Error("Node.js wasn't installed, or the app's service wasn't set up")
	}
	// a second app gets another port
	out2 := owner.must("POST", "/api/sites", map[string]any{"domain": "py.example.com", "kind": "python", "start": "gunicorn --bind 127.0.0.1:$PORT app:app"}, 200)
	waitJob(t, owner, out2["job"].(string))
	s.store.View(func(st *store.State) {
		if py := st.SiteByID(out2["siteId"].(string)); py == nil || py.ProxyPort == site.ProxyPort || py.Start != "gunicorn --bind 127.0.0.1:$PORT app:app" {
			t.Errorf("python site = %+v", py)
		}
	})
	// PHP sites have no app
	php := owner.must("POST", "/api/sites", map[string]any{"domain": "php.example.com", "kind": "php"}, 200)
	waitJob(t, owner, php["job"].(string))
	owner.must("GET", "/api/sites/"+php["siteId"].(string)+"/app", nil, 400)
	// the app: status, start command, restart, settings, log
	if a := owner.must("GET", "/api/sites/"+id+"/app", nil, 200); a["start"] != "npm start" || a["port"].(float64) != float64(site.ProxyPort) {
		t.Errorf("app = %v", a)
	}
	owner.must("PUT", "/api/sites/"+id+"/app", map[string]string{"start": ""}, 400)
	j := owner.must("PUT", "/api/sites/"+id+"/app", map[string]string{"start": "node server.js"}, 200)
	waitJob(t, owner, j["job"].(string))
	s.store.View(func(st *store.State) {
		if st.SiteByID(id).Start != "node server.js" {
			t.Error("start command not saved")
		}
	})
	waitJob(t, owner, owner.must("POST", "/api/sites/"+id+"/app/restart", nil, 200)["job"].(string))
	owner.must("POST", "/api/sites/"+id+"/app/explode", nil, 404)
	if env := owner.must("GET", "/api/sites/"+id+"/app/env", nil, 200); env["env"].(map[string]any)["API_KEY"] != "secret-value-1" {
		t.Errorf("env = %v", env)
	}
	waitJob(t, owner, owner.must("PUT", "/api/sites/"+id+"/app/env", map[string]any{"env": map[string]string{"API_KEY": "secret-value-2"}}, 200)["job"].(string))
	if !fh.saw("runtime.env.set") || !fh.saw("runtime.control") {
		t.Error("settings or restart never reached the helper")
	}
	audit, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, "audit.log"))
	if strings.Contains(string(audit), "secret-value") {
		t.Error("a setting's value is in the activity log")
	}
	owner.must("GET", "/api/sites/"+id+"/app/logs", nil, 200)
	// Doctor notices an app that keeps failing
	if !hasCheck(s.runDoctor(context.Background()), "site-apps-down") {
		t.Error("Doctor doesn't report the failing app")
	}
	// a member with deploy access can restart, but not see settings
	owner.must("POST", "/api/users", map[string]any{"username": "dev", "password": "dev password 1234", "role": "member",
		"sites": map[string]string{id: "deploy"}}, 200)
	dev := newClient(t, ts.URL)
	lo := dev.must("POST", "/api/login", map[string]string{"username": "dev", "password": "dev password 1234"}, 200)
	dev.csrf = lo["csrf"].(string)
	dev.must("GET", "/api/sites/"+id+"/app", nil, 200)
	dev.must("POST", "/api/sites/"+id+"/app/restart", nil, 200)
	dev.must("GET", "/api/sites/"+id+"/app/env", nil, 403)
	dev.must("POST", "/api/sites/"+id+"/app/stop", nil, 403)
}

func TestGameServer(t *testing.T) {
	s, fh, _, owner := setup(t)
	s.store.Update(func(st *store.State) error { st.Settings.SetupDone = true; return nil }) // the firewall is managed after setup
	owner.must("POST", "/api/apps", map[string]any{"name": "minecraft-bedrock"}, 400)        // the EULA wasn't accepted
	owner.must("POST", "/api/apps", map[string]any{"name": "minecraft-bedrock", "eula": true, "options": map[string]string{"mode": "hardcore"}}, 400)
	owner.must("POST", "/api/apps", map[string]any{"name": "minecraft-bedrock", "eula": true, "options": map[string]string{"motd": "x\" privileged: true"}}, 400)
	// Java needs a bigger server than the test one (1 GB)
	owner.must("POST", "/api/apps", map[string]any{"name": "minecraft-java", "eula": true}, 409)
	before := fh.count("firewall.apply")
	out := owner.must("POST", "/api/apps", map[string]any{"name": "minecraft-bedrock", "eula": true, "options": map[string]string{"mode": "creative", "whitelist": "off"}}, 200)
	j := waitJob(t, owner, out["job"].(string))
	res := j["result"].(map[string]any)
	if res["public"] == nil || !strings.HasSuffix(res["public"].(string), "/udp") {
		t.Fatalf("result = %v", res)
	}
	var app store.App
	s.store.View(func(st *store.State) { app = *st.Apps[0] })
	if app.SiteID != "" || app.Public != res["public"] || app.Options["mode"] != "creative" || app.Options["difficulty"] != "normal" {
		t.Fatalf("app = %+v", app)
	}
	if fh.count("firewall.apply") <= before {
		t.Error("the firewall wasn't updated for the game's port")
	}
	if rules := s.firewallRules(context.Background(), false); !slices.Contains(rules.Ports, app.Public) {
		t.Errorf("the firewall doesn't open %s: %v", app.Public, rules.Ports)
	}
	list := owner.must("GET", "/api/apps", nil, 200)
	if inst := list["installed"].([]any)[0].(map[string]any); inst["public"] != app.Public || inst["console"] != true || inst["domain"] != "" {
		t.Errorf("installed = %v", inst)
	}
	owner.must("POST", "/api/apps/"+app.ID+"/command", map[string]string{"command": "allowlist add Steve"}, 200)
	audit, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, "audit.log"))
	if !strings.Contains(string(audit), "allowlist add Steve") {
		t.Error("console commands aren't in the activity log")
	}
	rm := owner.must("DELETE", "/api/apps/"+app.ID+"?deleteData=1", nil, 200)
	waitJob(t, owner, rm["job"].(string))
	if rules := s.firewallRules(context.Background(), false); slices.Contains(rules.Ports, app.Public) {
		t.Error("the game's port is still open after removing it")
	}
}

func TestRiftlineRelay(t *testing.T) {
	s, fh, ts, owner := setup(t)
	s.store.Update(func(st *store.State) error { st.Settings.SetupDone = true; return nil })
	// no licence to accept; the code holds the address the panel was opened at
	out := owner.must("POST", "/api/apps", map[string]any{"name": "riftline-relay"}, 200)
	res := waitJob(t, owner, out["job"].(string))["result"].(map[string]any)
	u, _ := url.Parse(ts.URL)
	host := u.Hostname()
	code, _ := res["relayCode"].(string)
	if res["public"] != "29870/udp" || !strings.HasPrefix(code, "rift1:"+host+":29870:") || len(strings.TrimPrefix(code, "rift1:"+host+":29870:")) < 16 {
		t.Fatalf("result = %v", res)
	}
	var app store.App
	s.store.View(func(st *store.State) { app = *st.Apps[0] })
	if rules := s.firewallRules(context.Background(), false); !slices.Contains(rules.Ports, "29870/udp") {
		t.Errorf("the firewall doesn't open the relay's port: %v", rules.Ports)
	}
	inst := owner.must("GET", "/api/apps", nil, 200)["installed"].([]any)[0].(map[string]any)
	if inst["relay"] != true || inst["console"] == true {
		t.Errorf("installed = %v", inst)
	}
	// the code again, with the key read back from the server
	again := owner.must("GET", "/api/apps/"+app.ID+"/relay-code", nil, 200)
	if again["code"] != "rift1:"+host+":29870:Relay_key_0123456789abcd" || !fh.saw("app.secret") {
		t.Errorf("code again = %v", again)
	}
	// a second relay takes the next port
	out = owner.must("POST", "/api/apps", map[string]any{"name": "riftline-relay"}, 200)
	if res := waitJob(t, owner, out["job"].(string))["result"].(map[string]any); res["public"] != "29871/udp" {
		t.Errorf("second relay = %v", res)
	}
	// a relay installed by Project OWN 0.15.0, as game-route-relay, is a Riftline relay
	var oldID string
	s.store.Update(func(st *store.State) error { st.Apps[1].Name = "game-route-relay"; oldID = st.Apps[1].ID; return nil })
	for _, a := range owner.must("GET", "/api/apps", nil, 200)["installed"].([]any) {
		if a := a.(map[string]any); a["id"] == oldID && (a["name"] != "riftline-relay" || a["title"] != "Riftline relay" || a["relay"] != true) {
			t.Errorf("old relay listed as %v", a)
		}
	}
	if c := owner.must("GET", "/api/apps/"+oldID+"/relay-code", nil, 200); !strings.HasPrefix(c["code"].(string), "rift1:") {
		t.Errorf("old relay's code = %v", c)
	}
	// other apps have no code to show
	mc := owner.must("POST", "/api/apps", map[string]any{"name": "minecraft-bedrock", "eula": true}, 200)
	waitJob(t, owner, mc["job"].(string))
	var mcID string
	s.store.View(func(st *store.State) { mcID = st.Apps[len(st.Apps)-1].ID })
	owner.must("GET", "/api/apps/"+mcID+"/relay-code", nil, 400)
}

func TestLinuxGSMGame(t *testing.T) {
	s, fh, _, owner := setup(t)
	s.store.Update(func(st *store.State) error { st.Settings.SetupDone = true; return nil })
	// the server in these tests has 1 GB; games want 2
	owner.must("POST", "/api/apps", map[string]any{"name": "game-server", "options": map[string]string{"game": "vh"}}, 409)
	out := owner.must("POST", "/api/apps", map[string]any{"name": "game-server", "options": map[string]string{"game": "vh"}, "anyway": true}, 200)
	res := waitJob(t, owner, out["job"].(string))["result"].(map[string]any)
	if fmt.Sprint(res["ports"]) != "[2456/udp 2457/udp]" || res["public"] != "2456/udp" || !fh.saw("app.ports") {
		t.Fatalf("result = %v", res)
	}
	var app store.App
	s.store.View(func(st *store.State) { app = *st.Apps[0] })
	if app.Port != 0 || app.Public != "2456/udp" || fmt.Sprint(app.MorePorts) != "[2457/udp]" || app.Options["game"] != "vh" {
		t.Fatalf("app = %+v", app)
	}
	rules := s.firewallRules(context.Background(), false)
	if !slices.Contains(rules.Ports, "2456/udp") || !slices.Contains(rules.Ports, "2457/udp") {
		t.Errorf("the firewall doesn't open the game's ports: %v", rules.Ports)
	}
	inst := owner.must("GET", "/api/apps", nil, 200)["installed"].([]any)[0].(map[string]any)
	if inst["title"] != "Valheim (LinuxGSM)" || fmt.Sprint(inst["ports"]) != "[2456/udp 2457/udp]" || inst["console"] != true {
		t.Errorf("installed = %v", inst)
	}
	// one of each game: its ports are its own
	owner.must("POST", "/api/apps", map[string]any{"name": "game-server", "options": map[string]string{"game": "vh"}, "anyway": true}, 409)
	owner.must("POST", "/api/apps", map[string]any{"name": "game-server", "options": map[string]string{"game": "nope"}, "anyway": true}, 400)
	out = owner.must("POST", "/api/apps", map[string]any{"name": "game-server", "options": map[string]string{"game": "pw"}, "anyway": true}, 200)
	waitJob(t, owner, out["job"].(string))
	owner.must("POST", "/api/apps/"+app.ID+"/command", map[string]string{"command": "save"}, 200)
	rm := owner.must("DELETE", "/api/apps/"+app.ID+"?deleteData=1", nil, 200)
	waitJob(t, owner, rm["job"].(string))
	if rules := s.firewallRules(context.Background(), false); slices.Contains(rules.Ports, "2457/udp") && len(rules.Ports) > 0 {
		// pw (the fake helper reports the same ports) still holds them
		var still bool
		s.store.View(func(st *store.State) { still = len(st.Apps) == 1 })
		if !still {
			t.Error("the game's ports stay open after removing it")
		}
	}
}

func TestCustomApp(t *testing.T) {
	s, fh, _, owner := setup(t)
	spec := map[string]any{"title": "My notes", "compose": "services:\n  web:\n    image: nginx:1.27\n", "service": "web", "port": 80}
	// its own checks first: a service name and a port it can serve
	bad := map[string]any{"title": "My notes", "compose": "x", "service": "Web App", "port": 80}
	owner.must("POST", "/api/apps", map[string]any{"name": "custom", "domain": "notes.example.com", "custom": bad}, 400)
	owner.must("POST", "/api/apps", map[string]any{"name": "custom", "domain": "notes.example.com"}, 400)
	out := owner.must("POST", "/api/apps", map[string]any{"name": "custom", "domain": "notes.example.com", "custom": spec}, 200)
	res := waitJob(t, owner, out["job"].(string))["result"].(map[string]any)
	if res["url"] != "https://notes.example.com" || !fh.saw("app.install") {
		t.Fatalf("result = %v", res)
	}
	var app store.App
	s.store.View(func(st *store.State) { app = *st.Apps[0] })
	if app.Name != "custom" || app.Custom == nil || app.Custom.Title != "My notes" || app.Custom.Service != "web" || app.SiteID == "" {
		t.Fatalf("app = %+v", app)
	}
	inst := owner.must("GET", "/api/apps", nil, 200)["installed"].([]any)[0].(map[string]any)
	if inst["title"] != "My notes" || inst["domain"] != "notes.example.com" {
		t.Errorf("installed = %v", inst)
	}
	up := owner.must("POST", "/api/apps/"+app.ID+"/update", nil, 200)
	waitJob(t, owner, up["job"].(string))
	if !fh.saw("app.update") {
		t.Error("your own app can't pull newer images")
	}
	// it travels in the recovery kit with its compose file
	var kit []kitApp
	s.store.View(func(st *store.State) { kit = kitApps(st, map[string]string{app.ID: "k"}) })
	if len(kit) != 1 || kit[0].Custom == nil || kit[0].Custom.Compose == "" {
		t.Errorf("kit = %+v", kit)
	}
}

func TestCommunityApps(t *testing.T) {
	s, _, _, owner := setup(t)
	idx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"apps": [
			{"name": "it-tools", "title": "IT Tools", "description": "Handy tools", "category": "Tools", "homepage": "https://it-tools.tech", "service": "it-tools", "port": 80, "compose": "services:\n  it-tools:\n    image: corentinth/it-tools:2024.10.22-7ca5933\n"},
			{"name": "Bad Name", "title": "x", "service": "web", "port": 80, "compose": "x"},
			{"name": "no-port", "title": "No port", "service": "web", "port": 0, "compose": "x"},
			{"name": "js", "title": "Bad link", "homepage": "javascript:alert(1)", "service": "web", "port": 80, "compose": "x"}
		]}`))
	}))
	defer idx.Close()
	s.cfg.CommunityIndex = idx.URL
	out := owner.must("GET", "/api/apps/community", nil, 200)
	list := out["apps"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["name"] != "it-tools" {
		t.Fatalf("community = %v", out)
	}
	s.community.apps = nil
	s.cfg.CommunityIndex = idx.URL + "/nothing-here"
	idx.Close()
	owner.must("GET", "/api/apps/community", nil, 502)
}

func TestRuntimesAndWorkers(t *testing.T) {
	s, fh, _, owner := setup(t)
	kinds := owner.must("GET", "/api/runtimes", nil, 200)["kinds"].([]any)
	if len(kinds) != 8 {
		t.Fatalf("kinds = %v", kinds)
	}
	// a Discord bot: Bun, no website
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "mybot", "kind": "bun", "worker": true}, 200)
	waitJob(t, owner, out["job"].(string))
	var bot store.Site
	s.store.View(func(st *store.State) { bot = *st.SiteByID(out["siteId"].(string)) })
	if bot.Domain != "mybot.worker" || !bot.Worker || !strings.HasPrefix(bot.Runtime, "bun@") || bot.Start != "bun run start" || bot.ProxyPort == 0 {
		t.Fatalf("bot = %+v", bot)
	}
	if cfg := s.olsConfig(s.liveSites()); len(cfg.Sites) == 0 {
		t.Error("no sites in the web server's config")
	}
	// a Node.js 22 site; then Node.js 24
	out = owner.must("POST", "/api/sites", map[string]any{"domain": "api.example.com", "kind": "node", "runtime": "node@22"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	app := owner.must("GET", "/api/sites/"+id+"/app", nil, 200)
	if app["runtime"] != "node@22" || len(app["lines"].([]any)) < 2 {
		t.Errorf("app = %v", app)
	}
	up := owner.must("PUT", "/api/sites/"+id+"/app", map[string]any{"start": "npm start", "runtime": "node@24"}, 200)
	waitJob(t, owner, up["job"].(string))
	var site store.Site
	s.store.View(func(st *store.State) { site = *st.SiteByID(id) })
	if site.Runtime != "node@24" || !fh.saw("runtime.apply") {
		t.Errorf("site = %+v", site)
	}
	owner.must("PUT", "/api/sites/"+id+"/app", map[string]any{"start": "npm start", "runtime": "python@3.13"}, 400)
	owner.must("POST", "/api/sites", map[string]any{"domain": "x.example.com", "kind": "php", "worker": true}, 400)
	owner.must("POST", "/api/sites", map[string]any{"domain": "y.example.com", "kind": "node", "runtime": "node@1"}, 400)
	// workers never get DNS or certificate nags
	if !isLocalOnly("mybot.worker") {
		t.Error("a worker counts as having a website")
	}
}

func TestPHPApps(t *testing.T) {
	s, fh, _, owner := setup(t)
	list := owner.must("GET", "/api/phpapps", nil, 200)["apps"].([]any)
	if len(list) < 5 {
		t.Fatalf("apps = %v", list)
	}
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "blog.example.com", "kind": "php", "phpVersion": "8.4"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	owner.must("POST", "/api/sites/"+id+"/phpapp", map[string]any{"app": "nope"}, 400)
	r := owner.must("POST", "/api/sites/"+id+"/phpapp", map[string]any{"app": "wordpress", "title": "My blog", "email": "me@example.com"}, 200)
	res := waitJob(t, owner, r["job"].(string))["result"].(map[string]any)
	login := res["login"].([]any)
	pw := login[1].(map[string]any)["value"].(string)
	if res["admin"] != "https://blog.example.com/wp-admin/" || len(pw) < 24 || !fh.saw("db.create") || !fh.saw("phpapp.install") {
		t.Fatalf("result = %v", res)
	}
	var site store.Site
	var dbs int
	s.store.View(func(st *store.State) {
		site = *st.SiteByID(id)
		for _, d := range st.Databases {
			if d.SiteID == id {
				dbs++
			}
		}
	})
	if !strings.HasPrefix(site.PHPApp, "WordPress ") || dbs != 1 {
		t.Errorf("site = %+v, %d databases", site, dbs)
	}
	// the version is the one that was installed, not the one the panel knew
	if site.PHPApp != "WordPress 7.1.2" || res["version"] != "7.1.2" {
		t.Errorf("it's saved as %q, and shown as %v", site.PHPApp, res["version"])
	}
	owner.must("POST", "/api/sites/"+id+"/phpapp", map[string]any{"app": "joomla"}, 409)
	// apps that finish in the browser get their database's details instead
	out = owner.must("POST", "/api/sites", map[string]any{"domain": "stats.example.com", "kind": "php", "phpVersion": "8.4"}, 200)
	waitJob(t, owner, out["job"].(string))
	r = owner.must("POST", "/api/sites/"+out["siteId"].(string)+"/phpapp", map[string]any{"app": "matomo"}, 200)
	res = waitJob(t, owner, r["job"].(string))["result"].(map[string]any)
	if db, ok := res["database"].(map[string]any); !ok || db["password"] == "" || res["login"] != nil {
		t.Errorf("matomo result = %v", res)
	}
	// only on PHP sites
	out = owner.must("POST", "/api/sites", map[string]any{"domain": "plain.example.com", "kind": "static"}, 200)
	waitJob(t, owner, out["job"].(string))
	owner.must("POST", "/api/sites/"+out["siteId"].(string)+"/phpapp", map[string]any{"app": "wordpress"}, 400)
}

func TestRelayCodeHost(t *testing.T) {
	for host, want := range map[string]string{"203.0.113.7:8443": "203.0.113.7", "panel.example.com": "panel.example.com", "[2001:db8::1]:8443": "2001:db8::1"} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		if got := requestHost(r); got != want {
			t.Errorf("requestHost(%q) = %q", host, got)
		}
	}
	if code, problem := relayCode("2001:db8::1", 29870, "Relay_key_0123456789abcd"); code != "" || problem == "" {
		t.Error("a code with an IPv6 address, which Riftline can't read")
	}
}

func TestDefaultHeap(t *testing.T) {
	for _, c := range []struct{ total, want int }{{1967, 1024}, {3910, 1280}, {7900, 3328}, {16000, 7424}, {64000, 8192}} {
		if got := defaultHeap(c.total, 1024); got != c.want {
			t.Errorf("defaultHeap(%d) = %d, want %d", c.total, got, c.want)
		}
	}
}

func TestAppBackups(t *testing.T) {
	s, fh, _, owner := setup(t)
	vw := owner.must("POST", "/api/apps", map[string]any{"name": "vaultwarden", "domain": "vault.example.com"}, 200)
	waitJob(t, owner, vw["job"].(string))
	game := owner.must("POST", "/api/apps", map[string]any{"name": "minecraft-bedrock", "eula": true}, 200)
	waitJob(t, owner, game["job"].(string))
	vid, gid := vw["appId"].(string), game["appId"].(string)
	plan := func(id string) (pl store.BackupPlan) {
		s.store.View(func(st *store.State) {
			if p := st.PlanFor(id); p != nil {
				pl = *p
			}
		})
		return
	}
	// a web app's backups start off (they'd share the disk); a game's world is backed up daily
	if plan(vid).Schedule != "off" || plan(gid).Schedule != "daily" {
		t.Fatalf("plans: %+v / %+v", plan(vid), plan(gid))
	}
	if b := owner.must("GET", "/api/apps/"+vid+"/backups", nil, 200); b["plan"].(map[string]any)["schedule"] != "off" {
		t.Errorf("backups = %v", b)
	}
	waitJob(t, owner, owner.must("POST", "/api/apps/"+vid+"/backups", nil, 200)["job"].(string))
	if !fh.saw("appbackup.run") || !fh.saw("appbackup.forget") || plan(vid).LastOK == nil {
		t.Error("backing up didn't run, clean up, or record it")
	}
	owner.must("PUT", "/api/apps/"+vid+"/backup-plan", map[string]any{"schedule": "monthly", "keepLast": 5}, 400)
	owner.must("PUT", "/api/apps/"+vid+"/backup-plan", map[string]any{"schedule": "daily", "keepLast": 5}, 200)
	if plan(vid).Schedule != "daily" || plan(vid).KeepLast != 5 {
		t.Errorf("plan = %+v", plan(vid))
	}
	waitJob(t, owner, owner.must("POST", "/api/apps/"+vid+"/restore", map[string]string{"snapshot": "0123456789abcdef"}, 200)["job"].(string))
	if !fh.saw("appbackup.restore") {
		t.Error("restore never reached the helper")
	}
	// a new game's first backup waits a day: a backup stops it for a moment,
	// and it's still settling into its first start
	before := fh.count("appbackup.run")
	s.runDueAppBackups(context.Background())
	if fh.count("appbackup.run") != before {
		t.Error("a game was backed up straight after it was installed")
	}
	// a day later, the scheduler backs it up
	s.store.Update(func(st *store.State) error {
		old := time.Now().Add(-25 * time.Hour)
		st.PlanFor(gid).LastRun = &old
		return nil
	})
	s.runDueAppBackups(context.Background())
	if fh.count("appbackup.run") != before+1 {
		t.Errorf("scheduled app backups: %d new", fh.count("appbackup.run")-before)
	}
	s.runDueAppBackups(context.Background())
	if fh.count("appbackup.run") != before+1 {
		t.Error("an app was backed up twice in a row")
	}
	// the recovery kit lists both apps with their keys
	fh.mu.Lock()
	fh.keys = map[string]string{vid: "k3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3y", gid: "k3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk4y"}
	fh.mu.Unlock()
	kit := owner.must("GET", "/api/backups/kit", nil, 200)
	ka := kit["apps"].([]any)
	if len(ka) != 2 {
		t.Fatalf("kit apps = %v", ka)
	}
	for _, x := range ka {
		m := x.(map[string]any)
		if m["key"] == "" || (m["name"] == "vaultwarden" && m["domain"] != "vault.example.com") || (m["name"] == "minecraft-bedrock" && m["options"] == nil) {
			t.Errorf("kit app %v", m)
		}
	}
	// bringing an app back from a kit (as on a new server)
	s.store.Update(func(st *store.State) error { st.Settings.Offsite = &store.Offsite{Kind: "s3", Bucket: "b"}; return nil })
	lost := map[string]any{"id": "lostapp12345", "name": "vaultwarden", "domain": "vault2.example.com", "key": "k3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk5y"}
	owner.must("POST", "/api/backups/recover", map[string]any{"kit": map[string]any{"kind": kitKind, "version": 1, "apps": []any{map[string]any{"id": vid, "name": "vaultwarden", "domain": "vault.example.com", "key": "x"}}}, "sites": []string{vid}}, 409)
	rj := owner.must("POST", "/api/backups/recover", map[string]any{"kit": map[string]any{"kind": kitKind, "version": 1, "apps": []any{lost}}, "sites": []string{"lostapp12345"}}, 200)
	waitJob(t, owner, rj["job"].(string))
	s.store.View(func(st *store.State) {
		var rec *store.App
		for _, a := range st.Apps {
			if a.ID == "lostapp12345" {
				rec = a
			}
		}
		if rec == nil || rec.Port < 20000 || rec.Port >= 30000 {
			t.Fatalf("recovered app = %+v", rec)
		}
		if site := st.SiteByID(rec.SiteID); site == nil || site.Domain != "vault2.example.com" || site.AppID != rec.ID {
			t.Errorf("its site = %+v", site)
		}
	})
	if !fh.saw("appbackup.recover") {
		t.Error("the app's backup was never restored")
	}
}

func TestCPanelImport(t *testing.T) {
	s, fh, ts, owner := setup(t)
	upload := func(c *client, body string) (int, map[string]any) {
		req, _ := http.NewRequest("POST", ts.URL+"/api/import/cpanel", strings.NewReader(body))
		req.Header.Set(csrfHeader, c.csrf)
		resp, err := c.hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	code, up := upload(owner, "pretend this is a .tar.gz")
	if code != 200 || up["id"] == nil {
		t.Fatalf("upload: %d %v", code, up)
	}
	id := up["id"].(string)
	if b, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "uploads", id+".tar.gz")); err != nil || string(b) != "pretend this is a .tar.gz" {
		t.Fatalf("saved upload: %q %v", b, err)
	}
	owner.must("POST", "/api/import/cpanel/"+id+"/run", map[string]any{"domains": []string{"acme.example.com"}}, 409) // not looked at yet
	plan := waitJob(t, owner, owner.must("POST", "/api/import/cpanel/"+id+"/inspect", nil, 200)["job"].(string))["result"].(map[string]any)
	doms := plan["domains"].([]any)
	if len(doms) != 2 || doms[0].(map[string]any)["php"] != "8.1" || doms[1].(map[string]any)["php"] != pkgs.DefaultPHP {
		t.Fatalf("plan domains %v (an old PHP 5.6 site gets the default)", doms)
	}
	if plan["mailInstalled"] != true {
		t.Errorf("the plan should say email is installed: %v", plan["mailInstalled"])
	}
	j := waitJob(t, owner, owner.must("POST", "/api/import/cpanel/"+id+"/run", map[string]any{"domains": []string{"acme.example.com"}, "databases": []string{"acme_wp"}, "mail": true}, 200)["job"].(string))
	// email: the imported domain's accounts come with their hashes from the
	// backup (or a new password), and its forwarders; the other domain's don't
	mailRes := fmt.Sprint(j["result"].(map[string]any)["mail"])
	fh.mu.Lock()
	mc := fh.mailCfg
	fh.mu.Unlock()
	if len(mc.Domains) != 1 || len(mc.Mailboxes) != 2 || len(mc.Aliases) != 1 || strings.Contains(mailRes, "x@old.example.com") {
		t.Errorf("imported email: %+v (result %s)", mc, mailRes)
	}
	for _, m := range mc.Mailboxes {
		if m.Address == "info@acme.example.com" && (!strings.HasPrefix(m.Hash, "{SHA512-CRYPT}$6$") || m.QuotaMB != 250) {
			t.Errorf("info should keep its old password and size limit: %+v", m)
		}
		if m.Address == "old@acme.example.com" && !strings.HasPrefix(m.Hash, "{BLF-CRYPT}") {
			t.Errorf("old should get a new password: %+v", m)
		}
	}
	if !strings.Contains(mailRes, "password:") || !fh.saw("cpanel.mail") {
		t.Errorf("the new password should be shown once, and the mail copied: %s", mailRes)
	}
	if j["status"] != "done" {
		t.Fatalf("import: %v", j)
	}
	var site *store.Site
	var db *store.Database
	s.store.View(func(st *store.State) {
		if x := st.SiteByDomain("acme.example.com"); x != nil {
			c := *x
			site = &c
		}
		if x := st.DatabaseByName("acme_wp"); x != nil {
			c := *x
			db = &c
		}
	})
	if site == nil || site.PHPVersion != "8.1" || site.Kind != "php" || len(site.Aliases) != 1 {
		t.Fatalf("site = %+v", site)
	}
	if db == nil || db.SiteID != site.ID || db.User != "acme_wp" {
		t.Errorf("the database should belong to the site whose wp-config.php names it: %+v", db)
	}
	if !fh.saw("cpanel.files") || !fh.saw("cpanel.db") || !fh.saw("cpanel.cleanup") {
		t.Error("files, database or clean-up never reached the helper")
	}
	// only owners
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member"}, 200)
	mem := newClient(t, ts.URL)
	lo := mem.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)
	mem.csrf = lo["csrf"].(string)
	if code, _ := upload(mem, "x"); code != 403 {
		t.Errorf("a member could upload a backup: %d", code)
	}
	// the upload isn't wrapped like other changes, so check the CSRF token
	// is still needed
	csrf := owner.csrf
	owner.csrf = ""
	if code, _ := upload(owner, "x"); code != 403 {
		t.Errorf("an upload without the CSRF token was taken: %d", code)
	}
	owner.csrf = csrf
}

func TestMCP(t *testing.T) {
	_, _, ts, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "a.example.com", "www": true, "kind": "php", "phpVersion": "8.4"}, 200)
	waitJob(t, owner, out["job"].(string))
	siteID := out["siteId"].(string)
	full := owner.must("POST", "/api/tokens", map[string]any{"name": "assistant"}, 200)["token"].(string)
	ro := owner.must("POST", "/api/tokens", map[string]any{"name": "looker", "readOnly": true}, 200)["token"].(string)

	rpc := func(token, msg string) (int, map[string]any) {
		t.Helper()
		req, _ := http.NewRequest("POST", ts.URL+"/api/mcp", strings.NewReader(msg))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out := map[string]any{}
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	call := func(token, name string, args map[string]any) (string, bool) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		code, out := rpc(token, string(b))
		res, ok := out["result"].(map[string]any)
		if code != 200 || !ok {
			t.Fatalf("%s: %d %v", name, code, out)
		}
		isErr, _ := res["isError"].(bool)
		return res["content"].([]any)[0].(map[string]any)["text"].(string), isErr
	}
	names := func(token string) map[string]bool {
		t.Helper()
		_, out := rpc(token, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
		got := map[string]bool{}
		for _, x := range out["result"].(map[string]any)["tools"].([]any) {
			tool := x.(map[string]any)
			if tool["inputSchema"].(map[string]any)["type"] != "object" {
				t.Errorf("%s: its input isn't an object", tool["name"])
			}
			got[tool["name"].(string)] = true
		}
		return got
	}

	code, out := rpc(full, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	res, _ := out["result"].(map[string]any)
	if code != 200 || res["protocolVersion"] != "2025-06-18" || res["serverInfo"].(map[string]any)["name"] != "project-own" || res["instructions"] == "" {
		t.Fatalf("initialize: %d %v", code, out)
	}
	if _, out := rpc(full, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`); out["result"].(map[string]any)["protocolVersion"] != mcpVersions[0] {
		t.Errorf("an unknown version should get the newest: %v", out)
	}
	if code, _ := rpc(full, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); code != 202 {
		t.Errorf("a notification got %d", code)
	}
	if _, out := rpc(full, `{"jsonrpc":"2.0","id":2,"method":"resources/list"}`); out["error"].(map[string]any)["code"] != float64(rpcNoMethod) {
		t.Errorf("unknown method: %v", out)
	}
	if code, _ := rpc(full, `not json`); code != 400 {
		t.Errorf("not JSON got %d", code)
	}
	if code, _ := rpc("", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); code != 401 {
		t.Errorf("no token got %d", code)
	}
	// a browser session can't drive it, even with its CSRF token
	owner.must("POST", "/api/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}, 403)

	if n := names(full); !n["backup_site"] || !n["site_logs"] || !n["run_doctor"] || !n["site_usage"] {
		t.Errorf("full token's tools: %v", n)
	}
	if n := names(ro); n["backup_site"] || n["deploy_site"] || !n["site_logs"] || !n["check_email"] {
		t.Errorf("read-only token's tools: %v", n)
	}

	// sites are found by domain, however they're written
	if text, isErr := call(full, "get_site", map[string]any{"site": "https://www.A.example.com/"}); isErr || !strings.Contains(text, siteID) {
		t.Errorf("get_site: %v %s", isErr, text)
	}
	if text, isErr := call(ro, "site_logs", map[string]any{"site": "a.example.com", "log": "php"}); isErr || !strings.Contains(text, "undefined function wp()") {
		t.Errorf("site_logs: %v %s", isErr, text)
	}
	if text, isErr := call(full, "get_site", map[string]any{"site": "nope.example.com"}); !isErr || !strings.Contains(text, "no site") {
		t.Errorf("an unknown site: %v %s", isErr, text)
	}
	if _, out := rpc(full, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"rm_rf","arguments":{}}}`); out["error"] == nil {
		t.Error("an unknown tool was accepted")
	}
	if text, isErr := call(full, "job_status", map[string]any{"job": "../../sites"}); !isErr || !strings.Contains(text, "isn't a job ID") {
		t.Errorf("a made-up job ID: %v %s", isErr, text)
	}
	// deploys: the webhook secret stays with people; a rollback needs an
	// earlier release (the fake server has only one)
	d := owner.must("PUT", "/api/sites/"+siteID+"/deploy", map[string]any{"repo": "git@github.com:me/app.git", "branch": "main", "auto": true}, 200)
	if text, isErr := call(full, "deploy_status", map[string]any{"site": "a.example.com"}); isErr || !strings.Contains(text, "git@github.com:me/app.git") || strings.Contains(text, d["webhookSecret"].(string)) {
		t.Errorf("deploy_status: %v %s", isErr, text)
	}
	if text, isErr := call(full, "rollback_deploy", map[string]any{"site": "a.example.com"}); !isErr || !strings.Contains(text, "no earlier release") {
		t.Errorf("rollback with nothing to go back to: %v %s", isErr, text)
	}

	// changes: not with the read-only token, even asked for by name, nor
	// through the API itself
	if text, _ := call(ro, "backup_site", map[string]any{"site": "a.example.com"}); !strings.Contains(text, "can look but not change") {
		t.Errorf("read-only backup_site: %s", text)
	}
	looker := newClient(t, ts.URL)
	looker.auth = ro
	looker.must("GET", "/api/sites/"+siteID, nil, 200)
	looker.must("POST", "/api/sites/"+siteID+"/backups", nil, 403)
	if text, isErr := call(full, "backup_site", map[string]any{"site": "a.example.com"}); isErr || !strings.Contains(text, `"status":"done"`) {
		t.Errorf("backup_site: %v %s", isErr, text)
	}
	marked := false
	for _, e := range owner.must("GET", "/api/audit", nil, 200)["list"].([]any) {
		m := e.(map[string]any)
		if m["action"] == "backup.run" && m["via"] == "token:assistant via MCP" {
			marked = true
		}
	}
	if !marked {
		t.Error("the backup isn't in the activity log as made through MCP")
	}

	// a member's token sees only their sites, and no admin tools
	owner.must("POST", "/api/users", map[string]any{"username": "dev", "password": "dev password 1234", "role": "member"}, 200)
	dev := newClient(t, ts.URL)
	lo := dev.must("POST", "/api/login", map[string]string{"username": "dev", "password": "dev password 1234"}, 200)
	dev.csrf = lo["csrf"].(string)
	devTok := dev.must("POST", "/api/tokens", map[string]any{"name": "dev assistant"}, 200)["token"].(string)
	if n := names(devTok); n["run_doctor"] || n["site_usage"] || n["recent_activity"] || !n["list_sites"] {
		t.Errorf("member's tools: %v", n)
	}
	if text, isErr := call(devTok, "get_site", map[string]any{"site": "a.example.com"}); !isErr || strings.Contains(text, siteID) {
		t.Errorf("a member reached a site they weren't given: %s", text)
	}

	_, out = rpc(full, `{"jsonrpc":"2.0","id":5,"method":"prompts/get","params":{"name":"troubleshoot_site","arguments":{"site":"a.example.com","problem":"error 500"}}}`)
	if msg := fmt.Sprint(out["result"]); !strings.Contains(msg, "a.example.com") || !strings.Contains(msg, "error 500") {
		t.Errorf("prompt: %v", out)
	}
}

func TestMail(t *testing.T) {
	s, fh, ts, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "shop.example.com", "kind": "php", "phpVersion": "8.4"}, 200)
	waitJob(t, owner, out["job"].(string))
	siteID := out["siteId"].(string)
	lastCfg := func() mail.Config {
		fh.mu.Lock()
		defer fh.mu.Unlock()
		return fh.mailCfg
	}

	en := owner.must("POST", "/api/mail/domains", map[string]any{"siteId": siteID}, 200)
	if recs := en["records"].([]any); len(recs) != 4 || !strings.Contains(fmt.Sprint(recs[2]), "p=MIIBIjAN") {
		t.Errorf("DNS records: %v", en["records"])
	}
	owner.must("POST", "/api/mail/domains", map[string]any{"siteId": siteID}, 409)
	if c := lastCfg(); len(c.Domains) != 1 || c.Hostname != "shop.example.com" {
		t.Errorf("mail settings after turning it on: %+v", c)
	}

	// a mailbox with a made password, shown once: only its hash is kept
	mb := owner.must("POST", "/api/mail/mailboxes", map[string]any{"address": "Alice@Shop.example.com", "quotaMb": 1024}, 200)
	pw, _ := mb["password"].(string)
	if mb["address"] != "alice@shop.example.com" || len(pw) < 16 {
		t.Fatalf("mailbox: %v", mb)
	}
	c := lastCfg()
	if len(c.Mailboxes) != 1 || c.Mailboxes[0].QuotaMB != 1024 ||
		bcrypt.CompareHashAndPassword([]byte(strings.TrimPrefix(c.Mailboxes[0].Hash, "{BLF-CRYPT}")), []byte(pw)) != nil {
		t.Errorf("the mail servers didn't get the mailbox with its password's hash: %+v", c.Mailboxes)
	}
	if b, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, "state.json")); bytes.Contains(b, []byte(pw)) {
		t.Error("the mailbox password is in the panel's state")
	}
	owner.must("POST", "/api/mail/mailboxes", map[string]any{"address": "bob@shop.example.com", "password": "short"}, 400)
	owner.must("POST", "/api/mail/mailboxes", map[string]any{"address": "bob@other.example.com"}, 404)
	owner.must("POST", "/api/mail/mailboxes", map[string]any{"address": "bob@shop.example.com", "password": "bob's own password 1"}, 200)

	// forwards, which can't take an address that's a mailbox
	owner.must("POST", "/api/mail/aliases", map[string]any{"address": "info@shop.example.com", "to": []string{"alice@shop.example.com", "boss@gmail.com"}}, 200)
	owner.must("POST", "/api/mail/aliases", map[string]any{"address": "alice@shop.example.com", "to": []string{"x@gmail.com"}}, 409)
	owner.must("POST", "/api/mail/aliases", map[string]any{"address": "loop@shop.example.com", "to": []string{"loop@shop.example.com"}}, 400)
	if c := lastCfg(); len(c.Aliases) != 1 || len(c.Aliases[0].To) != 2 {
		t.Errorf("forwards: %+v", c.Aliases)
	}

	// when the mail servers refuse a change, the panel doesn't keep it
	fh.mu.Lock()
	fh.mailFail = true
	fh.mu.Unlock()
	owner.must("POST", "/api/mail/mailboxes", map[string]any{"address": "carol@shop.example.com"}, 400)
	ov := owner.must("GET", "/api/mail", nil, 200)
	dom := ov["domains"].([]any)[0].(map[string]any)
	if n := len(dom["mailboxes"].([]any)); n != 2 || strings.Contains(fmt.Sprint(dom), "carol") {
		t.Errorf("a refused mailbox was kept: %v", dom["mailboxes"])
	}
	if c := lastCfg(); len(c.Mailboxes) != 2 {
		t.Errorf("the settings weren't put back: %+v", c.Mailboxes)
	}
	if !strings.Contains(fmt.Sprint(dom["mailboxes"]), "usedMb:12") || strings.Contains(fmt.Sprint(ov), "BLF-CRYPT") {
		t.Errorf("overview: %v", dom)
	}

	np := owner.must("PATCH", "/api/mail/mailboxes/alice@shop.example.com", map[string]any{"newPassword": true}, 200)
	if p2, _ := np["password"].(string); len(p2) < 16 || p2 == pw {
		t.Errorf("new password: %v", np)
	}
	owner.must("PATCH", "/api/mail/mailboxes/alice@shop.example.com", map[string]any{"quotaMb": 2048}, 200)
	if c := lastCfg(); c.Mailboxes[0].QuotaMB != 2048 && c.Mailboxes[1].QuotaMB != 2048 {
		t.Errorf("size limit: %+v", c.Mailboxes)
	}

	// a site with email can't be deleted
	owner.must("DELETE", "/api/sites/"+siteID, nil, 409)

	// someone who can only view the site sees its email but can't change it
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member",
		"sites": map[string]string{siteID: "view"}}, 200)
	mem := newClient(t, ts.URL)
	lo := mem.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)
	mem.csrf = lo["csrf"].(string)
	mv := mem.must("GET", "/api/mail", nil, 200)["domains"].([]any)
	if len(mv) != 1 || mv[0].(map[string]any)["manage"] != false {
		t.Errorf("viewer's email: %v", mv)
	}
	mem.must("POST", "/api/mail/mailboxes", map[string]any{"address": "eve@shop.example.com"}, 403)
	mem.must("DELETE", "/api/mail/domains/shop.example.com", nil, 403)
	mem.must("GET", "/api/mail/log", nil, 403)

	// turning email off takes its mailboxes and forwards with it
	owner.must("DELETE", "/api/mail/domains/shop.example.com?deleteMail=1", nil, 200)
	if c := lastCfg(); len(c.Domains)+len(c.Mailboxes)+len(c.Aliases) != 0 || !fh.saw("mail.forget") {
		t.Errorf("after turning email off: %+v", c)
	}
	owner.must("DELETE", "/api/sites/"+siteID, nil, 200)
	actions := fmt.Sprint(owner.must("GET", "/api/audit", nil, 200)["list"])
	for _, want := range []string{"mail.domain.enable", "mail.mailbox.add", "mail.alias.add", "mail.mailbox.change", "mail.domain.disable"} {
		if !strings.Contains(actions, want) {
			t.Errorf("%s isn't in the activity log", want)
		}
	}
}

func TestDesktop(t *testing.T) {
	dir := t.TempDir()
	s, err := New(Config{DataDir: dir, Listen: "127.0.0.1:8443", Helper: &fakeHelper{}, Version: "test", Desktop: true})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	// `sudo own desktop-link`: the root command line
	link := func(body string) (int, map[string]any) {
		req := httptest.NewRequest("POST", "/api/desktop/link", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.WithValue(req.Context(), keyCLI, true))
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		out := map[string]any{}
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	c := newClient(t, ts.URL)
	if st := c.must("GET", "/api/setup/status", nil, 200); st["desktop"] != true || st["hasOwner"] != false {
		t.Fatalf("status: %v", st)
	}
	c.must("POST", "/api/desktop/link", map[string]string{}, 401) // a browser can't ask for one
	code, out := link(`{"name":"Zaim"}`)
	url, _ := out["url"].(string)
	if code != 200 || !strings.HasPrefix(url, "http://localhost:8443/#/link/") || out["created"] != true {
		t.Fatalf("link: %d %v", code, out)
	}
	token := strings.TrimPrefix(url, "http://localhost:8443/#/link/")
	c.must("POST", "/api/login/link", map[string]string{"token": "not-it"}, 403)
	r := c.must("POST", "/api/login/link", map[string]string{"token": token}, 200)
	c.csrf = r["csrf"].(string)
	me := c.must("GET", "/api/me", nil, 200)
	if me["username"] != "zaim" || me["role"] != "owner" || me["needTotpSetup"] != false || me["desktop"] != true {
		t.Fatalf("me: %v", me)
	}
	newClient(t, ts.URL).must("POST", "/api/login/link", map[string]string{"token": token}, 403) // once only
	if _, out := link(`{}`); out["created"] != false {
		t.Fatal("a second link made a second owner")
	}
	if checks := c.must("GET", "/api/doctor", nil, 200); strings.Contains(fmt.Sprint(checks), "two-factor") {
		t.Fatal("Doctor asks for two-factor sign-in on a desktop")
	}
	// A Riftline relay on the player's own PC would gain nothing.
	c.must("POST", "/api/apps", map[string]any{"name": "riftline-relay"}, 409)
	for _, a := range c.must("GET", "/api/apps", nil, 200)["catalog"].([]any) {
		if a := a.(map[string]any); a["name"] == "riftline-relay" && a["blocked"] == nil {
			t.Error("the catalogue offers a relay on the desktop")
		}
	}

	// On a server, none of it exists.
	_, _, _, owner := setup(t)
	owner.must("POST", "/api/login/link", map[string]string{"token": token}, 404)
}

func TestOptimize(t *testing.T) {
	s, fh, _, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "blog.example.com", "kind": "php", "phpVersion": "8.4"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	site := func() store.Site {
		var x store.Site
		s.store.View(func(st *store.State) { x = *st.SiteByID(id) })
		return x
	}
	optimized := func() []string {
		fh.mu.Lock()
		defer fh.mu.Unlock()
		return append([]string(nil), fh.optimized...)
	}
	card := owner.must("GET", "/api/sites/"+id+"/optimize", nil, 200)
	items := card["items"].([]any)
	first := items[0].(map[string]any)
	if card["app"] != "wordpress" || len(items) < 8 || first["title"] == "" || first["why"] == "" || first["recommended"] != true {
		t.Fatalf("card = %v", card)
	}
	run := func(body map[string]any) {
		t.Helper()
		waitJob(t, owner, owner.must("POST", "/api/sites/"+id+"/optimize", body, 200)["job"].(string))
	}
	// XML-RPC is the web server's: the site's setting, applied
	run(map[string]any{"item": "wp-xmlrpc", "on": true})
	if !site().BlockXMLRPC || slices.Contains(optimized(), "wp-xmlrpc:true") {
		t.Error("XML-RPC is blocked at the web server, without the helper changing WordPress")
	}
	// background jobs are both: the timer (the site's Cron) and WordPress's own setting
	run(map[string]any{"item": "wp-cron", "on": true})
	if site().Cron != "wordpress" || !slices.Contains(optimized(), "wp-cron:true") {
		t.Errorf("cron on: %q %v", site().Cron, optimized())
	}
	run(map[string]any{"item": "wp-cron", "on": false})
	if site().Cron != "" || !slices.Contains(optimized(), "wp-cron:false") {
		t.Errorf("cron off: %q %v", site().Cron, optimized())
	}
	// Apply recommended: the recommended switches that are off, and the
	// recommended actions; never the ones with a trade-off
	before := len(optimized())
	run(map[string]any{"recommended": true})
	got := optimized()[before:]
	for _, want := range []string{"wp-cache:true", "wp-cron:true", "wp-revisions:true", "wp-pingbacks:true", "wp-transients:true"} {
		if !slices.Contains(got, want) {
			t.Errorf("recommended didn't do %s: %v", want, got)
		}
	}
	for _, o := range got {
		if strings.HasPrefix(o, "wp-file-edit") || strings.HasPrefix(o, "wp-cleanup") {
			t.Errorf("recommended did %s (already on, or not recommended)", o)
		}
	}
	if x := site(); x.KeepWarm || x.Cron != "wordpress" {
		t.Errorf("after recommended: %+v", x.Tune)
	}
	// the clean-up deletes for good, so the site is backed up first
	bk := fh.count("backup.run")
	run(map[string]any{"item": "wp-cleanup"})
	if fh.count("backup.run") != bk+1 || !slices.Contains(optimized(), "wp-cleanup:true") {
		t.Error("the clean-up ran without a backup first")
	}
	// a measurement isn't a setting; unknown items, and sites that aren't PHP, are refused
	r := owner.must("POST", "/api/sites/"+id+"/optimize", map[string]any{"item": "wp-autoload", "on": true}, 200)
	for i := 0; i < 200; i++ {
		if j := owner.must("GET", "/api/jobs/"+r["job"].(string), nil, 200); j["status"] != "running" {
			if j["status"] == "done" {
				t.Error("a measurement was turned on")
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	owner.must("POST", "/api/sites/"+id+"/optimize", map[string]any{"item": "nope"}, 400)
	st := owner.must("POST", "/api/sites", map[string]any{"domain": "static.example.com", "kind": "static"}, 200)
	waitJob(t, owner, st["job"].(string))
	owner.must("GET", "/api/sites/"+st["siteId"].(string)+"/optimize", nil, 400)
	// the recovery kit keeps a site's tuning, so its background jobs come back with it
	fh.mu.Lock()
	fh.keys = map[string]string{id: "k3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3y"}
	fh.mu.Unlock()
	kit := owner.must("GET", "/api/backups/kit", nil, 200)
	found := false
	for _, x := range kit["sites"].([]any) {
		ks := x.(map[string]any)
		if ks["domain"] == "blog.example.com" {
			tune, _ := ks["tune"].(map[string]any)
			found = tune["cron"] == "wordpress" && tune["blockXmlrpc"] == true
		}
	}
	if !found {
		t.Errorf("the kit lost the tuning: %v", kit["sites"])
	}
}

func TestBalancerBuilder(t *testing.T) {
	s, fh, _, owner := setup(t)
	probe := func(backends ...string) map[string]any {
		var bs []map[string]string
		for _, b := range backends {
			bs = append(bs, map[string]string{"address": b})
		}
		return owner.must("POST", "/api/balancers/probe", map[string]any{"backends": bs, "healthPath": "/", "domain": "www.example.com"}, 200)
	}
	// two good backends: ready, same page, nothing to warn about
	if r := probe("10.0.0.5:80", "10.0.0.6:80"); r["ready"] != true || r["same"] != true || r["advice"] != nil {
		t.Errorf("good backends: %v", r)
	}
	// one down: not ready, with what to do
	r := probe("10.0.0.5:80", "10.0.0.9:80")
	p := r["probes"].([]any)[1].(map[string]any)
	if r["ready"] != false || p["problem"] == "" || p["advice"] == "" {
		t.Errorf("a backend that is down: %v", r)
	}
	// a different app that keeps sessions: warned about both
	r = probe("10.0.0.5:80", "10.0.0.7:80")
	adv := fmt.Sprint(r["advice"])
	if r["same"] != false || !strings.Contains(adv, "same version") || !strings.Contains(adv, "PHPSESSID") {
		t.Errorf("different backends with sessions: %v", r)
	}
	// bad input is refused before anything is probed
	owner.must("POST", "/api/balancers/probe", map[string]any{"backends": []map[string]string{{"address": "10.0.0.5"}}}, 400)
	owner.must("POST", "/api/balancers/probe", map[string]any{"backends": []map[string]string{{"address": "127.0.0.1:8443"}}}, 400)

	// build it
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "www.example.com", "kind": "balancer",
		"backends": []map[string]string{{"address": "10.0.0.5:80"}, {"address": "https://10.0.0.6:443"}}, "healthPath": "/health"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	var site store.Site
	s.store.View(func(st *store.State) { site = *st.SiteByID(id) })
	if site.Kind != "balancer" || len(site.Backends) != 2 || site.HealthPath != "/health" || site.PHPVersion != "" {
		t.Fatalf("site = %+v", site)
	}
	var plan *store.BackupPlan
	s.store.View(func(st *store.State) { plan = st.PlanFor(id) })
	if plan == nil || plan.Schedule != "off" {
		t.Error("a balancer has no files to back up")
	}
	b := owner.must("GET", "/api/sites/"+id+"/balancer", nil, 200)
	if b["healthPath"] != "/health" || b["check"].(map[string]any)["ready"] != true {
		t.Errorf("balancer = %v", b)
	}
	// change its backends
	waitJob(t, owner, owner.must("PUT", "/api/sites/"+id+"/balancer", map[string]any{"backends": []map[string]string{{"address": "10.0.0.5:80"}, {"address": "10.0.0.9:80"}}}, 200)["job"].(string))
	s.store.View(func(st *store.State) { site = *st.SiteByID(id) })
	if len(site.Backends) != 2 || site.Backends[1].Address != "10.0.0.9:80" || site.HealthPath != "/" {
		t.Errorf("after the change: %+v", site.Backends)
	}
	owner.must("PUT", "/api/sites/"+id+"/balancer", map[string]any{"backends": []map[string]string{}}, 400)
	// Doctor notices the backend that is down, once the watch has looked
	s.lbWatch.last = time.Time{}
	s.watchBalancers(context.Background())
	found := false
	for _, c := range s.balancerChecks() {
		if strings.Contains(c.Title, "1 of 2 backends") && c.Fix != "" {
			found = true
		}
	}
	if !found {
		t.Errorf("Doctor: %v", s.balancerChecks())
	}
	// the proof runs; with no web server in this test nothing gets through,
	// and it says so instead of claiming success
	j := waitJob(t, owner, owner.must("POST", "/api/sites/"+id+"/balancer/check", nil, 200)["job"].(string))
	if res := j["result"].(map[string]any); res["ok"] != false || len(res["steps"].([]any)) < 3 {
		t.Errorf("proof = %v", res)
	}
	// only load balancers have one; and the kit keeps it
	php := owner.must("POST", "/api/sites", map[string]any{"domain": "shop.example.com", "kind": "php"}, 200)
	waitJob(t, owner, php["job"].(string))
	owner.must("GET", "/api/sites/"+php["siteId"].(string)+"/balancer", nil, 400)
	fh.mu.Lock()
	fh.keys = map[string]string{id: "k3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3y"}
	fh.mu.Unlock()
	kept := false
	for _, x := range owner.must("GET", "/api/backups/kit", nil, 200)["sites"].([]any) {
		if ks := x.(map[string]any); ks["domain"] == "www.example.com" {
			kept = len(ks["backends"].([]any)) == 2
		}
	}
	if !kept {
		t.Error("the recovery kit lost the backends")
	}
}

// An app that doesn't update itself, such as Venturi, is updated from its
// site's page.
func TestPHPAppUpdate(t *testing.T) {
	s, fh, ts, owner := setup(t)
	ids := map[string]string{}
	for _, d := range []string{"shop.example.com", "plain.example.com"} {
		out := owner.must("POST", "/api/sites", map[string]any{"domain": d, "kind": "php", "phpVersion": "8.4"}, 200)
		waitJob(t, owner, out["job"].(string))
		ids[d] = out["siteId"].(string)
	}
	shop, plain := ids["shop.example.com"], ids["plain.example.com"]
	app := func(id string) map[string]any {
		a, _ := owner.must("GET", "/api/sites/"+id+"/phpapp", nil, 200)["app"].(map[string]any)
		return a
	}
	if a := app(shop); a != nil {
		t.Fatalf("a site with no app that's updated here = %v", a)
	}
	set := func(v helper.PHPAppVersion) {
		fh.mu.Lock()
		fh.phpHere = map[string]helper.PHPAppVersion{shop: v}
		fh.mu.Unlock()
	}
	find := func() *Check {
		for _, c := range s.phpAppChecks(context.Background()) {
			if c.ID != "phpapp-"+shop {
				t.Errorf("Doctor also says %+v", c)
			}
			return &c
		}
		return nil
	}
	v := helper.PHPAppVersion{App: "venturi", Title: "Venturi", Version: "0.12.0", Newest: "0.12.0"}
	set(v)
	if a := app(shop); a == nil || a["version"] != "0.12.0" || a["newer"] != false || find() != nil {
		t.Errorf("up to date: %v, and Doctor says %v", a, find())
	}
	// a shop that was copied in, or updated by hand, gets its name right
	named := ""
	s.store.View(func(st *store.State) { named = st.SiteByID(shop).PHPApp })
	if named != "Venturi 0.12.0" || app(plain) != nil {
		t.Errorf("it's saved as %q, and the other site has %v", named, app(plain))
	}
	v.Version, v.Newer = "0.11.4", true
	set(v)
	if c := find(); c == nil || c.Level != "warn" || c.Title != "shop.example.com: Venturi 0.12.0 is out" || alertWorthy(*c, true) {
		t.Errorf("Doctor, with a newer one out: %+v", c)
	}
	v.Version, v.Unsafe, v.Why = "0.11.2", true, "Venturi 0.12.0 needs PHP 8.2 or newer"
	set(v)
	if c := find(); c == nil || c.Level != "bad" || !strings.Contains(c.Title, "Venturi 0.11.2, which has a known security problem") || c.Fix != v.Why+"." || !alertWorthy(*c, false) {
		t.Errorf("Doctor, with one that isn't safe: %+v", c)
	}

	up := owner.must("POST", "/api/sites/"+shop+"/phpapp/update", nil, 200)
	j := waitJob(t, owner, up["job"].(string))
	if res := j["result"].(map[string]any); res["version"] != "0.12.0" || res["from"] != "0.11.2" || !strings.Contains(j["log"].(string), "Installing Backups (restic) first") {
		t.Errorf("the update = %v", j)
	}
	var a struct {
		Site      struct{ ID string }
		Databases []string
	}
	json.Unmarshal(fh.args["phpapp.update"], &a)
	if a.Site.ID != shop {
		t.Errorf("the helper was asked to update %+v", a)
	}
	// without Backups there's no safety snapshot, so nothing is touched
	n := fh.times("phpapp.update")
	fh.mu.Lock()
	fh.fail = map[string]error{"pkg.install": errors.New("no route to the mirror")}
	fh.mu.Unlock()
	up = owner.must("POST", "/api/sites/"+shop+"/phpapp/update", nil, 200)
	if j := jobEnd(t, owner, up["job"].(string)); j["status"] == "done" || fh.times("phpapp.update") != n {
		t.Errorf("without Backups: %v", j)
	}

	out := owner.must("POST", "/api/sites", map[string]any{"domain": "old.example.com", "kind": "static"}, 200)
	waitJob(t, owner, out["job"].(string))
	owner.must("POST", "/api/sites/"+out["siteId"].(string)+"/phpapp/update", nil, 400)
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member", "sites": map[string]string{shop: "view"}}, 200)
	w := newClient(t, ts.URL)
	w.csrf = w.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)["csrf"].(string)
	w.must("GET", "/api/sites/"+shop+"/phpapp", nil, 403)
	w.must("POST", "/api/sites/"+shop+"/phpapp/update", nil, 403)
}

func TestRuntimesHere(t *testing.T) {
	s, fh, ts, owner := setup(t)
	var ids []string
	for _, d := range []string{"api.example.com", "old.example.com"} {
		line := map[string]string{"api.example.com": "22", "old.example.com": "24"}[d]
		out := owner.must("POST", "/api/sites", map[string]any{"domain": d, "kind": "node", "runtime": "node@" + line}, 200)
		waitJob(t, owner, out["job"].(string))
		ids = append(ids, out["siteId"].(string))
	}
	owner.must("POST", "/api/sites", map[string]any{"domain": "plain.example.com", "kind": "static"}, 200)
	fh.mu.Lock()
	fh.langs = []helper.RuntimeHere{{Runtime: "node", Line: "22", Version: "22.1.0", Newer: "22.99.0"}, {Runtime: "node", Line: "24", Version: "24.1.0"}, {Runtime: "bun", Line: "1", Version: "1.0.0", Newer: "1.9.0"}}
	fh.mu.Unlock()
	l := owner.must("GET", "/api/runtimes/here", nil, 200)["runtimes"].([]any)
	first := l[0].(map[string]any)
	if len(l) != 3 || first["title"] != "Node.js" || first["newer"] != "22.99.0" || len(first["sites"].([]any)) != 1 || first["sites"].([]any)[0] != "api.example.com" {
		t.Fatalf("language versions here = %v", l)
	}
	// Doctor only speaks of those a site runs on.
	c := s.runtimeChecks(context.Background())
	if len(c) != 1 || !strings.Contains(c[0].Title, "Node.js 22.1.0 (now 22.99.0)") || strings.Contains(c[0].Title, "Bun") {
		t.Errorf("Doctor: %+v", c)
	}

	// The list is asked for once, then not again for a while.
	for range 2 {
		out := owner.must("POST", "/api/runtimes/update", map[string]string{"runtime": "node", "line": "22"}, 200)
		waitJob(t, owner, out["job"].(string))
	}
	if n := fh.times("applist.refresh"); n != 1 {
		t.Errorf("the app list was asked for %d times", n)
	}
	var a struct {
		Runtime, Line string
		Sites         []struct{ ID string }
	}
	json.Unmarshal(fh.args["runtimes.update"], &a)
	if a.Runtime != "node" || a.Line != "22" || len(a.Sites) != 1 || a.Sites[0].ID != ids[0] {
		t.Errorf("the helper was asked to update %+v", a)
	}

	// A server that can't have the list goes on with what it knows, and says so.
	s.updates.listTry = time.Time{}
	fh.mu.Lock()
	fh.fail = map[string]error{"applist.refresh": errors.New("couldn't get the newest app list: no route")}
	fh.mu.Unlock()
	out := owner.must("POST", "/api/runtimes/update", map[string]string{"runtime": "node", "line": "22"}, 200)
	if j := waitJob(t, owner, out["job"].(string)); !strings.Contains(j["log"].(string), "Going on with the versions this server knows") {
		t.Errorf("log = %v", j["log"])
	}

	owner.must("POST", "/api/runtimes/update", map[string]string{"runtime": "node", "line": "1"}, 400)
	owner.must("POST", "/api/runtimes/update", map[string]string{"runtime": "../x", "line": "22"}, 400)
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member"}, 200)
	v := newClient(t, ts.URL)
	v.csrf = v.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)["csrf"].(string)
	v.must("GET", "/api/runtimes/here", nil, 403)
	v.must("POST", "/api/runtimes/update", map[string]string{"runtime": "node", "line": "22"}, 403)
}
