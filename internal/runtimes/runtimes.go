// Package runtimes is the language runtimes a site's app can run on, each
// version pinned to an official build and its SHA-256 by the app list
// (package applist), which can bring newer versions between Project OWN's
// own releases. The helper downloads a build the first time a site needs
// it, checks it, and unpacks it to /opt/own/runtimes/NAME-LINE, which goes
// first on that site's PATH; it stays until someone updates it. Node.js,
// Python and Ruby can also run from the server's own packages. Ruby has no
// official builds for Linux, so its versions are its official source, built
// once on the server.
package runtimes

import (
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/projectownhq/own/internal/applist"
)

// Root is where runtimes are unpacked, one folder per version line. Tests
// point it elsewhere.
var Root = "/opt/own/runtimes"

// Build is one runtime version for one processor: Runtime (node, python,
// ruby, bun, deno, go, java), the Line a site chooses (22, 3.13), and the
// exact Version pinned.
type Build struct{ applist.RuntimeBuild }

// builds are the versions this server's list has, each line's newest first.
func builds() []Build {
	list := applist.Current().LanguageBuilds()
	out := make([]Build, len(list))
	for i, b := range list {
		out[i] = Build{b}
	}
	return out
}

// Kind is a site kind that runs an app, and how it starts by default.
type Kind struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Start   string `json:"start"`             // the start command it suggests
	Build   string `json:"build,omitempty"`   // the build command it suggests for Git deploys
	System  bool   `json:"system"`            // can run on the server's own package (node, python, ruby)
	Package string `json:"package,omitempty"` // that package's name in Packages
}

// Kinds are the site kinds that run an app, in the order they're offered.
var Kinds = []Kind{
	{Name: "node", Title: "Node.js", Start: "npm start", Build: "npm ci && npm run build --if-present", System: true, Package: "nodejs"},
	{Name: "python", Title: "Python", Start: "python app.py", Build: "pip install -r requirements.txt", System: true, Package: "python"},
	{Name: "ruby", Title: "Ruby", Start: "bundle exec puma -b tcp://127.0.0.1:$PORT", Build: "bundle install", System: true, Package: "ruby"},
	{Name: "bun", Title: "Bun", Start: "bun run start", Build: "bun install"},
	{Name: "deno", Title: "Deno", Start: "deno task start"},
	{Name: "go", Title: "Go", Start: "./app", Build: "go build -o app ."},
	{Name: "java", Title: "Java", Start: "java -jar app.jar"},
	{Name: "command", Title: "Any command", Start: "./start.sh"},
}

// KindOf returns a kind that runs an app.
func KindOf(name string) (Kind, bool) {
	for _, k := range Kinds {
		if k.Name == name {
			return k, true
		}
	}
	return Kind{}, false
}

// Lines lists the versions a site can choose for a runtime, newest first.
func Lines(name string) []string {
	seen := map[string]bool{}
	var out []string
	for _, b := range builds() {
		if b.Runtime == name && b.Arch == Arch() && !seen[b.Line] {
			seen[b.Line] = true
			out = append(out, b.Line)
		}
	}
	sort.Slice(out, func(i, j int) bool { return versionLess(out[j], out[i]) })
	return out
}

// Get returns the build of a runtime's line for this server's processor.
func Get(name, line string) (Build, bool) {
	for _, b := range builds() {
		if b.Runtime == name && b.Line == line && b.Arch == Arch() {
			return b, true
		}
	}
	return Build{}, false
}

// Arch is this server's processor, as the builds name it.
func Arch() string { return runtime.GOARCH }

var choiceRe = regexp.MustCompile(`^([a-z]+)@([0-9][0-9.]{0,8})$`)

// Parse reads a site's runtime choice, such as "node@22". An empty choice
// is the server's own package (for kinds that have one).
func Parse(kind, choice string) (Build, bool, error) {
	k, ok := KindOf(kind)
	if !ok {
		return Build{}, false, fmt.Errorf("%s isn't a kind of app", kind)
	}
	if choice == "" {
		if k.System || kind == "command" {
			return Build{}, false, nil
		}
		choice = kind + "@" + Lines(kind)[0]
	}
	m := choiceRe.FindStringSubmatch(choice)
	if m == nil || m[1] != kind {
		return Build{}, false, fmt.Errorf("choose a %s version, such as %s@%s", k.Title, kind, first(Lines(kind)))
	}
	b, ok := Get(m[1], m[2])
	if !ok {
		return Build{}, false, fmt.Errorf("%s %s isn't offered; choose one of %s", k.Title, m[2], strings.Join(Lines(kind), ", "))
	}
	return b, true, nil
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

// Dir is where a build is unpacked; BinDir is the folder to put on PATH.
func (b Build) Dir() string    { return filepath.Join(Root, b.Runtime+"-"+b.Line) }
func (b Build) BinDir() string { return filepath.Clean(filepath.Join(b.Dir(), b.Bin)) }

// Choices lists every kind with its versions, for the panel.
func Choices() []map[string]any {
	out := []map[string]any{}
	for _, k := range Kinds {
		out = append(out, map[string]any{"kind": k, "lines": Lines(k.Name)})
	}
	return out
}

func versionLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		var x, y int
		fmt.Sscan(pa[i], &x)
		fmt.Sscan(pb[i], &y)
		if x != y {
			return x < y
		}
	}
	return len(pa) < len(pb)
}
