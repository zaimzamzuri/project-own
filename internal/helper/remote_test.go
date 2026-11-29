package helper

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestParseTunnelToken(t *testing.T) {
	raw := `{"a":"0123456789abcdef0123456789abcdef","t":"6ff42ae2-765d-4adf-8112-31c55c1551ef","s":"c2VjcmV0c2VjcmV0c2VjcmV0c2VjcmV0c2VjcmV0"}`
	tok := base64.StdEncoding.EncodeToString([]byte(raw))
	for _, in := range []string{tok, "  " + tok + "\n", "sudo cloudflared service install " + tok, "cloudflared.exe service install " + tok} {
		got, id, err := parseTunnelToken(in)
		if err != nil || got != tok || id != "6ff42ae2-765d-4adf-8112-31c55c1551ef" {
			t.Errorf("parseTunnelToken(%.40q) = %q, %q, %v", in, got, id, err)
		}
	}
	bad := []string{"", "hello", tok + "\nTUNNEL_TOKEN=x", tok[:40],
		base64.StdEncoding.EncodeToString([]byte(`{"a":"x","t":"not-a-uuid","s":"y"}` + strings.Repeat(" ", 40))),
		base64.StdEncoding.EncodeToString([]byte(`{"a":"","t":"6ff42ae2-765d-4adf-8112-31c55c1551ef","s":"y"}` + strings.Repeat(" ", 20)))}
	for _, in := range bad {
		if _, _, err := parseTunnelToken(in); err == nil {
			t.Errorf("accepted bad token %.50q", in)
		}
	}
}

func TestFirewallTailscale(t *testing.T) {
	// limited to Tailscale: no open panel rule, only the tailscale0 one
	out, err := RenderFirewall(FirewallRules{PanelPort: 8443, PanelFrom: []string{"tailscale"}}, []int{22})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, `iifname "tailscale0" tcp dport 8443 accept`) {
		t.Errorf("no Tailscale rule:\n%s", s)
	}
	if strings.Contains(s, "saddr") || strings.Contains(s, `tcp dport 8443 accept comment "panel"`) {
		t.Errorf("panel open beyond Tailscale:\n%s", s)
	}
	// an IP allowlist keeps Tailscale access too
	out, _ = RenderFirewall(FirewallRules{PanelPort: 8443, PanelFrom: []string{"203.0.113.7"}}, []int{22})
	if !strings.Contains(string(out), `iifname "tailscale0"`) {
		t.Error("allowlist dropped Tailscale access")
	}
	// open to all: no separate Tailscale rule needed
	out, _ = RenderFirewall(FirewallRules{PanelPort: 8443}, []int{22})
	if strings.Contains(string(out), "tailscale0") {
		t.Error("needless Tailscale rule")
	}
}
