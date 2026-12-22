package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/projectownhq/own/internal/applist"
)

const sum = "8974c283700efacd0f8ee5eafcc66d7a1297515ab04fbfe978b25e30f8770257"

func n8n(v, digest string) entry {
	return entry{Key: "docker/n8n", Version: v, Docker: &applist.DockerBuild{Version: v,
		Images: map[string]string{"docker.io/n8nio/n8n": v + "@sha256:" + digest + sum[len(digest):]}}}
}

func venturi(v string) entry {
	return entry{Key: "php/venturi", Version: v, PHP: &applist.PHPBuild{Version: v, SHA256: sum,
		URL: "https://github.com/zaimzamzuri/venturi/releases/download/v" + v + "/venturi-" + v + ".zip"}}
}

func ids(p plan) string {
	var out []string
	for _, t := range p.Tests {
		out = append(out, t.ID+" "+t.From+">"+t.To)
	}
	return strings.Join(out, ", ")
}

func ok(p plan, good bool) map[string]result {
	out := map[string]result{}
	for _, t := range p.Tests {
		out[t.ID] = result{ID: t.ID, OK: good, Why: "it didn't start"}
	}
	return out
}

// TestARelease follows new versions from first sight into the list.
func TestARelease(t *testing.T) {
	l, st := &applist.List{}, &state{}
	n8n("1.0.0", "a").addTo(l, "")
	venturi("0.12.0").addTo(l, "")
	now := time.Date(2026, 12, 23, 6, 0, 0, 0, time.UTC)
	none := map[string]error{}

	p := look(l, st, []entry{n8n("1.0.0", "a"), venturi("0.12.0")}, none, "v0.32.0", nil, now)
	if len(p.Tests) != 0 || len(st.Waiting) != 0 {
		t.Fatalf("nothing is new: %s, %+v", ids(p), st.Waiting)
	}
	// a new n8n waits two days; a new Venturi doesn't
	p = look(l, st, []entry{n8n("1.1.0", "a"), venturi("0.13.0")}, none, "v0.32.0", nil, now)
	if ids(p) != "php-venturi-amd64 0.12.0>0.13.0" || len(st.Waiting) != 2 {
		t.Fatalf("%s, %+v", ids(p), st.Waiting)
	}
	if !record(l, st, p, ok(p, true), now) || l.PHP["venturi"][0].Version != "0.13.0" || len(st.Waiting) != 1 || !l.Made.Equal(now) {
		t.Fatalf("%+v %+v", l.PHP["venturi"], st.Waiting)
	}
	// unless it's asked for
	if p = look(l, st, nil, none, "v0.32.0", []string{"all"}, now); ids(p) != "docker-n8n-amd64 1.0.0>1.1.0" {
		t.Fatalf("with every app told not to wait: %s", ids(p))
	}
	if p = look(l, st, nil, none, "v0.32.0", []string{"n8n"}, now); ids(p) != "docker-n8n-amd64 1.0.0>1.1.0" {
		t.Errorf("asked for: %s", ids(p))
	}
	// a newer one meanwhile waits its own two days, and the first goes ahead
	day := 24 * time.Hour
	look(l, st, []entry{n8n("1.2.0", "a")}, none, "v0.32.0", nil, now.Add(day))
	p = look(l, st, []entry{n8n("1.2.0", "a")}, none, "v0.32.0", nil, now.Add(2*day))
	if ids(p) != "docker-n8n-amd64 1.0.0>1.1.0" {
		t.Fatalf("two days on: %s", ids(p))
	}
	record(l, st, p, ok(p, true), now.Add(2*day))
	p = look(l, st, []entry{n8n("1.2.0", "a")}, none, "v0.32.0", nil, now.Add(3*day))
	if ids(p) != "docker-n8n-amd64 1.1.0>1.2.0" {
		t.Fatalf("three days on: %s", ids(p))
	}
	record(l, st, p, ok(p, true), now.Add(3*day))
	if l.Docker["n8n"][0].Version != "1.2.0" || len(st.Waiting) != 0 {
		t.Fatalf("%+v %+v", l.Docker["n8n"], st.Waiting)
	}
	// a release its makers took back changes nothing here
	if p = look(l, st, []entry{n8n("1.1.0", "a")}, none, "v0.32.0", nil, now.Add(9*day)); len(p.Tests) != 0 || len(st.Waiting) != 0 {
		t.Errorf("taken back: %s", ids(p))
	}
	// the same version built again (a base image's security fix) is news
	look(l, st, []entry{n8n("1.2.0", "b")}, none, "v0.32.0", nil, now.Add(9*day))
	p = look(l, st, []entry{n8n("1.2.0", "b")}, none, "v0.32.0", nil, now.Add(11*day))
	if ids(p) != "docker-n8n-amd64 1.2.0>1.2.0" {
		t.Fatalf("built again: %s", ids(p))
	}
	record(l, st, p, ok(p, true), now.Add(11*day))
	if !strings.Contains(l.Docker["n8n"][0].Images["docker.io/n8nio/n8n"], "sha256:b") || len(l.Docker["n8n"]) != 1 || len(st.Waiting) != 0 {
		t.Errorf("%+v %+v", l.Docker["n8n"], st.Waiting)
	}
	// one that changes while it waits starts waiting again
	look(l, st, []entry{n8n("1.3.0", "c")}, none, "v0.32.0", nil, now.Add(12*day))
	p = look(l, st, []entry{n8n("1.3.0", "d")}, none, "v0.32.0", nil, now.Add(15*day))
	if len(p.Tests) != 0 || len(st.Waiting) != 1 || !st.Waiting[0].Seen.Equal(now.Add(15*day)) {
		t.Errorf("changed while waiting: %s %+v", ids(p), st.Waiting)
	}
}

