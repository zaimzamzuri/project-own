package runtimes

import (
	"strings"
	"testing"

	"github.com/projectownhq/own/internal/applist"
)

func TestBuilds(t *testing.T) {
	defer applist.Use(applist.Builtin())()
	for _, b := range builds() {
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
	defer applist.Use(applist.Builtin())()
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

// A newer list brings a line's next version and lines of its own; what it
// doesn't have stays, so a site never loses the version it chose.
func TestNewerList(t *testing.T) {
	l := applist.Builtin()
	node, ok := func() (applist.RuntimeBuild, bool) {
		for _, b := range l.Runtimes {
			if b.Runtime == "node" && b.Line == "22" && b.Arch == Arch() {
				return b, true
			}
		}
		return applist.RuntimeBuild{}, false
	}()
	if !ok {
		t.Fatal("no Node.js 22 built in")
	}
	next, line := node, node
	next.Version = "22.99.0"
	line.Line, line.Version = "98", "98.1.0"
	defer applist.Use((&applist.List{Runtimes: []applist.RuntimeBuild{next, line}}).Over(l))()
	if b, ok := Get("node", "22"); !ok || b.Version != "22.99.0" {
		t.Errorf("node 22: %+v", b)
	}
	if Lines("node")[0] != "98" {
		t.Errorf("the new line isn't offered first: %v", Lines("node"))
	}
	if _, ok := Get("python", Lines("python")[0]); !ok {
		t.Error("the other languages are gone")
	}
}
