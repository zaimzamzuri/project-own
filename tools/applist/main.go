// Command applist makes the app list: the versions of other people's software
// that Project OWN installs (package applist). The workflow
// .github/workflows/app-list.yml runs it every few hours, in steps:
//
//	applist look     finds each app's newest version, and says which are due a test
//	                 (test/live/test-applist.sh installs each on a fresh server)
//	applist record   puts the versions that passed into the list
//	applist seal     signs the list, with the key in APP_LIST_SIGNING_KEY
//
// And by hand, from the repository's root:
//
//	applist builtin  makes internal/applist/builtin.json from the published list,
//	                 before a release (-fresh: from the newest versions, untested)
//	applist show     prints a list as the table in its release notes
//
// A new version waits two days between being seen and being tested, in case
// its makers take it back; its download is pinned the moment it's seen, so
// one that's changed meanwhile never passes. Venturi doesn't wait: it's this
// project's own.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/applist"
)

const (
	waitFor = 48 * time.Hour
	// tries is how often a version that fails its test is tried with the
	// same Project OWN before it's left alone (a newer release tries again).
	tries = 3
	// troubleFor is how long an app's makers can be out of reach before it's
	// worth telling someone.
	troubleFor = 72 * time.Hour
)

var noWait = map[string]bool{"php/venturi": true}

// entry is one app or language line, at one version: "php/wordpress",
// "docker/n8n", "runtime/node@22".
type entry struct {
	Key     string                 `json:"key"`
	Version string                 `json:"version"`
	PHP     *applist.PHPBuild      `json:"php,omitempty"`
	Docker  *applist.DockerBuild   `json:"docker,omitempty"`
	Builds  []applist.RuntimeBuild `json:"builds,omitempty"` // a language's, one for each processor
}

// same says whether two entries are the same version of the same files.
func (e entry) same(o entry) bool {
	a, _ := json.Marshal(e.only())
	b, _ := json.Marshal(o.only())
	return bytes.Equal(a, b)
}

// only is an entry without which Project OWN it needs.
func (e entry) only() entry {
	if e.PHP != nil {
		b := *e.PHP
		b.MinOwn, b.MinPHP = "", ""
		e.PHP = &b
	}
	if e.Docker != nil {
		b := *e.Docker
		b.MinOwn = ""
		e.Docker = &b
	}
	e.Builds = slices.Clone(e.Builds)
	for i := range e.Builds {
		e.Builds[i].MinOwn = ""
	}
	sort.Slice(e.Builds, func(i, j int) bool { return e.Builds[i].Arch < e.Builds[j].Arch })
	return e
}

// list is an entry as a list of its own, for a server to test it with.
func (e entry) list() *applist.List {
	l := &applist.List{Made: time.Now().UTC().Truncate(time.Second)}
	e.addTo(l, "")
	return l
}

func (e entry) addTo(l *applist.List, minOwn string) {
	kind, name, _ := strings.Cut(e.Key, "/")
	switch kind {
	case "php":
		b := *e.PHP
		b.MinOwn = minOwn
		l.AddPHP(name, b)
	case "docker":
		b := *e.Docker
		b.MinOwn = minOwn
		l.AddDocker(name, b)
	case "runtime":
		for _, b := range e.Builds {
			b.MinOwn = minOwn
			l.AddRuntime(b)
		}
	}
}

// waiting is a version seen but not in the list yet.
type waiting struct {
	entry
	Seen     time.Time `json:"seen"`
	Fails    int       `json:"fails,omitempty"`
	FailedOn string    `json:"failedOn,omitempty"` // the Project OWN it last failed with
	Why      string    `json:"why,omitempty"`
	Told     bool      `json:"told,omitempty"` // someone has been told
}

type trouble struct {
	Since time.Time `json:"since"`
	Why   string    `json:"why"`
	Told  bool      `json:"told,omitempty"`
}

// state is what the workflow remembers from one run to the next. It's
// published beside the list; servers don't read it.
type state struct {
	Waiting []waiting          `json:"waiting"`
	Trouble map[string]trouble `json:"trouble,omitempty"` // app -> why its versions can't be read
}

