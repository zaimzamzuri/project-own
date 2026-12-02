package panel

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

// A problem is sent once it's seen twice in a row, not again while it
// lasts, and "fixed" once it's gone twice in a row.
func TestAlertsProblemAndFix(t *testing.T) {
	s, fh, ts, owner := setup(t)
	s.alerts.allowPrivate = true
	var mu sync.Mutex
	var got []map[string]any
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		got = append(got, m)
		mu.Unlock()
	}))
	defer hook.Close()
	s.store.Update(func(st *store.State) error {
		st.Settings.ServerName = "srv.example.com"
		st.Alerts = &store.Alerts{Channels: []*store.AlertChannel{{ID: "c1", Kind: "webhook", Target: hook.URL + "/secret-path"}}}
		return nil
	})
	sent := func() int { mu.Lock(); defer mu.Unlock(); return len(got) }
	last := func() string { mu.Lock(); defer mu.Unlock(); return got[len(got)-1]["text"].(string) }

	fh.mu.Lock()
	fh.tweak = func(si *helper.SystemInfo) { si.Services["mariadb"] = "failed" }
	fh.mu.Unlock()
	if r := owner.must("POST", "/api/alerts/check", map[string]any{}, 200); r["problems"] != float64(0) || sent() != 0 {
		t.Fatalf("a problem seen once was sent: %v", r)
	}
	if r := owner.must("POST", "/api/alerts/check", map[string]any{}, 200); r["problems"] != float64(1) || sent() != 1 {
		t.Fatalf("a problem seen twice wasn't sent: %v (%d sent)", r, sent())
	}
	if m := last(); !strings.Contains(m, "Problem: mariadb isn't running") || !strings.Contains(m, "What to do:") ||
		!strings.Contains(m, "https://srv.example.com:") {
		t.Errorf("message:\n%s", m)
	}
	if mu.Lock(); got[0]["subject"] != "Project OWN on srv.example.com: mariadb isn't running" {
		t.Errorf("subject = %v", got[0]["subject"])
	}
	mu.Unlock()
	owner.must("POST", "/api/alerts/check", map[string]any{}, 200)
	if sent() != 1 {
		t.Error("a problem already sent was sent again")
	}

	fh.mu.Lock()
	fh.tweak = nil
	fh.mu.Unlock()
	owner.must("POST", "/api/alerts/check", map[string]any{}, 200)
	if sent() != 1 {
		t.Error("fixed was sent after one good check-up")
	}
	if r := owner.must("POST", "/api/alerts/check", map[string]any{}, 200); r["fixed"] != float64(1) || sent() != 2 {
		t.Fatalf("fixed wasn't sent: %v", r)
	}
	if m := last(); !strings.Contains(m, "Fixed: mariadb isn't running") {
		t.Errorf("message:\n%s", m)
	}

	// The page shows the channel without its secret address, and the log.
	v := owner.must("GET", "/api/alerts", nil, 200)
	ch := v["channels"].([]any)[0].(map[string]any)
	if strings.Contains(ch["target"].(string), "secret") || ch["lastOk"] == nil {
		t.Errorf("channel = %v", ch)
	}
	if lg := v["log"].([]any); len(lg) != 2 {
		t.Errorf("log = %v", lg)
	}
	// Only owners and admins see or change alerts.
	owner.must("POST", "/api/users", map[string]any{"username": "viewer", "password": "viewer password 123", "role": "member"}, 200)
	mem := newClient(t, ts.URL)
	lo := mem.must("POST", "/api/login", map[string]string{"username": "viewer", "password": "viewer password 123"}, 200)
	mem.csrf = lo["csrf"].(string)
	mem.must("GET", "/api/alerts", nil, 403)
	mem.must("POST", "/api/alerts/channels", map[string]string{"kind": "email", "target": "x@example.com"}, 403)
}

// A blip (one check-up) is never sent, and a check-up with no channel
// sends nothing.
func TestAlertsBlip(t *testing.T) {
	s, fh, _, owner := setup(t)
	s.alerts.allowPrivate = true
	calls := 0
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer hook.Close()
	s.store.Update(func(st *store.State) error {
		st.Alerts = &store.Alerts{Channels: []*store.AlertChannel{{ID: "c1", Kind: "webhook", Target: hook.URL}}}
		return nil
	})
	fh.mu.Lock()
	fh.tweak = func(si *helper.SystemInfo) { si.DiskFreeMB = 500 }
	fh.mu.Unlock()
	owner.must("POST", "/api/alerts/check", map[string]any{}, 200)
	fh.mu.Lock()
	fh.tweak = nil
	fh.mu.Unlock()
	owner.must("POST", "/api/alerts/check", map[string]any{}, 200)
	owner.must("POST", "/api/alerts/check", map[string]any{}, 200)
	if calls != 0 {
		t.Errorf("a blip sent %d messages", calls)
	}
}