// TestAFailure: a version that doesn't install stays out, is told about
// once, and comes back with the next Project OWN, for servers that have it.
func TestAFailure(t *testing.T) {
	l, st := &applist.List{}, &state{}
	n8n("1.0.0", "a").addTo(l, "")
	none := map[string]error{}
	now := time.Date(2026, 12, 23, 6, 0, 0, 0, time.UTC)
	look(l, st, []entry{n8n("2.0.0", "a")}, none, "v0.32.0", nil, now)
	now = now.Add(waitFor)
	for i := range tries {
		p := look(l, st, []entry{n8n("2.0.0", "a")}, none, "v0.32.0", nil, now)
		if len(p.Tests) != 1 {
			t.Fatalf("try %d: %s", i+1, ids(p))
		}
		res := ok(p, false)
		if i == 1 {
			res = nil // the machine went away: that counts too
		}
		if record(l, st, p, res, now) {
			t.Fatal("a version that failed went into the list")
		}
		if is := issues(st, "v0.32.0", now); len(is) != map[bool]int{true: 1, false: 0}[i == tries-1] {
			t.Fatalf("try %d: told %d times", i+1, len(is))
		}
	}
	if is := issues(st, "v0.32.0", now); len(is) != 0 {
		t.Error("told twice")
	}
	if p := look(l, st, []entry{n8n("2.0.0", "a")}, none, "v0.32.0", nil, now); len(p.Tests) != 0 {
		t.Errorf("still trying: %s", ids(p))
	}
	p := look(l, st, []entry{n8n("2.0.0", "a")}, none, "v0.33.0", nil, now)
	if len(p.Tests) != 1 {
		t.Fatal("a newer Project OWN didn't try again")
	}
	record(l, st, p, ok(p, true), now)
	if b := l.Docker["n8n"]; len(b) != 2 || b[0].Version != "2.0.0" || b[0].MinOwn != "0.33.0" || b[1].Version != "1.0.0" {
		t.Errorf("older servers should keep 1.0.0: %+v", b)
	}
	// one that fails and then passes with the same Project OWN needs no newer one
	l, st = &applist.List{}, &state{}
	n8n("1.0.0", "a").addTo(l, "")
	look(l, st, []entry{n8n("1.1.0", "a")}, none, "v0.32.0", nil, now)
	later := now.Add(waitFor)
	p = look(l, st, nil, none, "v0.32.0", nil, later)
	record(l, st, p, ok(p, false), later)
	p = look(l, st, nil, none, "v0.32.0", nil, later)
	record(l, st, p, ok(p, true), later)
	if b := l.Docker["n8n"]; len(b) != 1 || b[0].MinOwn != "" {
		t.Errorf("%+v", b)
	}
}

