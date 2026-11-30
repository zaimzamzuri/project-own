package phpapps

import (
	"regexp"
	"strings"
	"testing"
)

func TestBuilds(t *testing.T) {
	hex := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for name, b := range builds {
		if !hex.MatchString(b.SHA256) || !strings.HasPrefix(b.URL, "https://") || b.Version == "" {
			t.Errorf("%s: %+v", name, b)
		}
	}
	if len(All()) != len(apps) {
		t.Error("an app has no pinned release")
	}
	if WPCLI().URL == "" {
		t.Error("no wp-cli")
	}
	for _, a := range All() {
		if a.Finish != "here" && a.Finish != "browser" {
			t.Errorf("%s: finish %q", a.Name, a.Finish)
		}
	}
	if _, _, err := Get("nope"); err == nil {
		t.Error("an app that doesn't exist")
	}
}