func TestAlertChannelsChecked(t *testing.T) {
	_, _, _, owner := setup(t)
	for _, c := range []map[string]string{
		{"kind": "discord", "target": "https://evil.example.com/api/webhooks/1/x"},
		{"kind": "discord", "target": "http://discord.com/api/webhooks/1/x"},
		{"kind": "slack", "target": "https://hooks.example.com/services/x"},
		{"kind": "webhook", "target": "ftp://example.com/x"},
		{"kind": "email", "target": "Boss <boss@example.com>, other@example.com"},
		{"kind": "email", "target": "boss@example.com\r\nBcc: x@example.com"},
		{"kind": "telegram", "target": "not-a-token", "chatId": "123"},
		{"kind": "telegram", "target": "123456789:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "chatId": "drop table"},
		{"kind": "sms", "target": "+60123456789"},
	} {
		if code, _ := owner.do("POST", "/api/alerts/channels", c); code != http.StatusBadRequest {
			t.Errorf("%v: %d", c, code)
		}
	}
	for _, c := range []map[string]string{
		{"kind": "discord", "target": "https://discord.com/api/webhooks/123/abc"},
		{"kind": "slack", "target": "https://hooks.slack.com/services/T/B/x"},
		{"kind": "email", "target": "boss@example.com"},
		{"kind": "telegram", "target": "123456789:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "chatId": "-1001234567890"},
		{"kind": "ntfy", "target": "https://ntfy.sh/a-long-random-topic"},
	} {
		owner.must("POST", "/api/alerts/channels", c, 200)
	}
	v := owner.must("GET", "/api/alerts", nil, 200)
	for _, c := range v["channels"].([]any) {
		tg := c.(map[string]any)["target"].(string)
		if strings.Contains(tg, "abc") || strings.Contains(tg, "AAAA") || strings.Contains(tg, "random-topic") {
			t.Errorf("a secret shows: %s", tg)
		}
	}
	// An SMTP password is kept, never shown.
	owner.must("PUT", "/api/alerts", map[string]any{"smtp": map[string]any{"host": "smtp.example.com", "port": 587, "username": "u", "password": "p4ss", "from": "Server <alerts@example.com>"}}, 200)
	v = owner.must("PUT", "/api/alerts", map[string]any{"smtp": map[string]any{"host": "smtp.example.com", "port": 587, "username": "u", "from": "Server <alerts@example.com>"}}, 200)
	if sm := v["smtp"].(map[string]any); sm["password"] != true {
		t.Errorf("smtp = %v", sm)
	}
	owner.must("PUT", "/api/alerts", map[string]any{"smtp": map[string]any{"host": "smtp.example.com", "port": 22, "from": "a@example.com"}}, 400)
}

// Webhooks never go inside the server or its network.
func TestAlertsPublicOnly(t *testing.T) {
	for ip, want := range map[string]bool{"127.0.0.1": false, "10.1.2.3": false, "192.168.1.1": false, "172.16.0.9": false,
		"169.254.169.254": false, "100.64.0.1": false, "100.127.255.254": false, "::1": false, "fd00::1": false,
		"1.1.1.1": true, "100.128.0.1": true, "2606:4700::1111": true} {
		if publicIP(net.ParseIP(ip)) != want {
			t.Errorf("%s: public=%v", ip, !want)
		}
	}
	s, _, _, _ := setup(t)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer hook.Close()
	err := s.post(t.Context(), hook.URL, "text/plain", []byte("x"), nil)
	if err == nil || !strings.Contains(err.Error(), "private network") {
		t.Errorf("a webhook on 127.0.0.1: %v", err)
	}
}

// Email goes through the SMTP server given: a plain-text message, with
// the alert in it.
func TestAlertsEmail(t *testing.T) {
	s, _, _, _ := setup(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	data := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		say := func(s string) { io.WriteString(conn, s+"\r\n") }
		say("220 fake ESMTP")
		var body strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					data <- body.String()
					say("250 queued")
					continue
				}
				body.WriteString(line)
				continue
			}
			switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
			case strings.HasPrefix(cmd, "EHLO"):
				say("250-fake\r\n250 8BITMIME")
			case strings.HasPrefix(cmd, "DATA"):
				inData = true
				say("354 go on")
			case strings.HasPrefix(cmd, "QUIT"):
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	cfg := &store.AlertSMTP{Host: "127.0.0.1", Port: port, From: "Server <alerts@example.com>"}
	problems := []store.AlertState{{Title: "The disk is almost full", Detail: "5% free", Level: "bad"}}
	subject, text := alertMessage("srv.example.com", "", problems, nil, false)
	if err := s.sendAlertEmail(t.Context(), cfg, "boss@example.com", subject, text); err != nil {
		t.Fatal(err)
	}
	msg := <-data
	for _, want := range []string{"To: boss@example.com", "Subject: Project OWN on srv.example.com: The disk is almost full", "Problem: The disk is almost full", "5% free", "Auto-Submitted: auto-generated"} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in\n%s", want, msg)
		}
	}
}

// Behind an HTTP proxy (on the private network, as they usually are), an
// alert goes through it to a public address, and an address inside is
// refused before anything is sent.
func TestAlertsThroughProxy(t *testing.T) {
	var mu sync.Mutex
	var connects []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		connects = append(connects, r.Method+" "+r.Host)
		mu.Unlock()
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer proxy.Close()
	old := alertProxy
	alertProxy = func(*http.Request) (*url.URL, error) { return url.Parse(proxy.URL) }
	defer func() { alertProxy = old }()
	s, _, _, _ := setup(t)
	c := s.alertClient()
	if _, err := c.Get("https://127.0.0.1:8443/api/health"); err == nil || !strings.Contains(err.Error(), "inside the server") {
		t.Errorf("an address inside went through the proxy: %v", err)
	}
	c.Get("https://1.1.1.1/hook")
	mu.Lock()
	defer mu.Unlock()
	if len(connects) != 1 || connects[0] != "CONNECT 1.1.1.1:443" {
		t.Errorf("the proxy saw %v", connects)
	}
}
