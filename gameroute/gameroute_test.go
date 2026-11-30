package gameroute

import (
	"strings"
	"testing"
)

func TestCode(t *testing.T) {
	code, err := Code("relay.example.com", 29870, "Secret_value_0123456789")
	if err != nil || code != "gr1:relay.example.com:29870:Secret_value_0123456789" {
		t.Errorf("code = %q, %v", code, err)
	}
	for _, host := range []string{"::1", "[2001:db8::1]", "", "a b", "x:1"} {
		if _, err := Code(host, 29870, "Secret_value_0123456789"); err == nil {
			t.Errorf("a code for host %q, which Game Route can't read", host)
		}
	}
	if _, err := Code("1.2.3.4", 29870, "short"); err == nil {
		t.Error("a code with a key Game Route would refuse")
	}
}

func TestRelayProgram(t *testing.T) {
	// The program goes into a compose file as a config, so it mustn't
	// contain what the compose template reads.
	if !strings.HasPrefix(Relay, "#!/usr/bin/env python3\n") || strings.Contains(Relay, "{{") || strings.Contains(Relay, "\t") {
		t.Error("relay.py isn't what it should be")
	}
	if !strings.Contains(Relay, "DEFAULT_PORT = 29870") {
		t.Error("relay.py's port and the package's differ")
	}
}
