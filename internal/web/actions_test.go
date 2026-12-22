package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The Activity page says in plain words what each logged action was, so every
// action the panel logs needs its words in app.js.
func TestEveryLoggedActionHasPlainWords(t *testing.T) {
	js, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile(`(?s)const actionNames = \{(.*?)\n\};`).FindSubmatch(js)
	if list == nil {
		t.Fatal("app.js has no actionNames")
	}
	names := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?:'([a-z0-9.-]+)'|\b([a-z]+)): ['"]`).FindAllStringSubmatch(string(list[1]), -1) {
		names[m[1]+m[2]] = true
	}
	files, _ := filepath.Glob("../panel/*.go")
	// s.audited(r, p, "site.create", ...), "app."+do, and Entry{Action: "..."}
	logged := regexp.MustCompile(`(?:\.audited\([^,"]+, [^,"]+, |store\.Entry\{[^}\n]*Action: )"([a-z0-9.-]+)"( \+|\+)?`)
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range logged.FindAllStringSubmatch(string(b), -1) {
			n++
			known := names[m[1]]
			if m[2] != "" { // the rest of its name is made up as it runs
				for k := range names {
					known = known || strings.HasPrefix(k, m[1])
				}
			}
			if !known {
				t.Errorf("%s logs %q, which app.js (actionNames) has no words for", filepath.Base(f), m[1])
			}
		}
	}
	if n < 80 {
		t.Errorf("found only %d logged actions in the panel: does this test still read them right?", n)
	}
}
