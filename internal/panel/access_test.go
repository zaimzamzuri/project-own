package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/projectownhq/own/internal/store"
)

func TestPanelReachable(t *testing.T) {
	for _, c := range []struct {
		ip   string
		from []string
		ok   bool
	}{
		{"198.51.100.7", nil, true},
		{"198.51.100.7", []string{"203.0.113.5"}, false},
		{"203.0.113.5", []string{"203.0.113.5"}, true},
		{"10.1.2.3", []string{"10.0.0.0/8"}, true},
		{"127.0.0.1", []string{"ssh"}, true},       // an SSH tunnel
		{"::1", []string{"ssh"}, true},             // an SSH tunnel over IPv6
		{"203.0.113.5", []string{"ssh"}, false},    // nobody else
		{"100.101.102.103", []string{"ssh"}, true}, // the owner's devices on Tailscale
		{"not an ip", []string{"ssh"}, false},
	} {
		if got := panelReachable(c.ip, c.from); got != c.ok {
			t.Errorf("panelReachable(%s, %v) = %v", c.ip, c.from, got)
		}
	}
}

func TestOnlyFrom(t *testing.T) {
	s, _, _, owner := setup(t)
	get := func(remote string) int {
		req := httptest.NewRequest("GET", "/api/health", nil)
		req.RemoteAddr = remote
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	if get("198.51.100.7:4000") != 200 {
		t.Fatal("an open panel refused someone")
	}
	s.store.Update(func(st *store.State) error { st.Settings.PanelFrom = []string{"203.0.113.5"}; return nil })
	for remote, want := range map[string]int{"198.51.100.7:4000": 403, "203.0.113.5:4000": 200, "127.0.0.1:4000": 200, "[::1]:4000": 200, "100.101.102.103:4000": 200, "@": 200} {
		if got := get(remote); got != want {
			t.Errorf("%s: %d, want %d", remote, got, want)
		}
	}
	// an SSH tunnel only, chosen through one (this test's client is on 127.0.0.1)
	owner.must("PUT", "/api/firewall", map[string]any{"extraPorts": []string{}, "panelFrom": []string{"ssh"}}, 200)
	if get("203.0.113.5:4000") != 403 || get("127.0.0.1:4000") != 200 {
		t.Error("an SSH-tunnel-only panel answered the internet")
	}
}

func TestResetPassword(t *testing.T) {
	s, _, ts, _ := setup(t)
	link := func(body string) (int, map[string]any) {
		req := httptest.NewRequest("POST", "/api/cli/reset-link", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "@"
		req = req.WithContext(context.WithValue(req.Context(), keyCLI, true))
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		out := map[string]any{}
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	c := newClient(t, ts.URL)
	c.must("POST", "/api/cli/reset-link", map[string]string{"username": "boss"}, 401) // a browser can't ask for one
	if code, out := link(`{"username":"nobody"}`); code != 404 || !strings.Contains(out["error"].(string), "boss") {
		t.Errorf("unknown name: %d %v", code, out)
	}
	code, out := link(`{"username":"Boss"}`)
	token, _ := out["token"].(string)
	if code != 200 || token == "" || out["minutes"] != float64(30) {
		t.Fatalf("link: %d %v", code, out)
	}
	c.must("POST", "/api/reset/check", map[string]string{"token": "not-it"}, 403)
	if r := c.must("POST", "/api/reset/check", map[string]string{"token": token}, 200); r["username"] != "boss" || r["twoFactor"] != true {
		t.Errorf("check: %v", r)
	}
	c.must("POST", "/api/reset", map[string]string{"token": token, "password": "short"}, 400)
	c.must("POST", "/api/reset", map[string]string{"token": token, "password": "a brand new passphrase"}, 200)
	c.must("POST", "/api/reset", map[string]string{"token": token, "password": "another new passphrase"}, 403) // once
	// the old password is gone; the new one signs in, and two-factor is set up again
	c.must("POST", "/api/login", map[string]string{"username": "boss", "password": "correct horse battery"}, 401)
	if r := c.must("POST", "/api/login", map[string]string{"username": "boss", "password": "a brand new passphrase"}, 200); r["needTotpSetup"] != true {
		t.Errorf("login after reset: %v", r)
	}
	// a second link replaces the first
	_, a := link(`{"username":"boss"}`)
	_, b := link(`{"username":"boss"}`)
	c.must("POST", "/api/reset/check", map[string]string{"token": a["token"].(string)}, 403)
	c.must("POST", "/api/reset/check", map[string]string{"token": b["token"].(string)}, 200)
}

func TestOutsideCheck(t *testing.T) {
	// a stand-in for check-host.net: port 22 answers everywhere, 8443 nowhere
	var mu sync.Mutex
	var asked []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/check-tcp":
			host := r.URL.Query().Get("host")
			mu.Lock()
			asked = append(asked, host)
			mu.Unlock()
			fmt.Fprintf(w, `{"ok":1,"request_id":%q,"nodes":{"us1.node.check-host.net":["us","USA","LA","5.253.30.82","AS1"]}}`, strings.ReplaceAll(host, ":", "-"))
		case strings.HasPrefix(r.URL.Path, "/check-result/"):
			if strings.HasSuffix(r.URL.Path, "-22") {
				fmt.Fprint(w, `{"us1.node.check-host.net":[{"time":0.03,"address":"203.0.113.9"}],"de1.node.check-host.net":[{"time":0.1,"address":"203.0.113.9"}]}`)
			} else {
				fmt.Fprint(w, `{"us1.node.check-host.net":[{"error":"Connection timed out"}],"de1.node.check-host.net":[{"error":"Connection timed out"}]}`)
			}
		}
	}))
	defer fake.Close()
	old := checkHost
	checkHost = fake.URL
	defer func() { checkHost = old }()
	_, _, _, owner := setup(t)
	r := owner.must("POST", "/api/firewall/outside", map[string]any{}, 200)
	ports := map[string]map[string]any{}
	for _, x := range r["ports"].([]any) {
		m := x.(map[string]any)
		ports[m["port"].(string)] = m
	}
	if r["ip"] != "203.0.113.9" || ports["22/tcp"]["reached"] != float64(2) || ports["8443/tcp"]["reached"] != float64(0) || ports["8443/tcp"]["tried"] != float64(2) {
		t.Errorf("outside check: %v", r)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) == 0 || !strings.HasPrefix(asked[0], "203.0.113.9:") {
		t.Errorf("asked %v", asked)
	}
	// the panel kept to chosen addresses isn't tried: it's closed on purpose
	asked = nil
	mu.Unlock()
	owner.must("PUT", "/api/firewall", map[string]any{"extraPorts": []string{}, "panelFrom": []string{"ssh"}}, 200)
	r = owner.must("POST", "/api/firewall/outside", map[string]any{}, 200)
	for _, x := range r["ports"].([]any) {
		if m := x.(map[string]any); m["port"] == "8443/tcp" && m["limited"] != true {
			t.Errorf("panel port: %v", m)
		}
	}
	mu.Lock()
	for _, a := range asked {
		if strings.HasSuffix(a, ":8443") {
			t.Error("the closed panel port was tried")
		}
	}
}

