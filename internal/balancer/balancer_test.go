package balancer

import (
	"errors"
	"strings"
	"testing"
)

func TestBackends(t *testing.T) {
	for addr, want := range map[string]string{
		"10.0.0.5:80":                  "10.0.0.5:80",
		"https://app2.example.com:443": "https://app2.example.com:443",
		"http://10.0.0.6:8080/":        "10.0.0.6:8080",
		"127.0.0.1:3000":               "127.0.0.1:3000",
		"[fd7a::1]:80":                 "[fd7a::1]:80",
	} {
		b := Backend{Address: addr}
		if _, _, _, err := b.Parse(); err != nil {
			t.Errorf("%s: %v", addr, err)
			continue
		}
		if got := b.OLSAddress(); got != want {
			t.Errorf("%s: OLSAddress = %s", addr, got)
		}
	}
	for _, bad := range []string{"10.0.0.5", "ftp://10.0.0.5:21", "10.0.0.5:0", "10.0.0.5:99999", "127.0.0.1:22", "0.0.0.0:80", "bad host:80", "a\nb:80", "{x}:80"} {
		if _, _, _, err := (Backend{Address: bad}).Parse(); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	two := []Backend{{"10.0.0.5:80"}, {"http://10.0.0.5:80"}}
	if Check(two, "/", 8443) == nil {
		t.Error("the same backend twice")
	}
	if Check([]Backend{{"127.0.0.1:8443"}}, "/", 8443) == nil {
		t.Error("the panel as a backend")
	}
	if Check(nil, "/", 8443) == nil || Check([]Backend{{"10.0.0.5:80"}}, "/health", 8443) != nil {
		t.Error("Check")
	}
	for _, p := range []string{"health", "/a b", "/../x", "/x\"y"} {
		if CheckPath(p) == nil {
			t.Errorf("path %q was accepted", p)
		}
	}
	if got := (Backend{"https://10.0.0.5:443"}).URL("/health"); got != "https://10.0.0.5:443/health" {
		t.Errorf("URL = %s", got)
	}
}

func TestAdvice(t *testing.T) {
	b := Backend{Address: "10.0.0.5:80"}
	for msg, want := range map[string]string{
		"dial tcp 10.0.0.5:80: connect: connection refused":                       "listening",
		"dial tcp 10.0.0.5:80: i/o timeout":                                       "firewall",
		"Get \"http://x\": context deadline exceeded":                             "firewall",
		"dial tcp: lookup nope.example: no such host":                             "look up",
		"net/http: HTTP/1.x transport connection broken: malformed HTTP response": "https://",
	} {
		p, a := Explain(b, errors.New(msg), "203.0.113.9")
		if !strings.Contains(p+" "+a, want) {
			t.Errorf("%s: %s / %s", msg, p, a)
		}
	}
	if p, _ := Explain(Backend{"https://10.0.0.5:80"}, errors.New("tls: first record does not look like a TLS handshake"), ""); !strings.Contains(p, "doesn't speak HTTPS") {
		t.Errorf("tls: %s", p)
	}
	if p, _ := ExplainStatus(200, "/"); p != "" {
		t.Error("200 is fine")
	}
	if p, _ := ExplainStatus(302, "/"); p != "" {
		t.Error("a redirect is fine")
	}
	for _, s := range []int{404, 500, 403} {
		if p, a := ExplainStatus(s, "/health"); p == "" || a == "" {
			t.Errorf("%d", s)
		}
	}
	if got := SessionCookies([]string{"PHPSESSID", "theme", "laravel_session", "XSRF-TOKEN"}); strings.Join(got, ",") != "PHPSESSID,laravel_session" {
		t.Errorf("SessionCookies = %v", got)
	}
}
