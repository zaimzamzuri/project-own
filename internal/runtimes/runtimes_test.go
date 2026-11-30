package runtimes

import (
	"regexp"
	"strings"
	"testing"
)

func TestBuilds(t *testing.T) {
	hex := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, b := range builds {
		if !hex.MatchString(b.SHA256) || !strings.HasPrefix(b.URL, "https://") || (b.Arch != "amd64" && b.Arch != "arm64") {
			t.Errorf("%+v", b)
		}
		if !strings.HasPrefix(b.BinDir(), Root+"/") {
			t.Errorf("%s %s: bin %s isn't under %s", b.Runtime, b.Line, b.BinDir(), Root)
		}
	}
	for _, k := range Kinds {
		if k.Name == "command" {
			continue
		}
		if len(Lines(k.Name)) == 0 {
			t.Errorf("no versions of %s for %s", k.Name, Arch())
		}
	}
}

func TestParse(t *testing.T) {
	if b, ok, err := Parse("node", "node@22"); err != nil || !ok || b.Line != "22" {
		t.Errorf("node@22: %+v %v %v", b, ok, err)
	}
	if _, ok, err := Parse("node", ""); err != nil || ok {
		t.Error("node with no version should be the server's own Node.js")
	}
	if b, ok, err := Parse("bun", ""); err != nil || !ok || b.Runtime != "bun" {
		t.Error("bun with no version should be the newest")
	}
	if _, ok, err := Parse("command", ""); err != nil || ok {
		t.Error("a command runs on what the server has")
	}
	for _, bad := range [][2]string{{"node", "python@3.13"}, {"node", "node@99"}, {"node", "node@22; rm"}, {"php", ""}, {"python", "python@3.13\n"}} {
		if _, _, err := Parse(bad[0], bad[1]); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
	if Lines("python")[0] < Lines("python")[len(Lines("python"))-1] {
		t.Error("versions aren't newest first")
	}
}
