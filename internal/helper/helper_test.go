package helper

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestRenderFirewall(t *testing.T) {
	out, err := RenderFirewall(FirewallRules{Ports: []string{"443/tcp", "80/tcp", "443/udp", "80"}, PanelPort: 8443}, []int{22, 2222})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"policy drop", `tcp dport { 22, 2222 } accept comment "SSH, always open"`,
		"tcp dport 80 accept", "tcp dport 443 accept", "udp dport 443 accept", `tcp dport 8443 accept comment "panel"`} {
		if !strings.Contains(s, want) {
			t.Errorf("ruleset lacks %q", want)
		}
	}
	if strings.Count(s, "tcp dport 80 accept") != 1 {
		t.Error("duplicate port not merged")
	}
	out, err = RenderFirewall(FirewallRules{PanelPort: 8443, PanelFrom: []string{"203.0.113.7", "10.0.0.0/8", "2001:db8::/32"}}, []int{22})
	if err != nil {
		t.Fatal(err)
	}
	s = string(out)
	if !strings.Contains(s, "ip saddr { 203.0.113.7, 10.0.0.0/8 } tcp dport 8443 accept") || !strings.Contains(s, "ip6 saddr { 2001:db8::/32 }") {
		t.Errorf("panel allowlist wrong:\n%s", s)
	}
	if strings.Contains(s, `tcp dport 8443 accept comment "panel"`+"\n  }") && strings.Contains(s, "PanelOpen") {
		t.Error("panel open to all despite allowlist")
	}
	for _, bad := range [][]string{{"80/icmp"}, {"0/tcp"}, {"70000/tcp"}, {"80/tcp; flush ruleset"}} {
		if _, err := RenderFirewall(FirewallRules{Ports: bad, PanelPort: 8443}, []int{22}); err == nil {
			t.Errorf("accepted bad port %v", bad)
		}
	}
	if _, err := RenderFirewall(FirewallRules{PanelPort: 8443, PanelFrom: []string{"1.2.3.4 }"}}, []int{22}); err == nil {
		t.Error("accepted bad allowlist entry")
	}
}

func TestFingerprintParser(t *testing.T) {
	if _, err := primaryFingerprint([]byte("not a key")); err == nil {
		t.Error("garbage accepted as a key")
	}
	if _, _, _, err := nextPacket([]byte{0xC6, 0xFF, 0, 0, 0, 0x10}); err == nil {
		t.Error("packet running past the end accepted")
	}
}

func TestConfigErrors(t *testing.T) {
	out := "2026 [WARN] something\n2026 [ERROR] [12] [config:server] bad thing\n[ERROR] LiteSpeed Web Server is running!\n"
	if got := configErrors(out); got != "[ERROR] [12] [config:server] bad thing" {
		t.Errorf("configErrors = %q", got)
	}
}

func TestDearmor(t *testing.T) {
	armored, err := os.ReadFile("testdata/docker.asc") // Docker's published repository key
	if err != nil {
		t.Fatal(err)
	}
	bin, err := dearmor(armored)
	if err != nil {
		t.Fatal(err)
	}
	fpr, err := primaryFingerprint(bin)
	if err != nil || fpr != "9DC858229FC7DD38854AE2D88D81803C0EBFCD88" {
		t.Fatalf("fingerprint = %q, %v", fpr, err)
	}
	if same, _ := dearmor(bin); string(same) != string(bin) {
		t.Error("binary key changed by dearmor")
	}
	// NodeSource's published key matches the fingerprint pinned for it
	ns, err := os.ReadFile("testdata/nodesource.asc")
	if err != nil {
		t.Fatal(err)
	}
	if bin, err = dearmor(ns); err != nil {
		t.Fatal(err)
	}
	want := aptRepos["nodesource"].Keys["https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key"]
	if fpr, err := primaryFingerprint(bin); err != nil || fpr != want {
		t.Fatalf("NodeSource fingerprint = %q, %v; pinned %q", fpr, err, want)
	}
	if _, err := dearmor([]byte("-----BEGIN PGP PUBLIC KEY BLOCK-----\n\nnot base64!!\n-----END PGP PUBLIC KEY BLOCK-----\n")); err == nil {
		t.Error("broken armor accepted")
	}
}

func TestRecoveryPoint(t *testing.T) {
	now := time.Now()
	snaps := []Snapshot{
		{ID: "c", Kind: "safety", Time: now},                 // taken before a restore: what it replaced
		{ID: "b", Kind: "manual", Time: now.Add(-time.Hour)}, // the newest regular backup
		{ID: "a", Kind: "scheduled", Time: now.Add(-2 * time.Hour)},
	}
	if got := recoveryPoint(snaps); got.ID != "b" {
		t.Errorf("picked %s, want the newest regular backup", got.ID)
	}
	if got := recoveryPoint(snaps[:1]); got.ID != "c" {
		t.Errorf("with only a safety snapshot, picked %s", got.ID)
	}
}

func TestAlsoRemoved(t *testing.T) {
	// apt-get -s remove dovecot-sieve on Debian 13, where Dovecot needs it
	sim := `Reading package lists...
The following packages will be REMOVED:
  dovecot-core dovecot-imapd dovecot-lmtpd dovecot-sieve
Remv dovecot-imapd [1:2.4.1+dfsg1-6+deb13u7]
Remv dovecot-lmtpd [1:2.4.1+dfsg1-6+deb13u7]
Remv dovecot-core [1:2.4.1+dfsg1-6+deb13u7] [dovecot-sieve:amd64 ]
Remv dovecot-sieve [1:2.4.1+dfsg1-6+deb13u7]
`
	ours := map[string]bool{"rspamd": true, "dovecot-sieve": true}
	if got := alsoRemoved(sim, ours); len(got) != 3 || got[0] != "dovecot-imapd" {
		t.Fatalf("got %v", got)
	}
	if got := alsoRemoved("Remv rspamd [3.12.1-1]\n", ours); len(got) != 0 {
		t.Fatalf("removing only our own package: got %v", got)
	}
}