func TestBothProcessors(t *testing.T) {
	l, st := &applist.List{}, &state{}
	e := entry{Key: "runtime/bun@1", Version: "1.6.0"}
	for _, a := range arches {
		e.Builds = append(e.Builds, applist.RuntimeBuild{Runtime: "bun", Line: "1", Version: "1.6.0", Arch: a, SHA256: sum,
			URL: "https://github.com/oven-sh/bun/releases/download/bun-v1.6.0/" + a + ".zip", Format: "zip", Strip: 1, Bin: "."})
	}
	now := time.Now()
	look(l, st, []entry{e}, nil, "v0.32.0", nil, now.Add(-waitFor))
	p := look(l, st, []entry{e}, nil, "v0.32.0", nil, now)
	if ids(p) != "runtime-bun-1-amd64 >1.6.0, runtime-bun-1-arm64 >1.6.0" || p.Tests[1].Runner != "ubuntu-24.04-arm" {
		t.Fatal(ids(p))
	}
	res := ok(p, true)
	res["runtime-bun-1-arm64"] = result{ID: "runtime-bun-1-arm64", Why: "it crashed"}
	if record(l, st, p, res, now) || !strings.Contains(st.Waiting[0].Why, "arm64: it crashed") {
		t.Errorf("it passed on one processor only: %+v", st.Waiting)
	}
	if !record(l, st, p, ok(p, true), now) || len(l.Runtimes) != 2 {
		t.Errorf("%+v", l.Runtimes)
	}
}

func TestTrouble(t *testing.T) {
	st, now := &state{}, time.Now()
	bad := map[string]error{"php/matomo": errors.New("503")}
	look(&applist.List{}, st, nil, bad, "v0.32.0", nil, now)
	if is := issues(st, "v0.32.0", now); len(is) != 0 {
		t.Error("told at once")
	}
	look(&applist.List{}, st, nil, bad, "v0.32.0", nil, now.Add(troubleFor))
	if is := issues(st, "v0.32.0", now.Add(troubleFor)); len(is) != 1 || !strings.Contains(is[0]["title"], "matomo") {
		t.Errorf("%+v", is)
	}
	if is := issues(st, "v0.32.0", now.Add(troubleFor)); len(is) != 0 {
		t.Error("told twice")
	}
	if look(&applist.List{}, st, nil, nil, "v0.32.0", nil, now); len(st.Trouble) != 0 {
		t.Error("it's over, and still there")
	}
}

func TestEveryAppHasAFinder(t *testing.T) {
	l := applist.Builtin()
	for app := range l.PHP {
		if a := phpApps[app]; a.newest == nil || (a.phpFile == "") != (app == "wp-cli") {
			t.Errorf("php/%s", app)
		}
	}
	for app := range l.Docker {
		if dockerApps[app].tag == nil {
			t.Errorf("docker/%s", app)
		}
	}
	for _, b := range l.Runtimes {
		if languages[b.Runtime] == nil {
			t.Errorf("runtime/%s", b.Runtime)
		}
	}
	for key := range titles {
		if kind, name, _ := strings.Cut(key, "/"); (kind == "php" && phpApps[name].newest == nil) || (kind == "docker" && dockerApps[name].tag == nil) || (kind == "runtime" && languages[name] == nil) {
			t.Errorf("a title for %s", key)
		}
	}
	if s := table(l, nil); strings.Contains(s, "|  |") || !strings.Contains(s, "| Venturi |") || !strings.Contains(s, "| Node.js |") {
		t.Error(s)
	}
}

func TestMinPHP(t *testing.T) {
	files := map[string]string{"app-1.0/readme": "x", "app-1.0/lib/versioncheck.php": "<?php if (PHP_VERSION_ID < 80300) {", "app-1.0/index.php": "define('MIN', '8.4.1');"}
	var z, g bytes.Buffer
	zw := zip.NewWriter(&z)
	gz := gzip.NewWriter(&g)
	tw := tar.NewWriter(gz)
	for n, s := range files {
		w, _ := zw.Create(n)
		w.Write([]byte(s))
		tw.WriteHeader(&tar.Header{Name: "./" + n, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(s))})
		tw.Write([]byte(s))
	}
	zw.Close()
	tw.Close()
	gz.Close()
	id, ver := regexp.MustCompile(`PHP_VERSION_ID\s*<\s*(\d{5})`), regexp.MustCompile(`'MIN', '([\d.]+)'`)
	for name, b := range map[string][]byte{"a.zip": z.Bytes(), "a.tar.gz": g.Bytes()} {
		if v, err := minPHP(name, b, "lib/versioncheck.php", id); v != "8.3" || err != nil {
			t.Errorf("%s: %q %v", name, v, err)
		}
		if v, err := minPHP(name, b, "index.php", ver); v != "8.4" || err != nil {
			t.Errorf("%s: %q %v", name, v, err)
		}
		if _, err := minPHP(name, b, "gone.php", ver); err == nil {
			t.Errorf("%s: a file that isn't there", name)
		}
		if _, err := minPHP(name, b, "readme", ver); err == nil {
			t.Errorf("%s: a file that doesn't say", name)
		}
	}
}