// test is one install to try on a fresh machine.
type test struct {
	ID     string `json:"id"` // docker-n8n-amd64: also its files' name
	Key    string `json:"key"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Arch   string `json:"arch"`
	Runner string `json:"runner"`
	From   string `json:"from"`
	To     string `json:"to"`
}

type plan struct {
	Own   string `json:"own"` // the Project OWN release they run with
	Tests []test `json:"tests"`
}

// result is what a test's machine says of it.
type result struct {
	ID  string `json:"id"`
	OK  bool   `json:"ok"`
	Why string `json:"why"`
}

// listed is the entry a list has for a key, if any.
func listed(l *applist.List, key string) (entry, bool) {
	kind, name, _ := strings.Cut(key, "/")
	e := entry{Key: key}
	switch kind {
	case "php":
		if b := l.PHP[name]; len(b) > 0 {
			e.Version, e.PHP = b[0].Version, &b[0]
			return e, true
		}
	case "docker":
		if b := l.Docker[name]; len(b) > 0 {
			e.Version, e.Docker = b[0].Version, &b[0]
			return e, true
		}
	case "runtime":
		lang, line, _ := strings.Cut(name, "@")
		seen := map[string]bool{}
		for _, b := range l.Runtimes {
			if b.Runtime == lang && b.Line == line && !seen[b.Arch] {
				seen[b.Arch] = true
				e.Version = b.Version
				e.Builds = append(e.Builds, b)
			}
		}
		return e, len(e.Builds) > 0
	}
	return e, false
}

// find asks every app's makers for its newest version, side by side, and
// returns what it found and what couldn't be read.
func find(l *applist.List) ([]entry, map[string]error) {
	var mu sync.Mutex
	var out []entry
	bad := map[string]error{}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	run := func(key string, f func() ([]entry, error)) {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			es, err := f()
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				bad[key] = err
				return
			}
			out = append(out, es...)
		})
	}
	for app := range phpApps {
		run("php/"+app, func() ([]entry, error) {
			var have applist.PHPBuild
			if b := l.PHP[app]; len(b) > 0 {
				have = b[0]
			}
			b, err := findPHP(app, have)
			return []entry{{Key: "php/" + app, Version: b.Version, PHP: &b}}, err
		})
	}
	for app := range dockerApps {
		run("docker/"+app, func() ([]entry, error) {
			b, err := findDocker(app)
			return []entry{{Key: "docker/" + app, Version: b.Version, Docker: &b}}, err
		})
	}
	for lang, f := range languages {
		run("runtime/"+lang, func() ([]entry, error) {
			builds, err := f()
			if err != nil {
				return nil, err
			}
			lines := map[string]*entry{}
			for _, b := range builds {
				e := lines[b.Line]
				if e == nil {
					e = &entry{Key: "runtime/" + lang + "@" + b.Line, Version: b.Version}
					lines[b.Line] = e
				}
				if b.Version != e.Version {
					return nil, fmt.Errorf("%s %s has %s for one processor and %s for the other", lang, b.Line, e.Version, b.Version)
				}
				e.Builds = append(e.Builds, b)
			}
			var es []entry
			for _, e := range lines {
				if len(e.Builds) != len(arches) {
					return nil, fmt.Errorf("%s has builds for %d processors, not %d", e.Key, len(e.Builds), len(arches))
				}
				es = append(es, *e)
			}
			if len(es) == 0 {
				return nil, errors.New("no versions found")
			}
			return es, nil
		})
	}
	wg.Wait()
	// nothing a server would refuse goes any further
	good := out[:0]
	for _, e := range out {
		if err := e.list().Check(); err != nil {
			bad[e.Key] = err
			continue
		}
		good = append(good, e)
	}
	sort.Slice(good, func(i, j int) bool { return good[i].Key < good[j].Key })
	return good, bad
}

// look decides what to test: of the versions that waited long enough and
// didn't keep failing with this Project OWN, the newest of each app.
func look(l *applist.List, st *state, found []entry, bad map[string]error, own string, skipWait []string, now time.Time) plan {
	p := plan{Own: own}
	for _, e := range found {
		have, ok := listed(l, e.Key)
		if ok && (e.same(have) || applist.Newer(e.Version, have.Version)) {
			continue // listed already, or older than what's listed
		}
		known := false
		for i, w := range st.Waiting {
			if w.Key != e.Key || w.Version != e.Version {
				continue
			}
			known = true
			if !w.same(e) {
				// the same version with other files: what was seen first
				// can't be trusted, and nor can this until it has waited
				st.Waiting[i] = waiting{entry: e, Seen: now}
			}
		}
		if !known {
			st.Waiting = append(st.Waiting, waiting{entry: e, Seen: now})
		}
	}
	// what's in the list by now, or older than it, isn't waiting any more
	st.Waiting = slices.DeleteFunc(st.Waiting, func(w waiting) bool {
		have, ok := listed(l, w.Key)
		return ok && (w.same(have) || applist.Newer(w.Version, have.Version))
	})
	if st.Trouble == nil {
		st.Trouble = map[string]trouble{}
	}
	for key := range st.Trouble {
		if bad[key] == nil {
			delete(st.Trouble, key)
		}
	}
	for key, err := range bad {
		t, ok := st.Trouble[key]
		if !ok {
			t.Since = now
		}
		t.Why = err.Error()
		st.Trouble[key] = t
	}
	best := map[string]waiting{}
	for _, w := range st.Waiting {
		_, name, _ := strings.Cut(w.Key, "/")
		waited := noWait[w.Key] || !now.Before(w.Seen.Add(waitFor)) ||
			slices.ContainsFunc(skipWait, func(x string) bool { return x == "all" || x == name || x == w.Key })
		held := w.Fails >= tries && w.FailedOn == own
		if !waited || held {
			continue
		}
		if b, ok := best[w.Key]; !ok || applist.Newer(b.Version, w.Version) {
			best[w.Key] = w
		}
	}
	for key, w := range best {
		kind, name, _ := strings.Cut(key, "/")
		have, _ := listed(l, key)
		for _, arch := range arches {
			if kind != "runtime" && arch != "amd64" {
				continue // its image, or its PHP files, are made for both alike
			}
			p.Tests = append(p.Tests, test{
				ID:  regexp.MustCompile(`[^a-z0-9.]+`).ReplaceAllString(key, "-") + "-" + arch,
				Key: key, Kind: kind, Name: name, Arch: arch, From: have.Version, To: w.Version,
				Runner: map[string]string{"amd64": "ubuntu-24.04", "arm64": "ubuntu-24.04-arm"}[arch],
			})
		}
	}
	sort.Slice(p.Tests, func(i, j int) bool { return p.Tests[i].ID < p.Tests[j].ID })
	return p
}

// record puts what passed on every machine it was tried on into the list,
// and remembers what didn't. It says whether the list changed.
func record(l *applist.List, st *state, p plan, results map[string]result, now time.Time) bool {
	changed := false
	passed, why := map[string]bool{}, map[string]string{}
	for _, t := range p.Tests {
		if _, ok := passed[t.Key]; !ok {
			passed[t.Key] = true
		}
		if r, ok := results[t.ID]; !ok || !r.OK {
			passed[t.Key] = false
			why[t.Key] = t.Arch + ": " + r.Why
			if !ok {
				why[t.Key] = t.Arch + ": the test didn't finish"
			}
		}
	}
	version := map[string]string{}
	for _, t := range p.Tests {
		version[t.Key] = t.To
	}
	for i := range st.Waiting {
		w := &st.Waiting[i]
		ok, tested := passed[w.Key]
		if !tested || w.Version != version[w.Key] {
			continue
		}
		if !ok {
			if w.FailedOn != p.Own {
				w.Fails = 0 // a newer Project OWN: count again
			}
			w.Fails++
			w.FailedOn, w.Why = p.Own, why[w.Key]
			continue
		}
		minOwn := ""
		if w.FailedOn != "" && w.FailedOn != p.Own {
			// it didn't work before this release: older servers keep the
			// version before it
			minOwn = strings.TrimPrefix(p.Own, "v")
		}
		w.addTo(l, minOwn)
		changed = true
	}
	if changed {
		l.Made = now.UTC().Truncate(time.Second)
		st.Waiting = slices.DeleteFunc(st.Waiting, func(w waiting) bool {
			have, ok := listed(l, w.Key)
			return ok && !applist.Newer(have.Version, w.Version)
		})
	}
	return changed
}

// issues are what someone should look at, told once each.
func issues(st *state, own string, now time.Time) []map[string]string {
	var out []map[string]string
	for i := range st.Waiting {
		w := &st.Waiting[i]
		if w.Fails >= tries && w.FailedOn == own && !w.Told {
			w.Told = true
			out = append(out, map[string]string{
				"title": fmt.Sprintf("App list: %s %s doesn't pass its test", w.Key, w.Version),
				"body": fmt.Sprintf("The app list's workflow tried %s %s on a fresh server with Project OWN %s %d times, and it didn't work, so servers stay on the version before it.\n\nWhat went wrong the last time:\n\n```\n%s\n```\n\n"+
					"It's tried again with the next Project OWN release, and its next version is tried as usual.", w.Key, w.Version, own, w.Fails, w.Why),
			})
		}
	}
	keys := make([]string, 0, len(st.Trouble))
	for k := range st.Trouble {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t := st.Trouble[k]
		if t.Told || now.Before(t.Since.Add(troubleFor)) {
			continue
		}
		t.Told = true
		st.Trouble[k] = t
		out = append(out, map[string]string{
			"title": fmt.Sprintf("App list: %s's newest version can't be read", k),
			"body": fmt.Sprintf("Since %s, the app list's workflow can't find %s's newest version, so servers stay on the one in the list:\n\n```\n%s\n```\n\nIts makers' release page may have changed; tools/applist reads it.",
				t.Since.Format("2 January 2006"), k, t.Why),
		})
	}
	return out
}

// --- files ---

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "applist:", err)
		os.Exit(1)
	}
}

func readJSON(path string, v any) bool {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	must(err)
	if err := json.Unmarshal(b, v); err != nil {
		must(fmt.Errorf("%s: %w", path, err))
	}
	return true
}

func writeJSON(path string, v any) {
	b, err := json.MarshalIndent(v, "", " ")
	must(err)
	must(os.MkdirAll(filepath.Dir(path), 0o755))
	must(os.WriteFile(path, append(b, '\n'), 0o644))
}

// readList reads a published list, its signature checked, or the one built
// in when there's none yet or it's older.
func readList(path string) *applist.List {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(os.Stderr, "No published list yet: starting from the one built in.")
		return applist.Builtin()
	}
	must(err)
	l, err := applist.Open(raw)
	must(err)
	if !l.Made.After(applist.Builtin().Made) {
		fmt.Fprintln(os.Stderr, "The list built in is newer than the published one: starting from it.")
		return applist.Builtin()
	}
	return l.Over(applist.Builtin()) // with anything only the built-in one has, such as a new app
}

func signingKey() ed25519.PrivateKey {
	block, _ := pem.Decode([]byte(os.Getenv("APP_LIST_SIGNING_KEY")))
	if block == nil {
		must(errors.New("APP_LIST_SIGNING_KEY isn't set to a private key"))
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	must(err)
	key, ok := k.(ed25519.PrivateKey)
	if !ok {
		must(errors.New("APP_LIST_SIGNING_KEY isn't an Ed25519 key"))
	}
	return key
}

var titles = map[string]string{
	"php/wordpress": "WordPress", "php/wp-cli": "wp-cli", "php/joomla": "Joomla", "php/mediawiki": "MediaWiki", "php/nextcloud": "Nextcloud",
	"php/drupal": "Drupal", "php/matomo": "Matomo", "php/venturi": "Venturi",
	"docker/roundcube": "Roundcube", "docker/minecraft-java": "Minecraft: Java Edition (its server image)", "docker/minecraft-bedrock": "Minecraft: Bedrock Edition (its server image)",
	"docker/uptime-kuma": "Uptime Kuma", "docker/vaultwarden": "Vaultwarden", "docker/code-server": "code-server", "docker/jellyfin": "Jellyfin",
	"docker/n8n": "n8n", "docker/forgejo": "Forgejo", "docker/nextcloud": "Nextcloud", "docker/onlyoffice": "OnlyOffice Docs",
	"docker/paperless-ngx": "Paperless-ngx", "docker/immich": "Immich",
	"runtime/node": "Node.js", "runtime/python": "Python", "runtime/ruby": "Ruby", "runtime/bun": "Bun", "runtime/deno": "Deno", "runtime/go": "Go", "runtime/java": "Java",
}

// table is a list for people: its release notes.
func table(l *applist.List, st *state) string {
	var b strings.Builder
	part := func(title string, rows []string) {
		sort.Slice(rows, func(i, j int) bool { return strings.ToLower(rows[i]) < strings.ToLower(rows[j]) })
		fmt.Fprintf(&b, "**%s**\n\n| | Version |\n|---|---|\n%s\n", title, strings.Join(rows, ""))
	}
	var rows []string
	for app, bs := range l.PHP {
		rows = append(rows, fmt.Sprintf("| %s | %s |\n", titles["php/"+app], bs[0].Version))
	}
	part("One-click PHP apps", rows)
	rows = nil
	for app, bs := range l.Docker {
		rows = append(rows, fmt.Sprintf("| %s | %s |\n", titles["docker/"+app], bs[0].Version))
	}
	part("Docker apps", rows)
	lines := map[string][]string{}
	for _, r := range l.Runtimes {
		if v := lines[r.Runtime]; !slices.Contains(v, r.Version) {
			lines[r.Runtime] = append(v, r.Version)
		}
	}
	rows = nil
	for lang, vs := range lines {
		rows = append(rows, fmt.Sprintf("| %s | %s |\n", titles["runtime/"+lang], strings.Join(vs, ", ")))
	}
	part("Languages", rows)
	if st != nil && len(st.Waiting) > 0 {
		b.WriteString("**On their way**\n\n")
		for _, w := range st.Waiting {
			key, line, _ := strings.Cut(w.Key, "@")
			title := titles[key]
			if line != "" {
				title += " " + line
			}
			switch {
			case w.Fails > 0:
				fmt.Fprintf(&b, "- %s %s: didn't pass its test yet (tried %d times)\n", title, w.Version, w.Fails)
			default:
				fmt.Fprintf(&b, "- %s %s: seen %s\n", title, w.Version, w.Seen.Format("2 January 2006"))
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

func main() {
	if len(os.Args) < 2 {
		must(errors.New("look, record, seal, builtin or show"))
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	listFile := fs.String("list", "app-list.txt", "the published list")
	stateFile := fs.String("state", "app-list-state.json", "what the last run remembered")
	out := fs.String("out", "out", "the folder to write to")
	own := fs.String("own", "", "the Project OWN release the tests run with")
	skip := fs.String("now", "", "apps that don't wait this time, separated by spaces (all: every one)")
	results := fs.String("results", "results", "the folder with the tests' results")
	fresh := fs.Bool("fresh", false, "take the newest versions as they are, untested")
	fs.Parse(os.Args[2:])
	now := time.Now().UTC()

	switch os.Args[1] {
	case "look":
		l := readList(*listFile)
		var st state
		readJSON(*stateFile, &st)
		found, bad := find(l)
		for k, err := range bad {
			fmt.Printf("::warning title=%s::%s\n", k, strings.ReplaceAll(err.Error(), "\n", " "))
		}
		if len(found) == 0 {
			must(errors.New("nothing could be read; is the network there?"))
		}
		p := look(l, &st, found, bad, *own, strings.Fields(*skip), now)
		writeJSON(filepath.Join(*out, "plan.json"), p)
		writeJSON(filepath.Join(*out, "state.json"), st)
		for _, t := range p.Tests {
			for _, w := range st.Waiting {
				if w.Key == t.Key && w.Version == t.To {
					writeJSON(filepath.Join(*out, "tests", t.ID+".json"), w.list())
				}
			}
			fmt.Printf("to test: %s %s -> %s (%s)\n", t.Key, t.From, t.To, t.Arch)
		}
		for _, w := range st.Waiting {
			fmt.Printf("waiting: %s %s, seen %s, failed %d times\n", w.Key, w.Version, w.Seen.Format(time.RFC3339), w.Fails)
		}
		if f := os.Getenv("GITHUB_OUTPUT"); f != "" {
			tests := p.Tests
			if tests == nil {
				tests = []test{}
			}
			m, _ := json.Marshal(map[string]any{"include": tests})
			fh, err := os.OpenFile(f, os.O_APPEND|os.O_WRONLY, 0)
			must(err)
			fmt.Fprintf(fh, "matrix=%s\ncount=%d\n", m, len(tests))
			must(fh.Close())
		}

	case "record":
		l := readList(*listFile)
		var st, before state
		readJSON(*stateFile, &before)
		readJSON(filepath.Join(*out, "state.json"), &st)
		var p plan
		readJSON(filepath.Join(*out, "plan.json"), &p)
		res := map[string]result{}
		files, _ := filepath.Glob(filepath.Join(*results, "*.json"))
		for _, f := range files {
			var r result
			readJSON(f, &r)
			res[r.ID] = r
		}
		changed := record(l, &st, p, res, now)
		is := issues(&st, *own, now)
		if changed {
			writeJSON(filepath.Join(*out, "app-list.json"), l)
		}
		writeJSON(filepath.Join(*out, "app-list-state.json"), st)
		if is == nil {
			is = []map[string]string{}
		}
		writeJSON(filepath.Join(*out, "issues.json"), is)
		must(os.WriteFile(filepath.Join(*out, "notes.md"), []byte(table(l, &st)), 0o644))
		a, _ := json.Marshal(before)
		b, _ := json.Marshal(st)
		if f := os.Getenv("GITHUB_OUTPUT"); f != "" {
			fh, err := os.OpenFile(f, os.O_APPEND|os.O_WRONLY, 0)
			must(err)
			fmt.Fprintf(fh, "changed=%t\nstate=%t\n", changed, !bytes.Equal(a, b))
			must(fh.Close())
		}
		fmt.Printf("the list changed: %t\n", changed)

	case "seal":
		var l applist.List
		if !readJSON(filepath.Join(*out, "app-list.json"), &l) {
			must(errors.New("there's no new list to sign"))
		}
		raw, err := applist.Seal(&l, signingKey())
		must(err)
		// read it back as a server would, before anyone else does
		if _, err := applist.Open(raw); err != nil {
			must(fmt.Errorf("servers would refuse it (is internal/applist/key.pem this key's public half?): %w", err))
		}
		must(os.WriteFile(filepath.Join(*out, "app-list.txt"), raw, 0o644))
		fmt.Printf("signed %s (%d bytes)\n", l.Made.Format(time.RFC3339), len(raw))

	case "builtin":
		l := &applist.List{SafeFrom: applist.Builtin().SafeFrom}
		if *fresh {
			found, bad := find(applist.Builtin())
			for k, err := range bad {
				must(fmt.Errorf("%s: %w", k, err))
			}
			for _, e := range found {
				e.addTo(l, "")
			}
			l = l.Over(applist.Builtin())
			l.Made = now.Truncate(time.Second)
		} else {
			l = readList(*listFile)
		}
		must(l.Check())
		writeJSON("internal/applist/builtin.json", l)
		fmt.Print(table(l, nil))

	case "show":
		fmt.Print(table(readList(*listFile), nil))

	default:
		must(fmt.Errorf("there's no %q", os.Args[1]))
	}
}