func TestSyslogSettings(t *testing.T) {
	s, fh, _, owner := setup(t)
	owner.must("PUT", "/api/syslog", map[string]any{"host": "logs.example.com", "protocol": "tls"}, 200)
	if a := fh.lastArgs(t, "syslog.apply"); !strings.Contains(mustJSON(a), `"port":6514`) {
		t.Errorf("syslog.apply = %v", a)
	}
	r := owner.must("GET", "/api/syslog", nil, 200)
	if sl := r["syslog"].(map[string]any); sl["host"] != "logs.example.com" || sl["protocol"] != "tls" || sl["by"] != "boss" {
		t.Errorf("syslog = %v", r)
	}
	owner.must("PUT", "/api/syslog", map[string]any{"host": "bad host name", "protocol": "tcp"}, 400)
	owner.must("POST", "/api/syslog/test", map[string]any{}, 200)
	owner.must("DELETE", "/api/syslog", nil, 200)
	var still *store.Syslog
	s.store.View(func(st *store.State) { still = st.Settings.Syslog })
	if still != nil {
		t.Error("still on after removing")
	}
}

func TestPreviewAddress(t *testing.T) {
	s, fh, _, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "soon.example.com", "kind": "static"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	r := owner.must("POST", "/api/sites/"+id+"/preview", map[string]any{"on": true}, 200)
	want := id + ".203-0-113-9.sslip.io"
	if r["preview"] != want || s.liveSite(id).Preview != want || !strings.Contains(mustJSON(fh.lastArgs(t, "ols.apply")), want) {
		t.Fatalf("preview = %v", r)
	}
	// the owner's own wildcard domain moves it
	owner.must("PUT", "/api/settings/preview", map[string]any{"domain": "*.preview.example.com"}, 200)
	if got := s.liveSite(id).Preview; got != id+".preview.example.com" {
		t.Errorf("after the own domain: %s", got)
	}
	owner.must("PUT", "/api/settings/preview", map[string]any{"domain": "not a domain"}, 400)
	owner.must("POST", "/api/sites/"+id+"/preview", map[string]any{"on": false}, 200)
	if s.liveSite(id).Preview != "" {
		t.Error("still on")
	}
}
