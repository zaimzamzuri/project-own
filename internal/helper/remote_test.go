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

func TestOtherFirewall(t *testing.T) {
	// Oracle Cloud's Ubuntu image, plus a WireGuard port someone opened and
	// the rule the installer adds for the setup link
	lines := []string{
		"-P INPUT ACCEPT",
		"-A INPUT -m state --state RELATED,ESTABLISHED -j ACCEPT",
		"-A INPUT -p icmp -j ACCEPT",
		"-A INPUT -i lo -j ACCEPT",
		"-A INPUT -p tcp -m state --state NEW -m tcp --dport 22 -j ACCEPT",
		"-A INPUT -p udp -m udp --dport 51820 -j ACCEPT",
		"-A INPUT -p tcp -m multiport --dports 25565,19132 -j ACCEPT",
		"-A INPUT -s 10.0.0.0/8 -p tcp -m tcp --dport 3306 -j ACCEPT",
		"-A INPUT -p tcp -m tcp --dport 6000:6010 -j ACCEPT",
		"-A INPUT -p tcp -m tcp --dport 8443 -m comment --comment own-setup -j ACCEPT",
		"-A INPUT -j REJECT --reject-with icmp-host-prohibited",
	}
	o := parseOtherFirewall(lines, []int{22})
	if !o.CatchAll {
		t.Error("catch-all REJECT not found")
	}
	want := []string{"19132/tcp", "25565/tcp", "51820/udp"}
	if strings.Join(o.OpenPorts, " ") != strings.Join(want, " ") {
		t.Errorf("open ports = %v, want %v (no SSH, no source-limited 3306, no range, no setup rule)", o.OpenPorts, want)
	}
	for _, line := range []string{"-A INPUT -j DROP", "-A INPUT -j REJECT"} {
		if !catchAllRe.MatchString(line) {
			t.Errorf("%q not seen as a catch-all", line)
		}
	}
	for _, line := range []string{"-A INPUT -p tcp -j REJECT", "-A INPUT -s 1.2.3.4 -j DROP", "-A FORWARD -j REJECT"} {
		if catchAllRe.MatchString(line) {
			t.Errorf("%q wrongly seen as a catch-all", line)
		}
	}
	if !strings.Contains(restoreOtherFirewallCmd(), "iptables-restore < /etc/own/other-firewall-before.v4") {
		t.Error("undo doesn't restore the other firewall")
	}
}
