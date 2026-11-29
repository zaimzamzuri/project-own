package apps

import (
	"strings"
	"testing"
)

func TestEveryAppRenders(t *testing.T) {
	for _, a := range All() {
		sec := map[string]string{}
		for _, n := range a.SecretNames() {
			sec[n] = "Secret_value_0123456789"
		}
		out, err := a.Compose(Install{ID: "abcdef123456", Port: 20001, Domain: "app.example.com", Data: "/srv/own/apps/abcdef123456", Secrets: sec, TZ: "Asia/Kuala_Lumpur"})
		if err != nil {
			t.Fatalf("%s: %v", a.Name, err)
		}
		y := string(out)
		if !strings.Contains(y, `"127.0.0.1:20001:`) {
			t.Errorf("%s doesn't publish on 127.0.0.1:20001", a.Name)
		}
		for _, line := range strings.Split(y, "\n") {
			if strings.Contains(line, "ports:") && !strings.Contains(line, "127.0.0.1:") {
				t.Errorf("%s publishes a port to everyone: %s", a.Name, line)
			}
			if strings.Contains(line, "image:") && (strings.HasSuffix(strings.TrimSpace(line), ":latest") || !strings.Contains(strings.SplitN(line, "image:", 2)[1], ":")) {
				t.Errorf("%s uses an unpinned image: %s", a.Name, line)
			}
		}
		if a.MinMemoryMB < a.MemoryMB || a.Version == "" || a.After == "" {
			t.Errorf("%s: incomplete catalogue entry", a.Name)
		}
		if len(a.SecretNames()) > 0 {
			if _, err := a.Compose(Install{ID: "x", Port: 20001, Domain: "a.b", Secrets: map[string]string{}}); err == nil {
				t.Errorf("%s rendered without its secrets", a.Name)
			}
		}
	}
	if len(All()) < 8 {
		t.Error("catalogue unexpectedly small")
	}
}
