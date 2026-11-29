package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

// fakeHelper stands in for the privileged helper and records every call.
type fakeHelper struct {
	mu     sync.Mutex
	calls  []string
	shares []helper.Share
}

func (f *fakeHelper) Call(ctx context.Context, action string, args any) (helper.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, action)
	f.mu.Unlock()
	var res any
	switch action {
	case "system.info":
		res = helper.SystemInfo{Hostname: "test", OS: "Debian GNU/Linux 13", Supported: true, MemTotalMB: 1024, MemAvailMB: 600,
			DiskTotalMB: 20000, DiskFreeMB: 15000, Packages: map[string]bool{"openlitespeed": true, "php8.4": true}, Services: map[string]string{"lsws": "active"}}
	case "backup.list":
		res = []helper.Snapshot{}
	case "site.trash":
		res = map[string]string{"trash": "/srv/own/trash/x"}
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
	case "share.stop":
		f.mu.Lock()
		f.shares = nil
		f.mu.Unlock()
	}
	b, _ := json.Marshal(res)
	return helper.Response{OK: true, Result: b, Log: action + " ok\n"}, nil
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
	for i := 0; i < 200; i++ {
		j := c.must("GET", "/api/jobs/"+id, nil, 200)
		if j["status"] != "running" {
			if j["status"] != "done" {
				t.Fatalf("job failed: %v", j)
			}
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
