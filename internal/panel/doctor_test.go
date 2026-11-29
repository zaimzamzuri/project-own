package panel

import (
	"strings"
	"testing"
)

func TestDoctorGroupsSitesWaitingForDNS(t *testing.T) {
	_, _, _, owner := setup(t)
	for _, d := range []string{"one.example.invalid", "two.example.invalid"} {
		out := owner.must("POST", "/api/sites", map[string]any{"domain": d, "kind": "static"}, 200)
		waitJob(t, owner, out["job"].(string))
	}
	checks := owner.must("GET", "/api/doctor", nil, 200)["list"].([]any)
	waiting, certs := 0, 0
	for _, c := range checks {
		m := c.(map[string]any)
		id := m["id"].(string)
		if id == "dns-waiting" {
			waiting++
			if !strings.HasPrefix(m["title"].(string), "2 sites") || !strings.Contains(m["detail"].(string), "two.example.invalid") {
				t.Errorf("waiting check = %v", m)
			}
		}
		if strings.HasPrefix(id, "ssl-") {
			certs++
		}
	}
	if waiting != 1 || certs != 0 {
		t.Fatalf("want one grouped DNS item and no certificate items (DNS comes first); got %d and %d: %v", waiting, certs, checks)
	}
}
