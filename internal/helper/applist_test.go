package helper

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/projectownhq/own/internal/applist"
	"github.com/projectownhq/own/internal/runtimes"
)

func act(t *testing.T, name, args string) (any, error) {
	t.Helper()
	return actions[name](context.Background(), json.RawMessage(args), &logBuf{})
}

func TestAppListRefresh(t *testing.T) {
	dir := t.TempDir()
	s, o, u := applist.SignedFile, applist.OwnFile, appListURL
	applist.SignedFile, applist.OwnFile = filepath.Join(dir, "app-list.txt"), filepath.Join(dir, "app-list.json")
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	keyBack := applist.UseKey(pub)
	defer func() { applist.SignedFile, applist.OwnFile, appListURL = s, o, u; keyBack() }()

	made := time.Now().UTC().Truncate(time.Second)
	raw, err := applist.Seal(&applist.List{Made: made, PHP: map[string][]applist.PHPBuild{"wordpress": {{Version: "99.1",
		URL: "https://wordpress.org/wordpress-99.1.tar.gz", SHA256: strings.Repeat("a", 64)}}}}, priv)
	if err != nil {
		t.Fatal(err)
	}
	answer, status := raw, 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status); w.Write(answer) }))
	defer srv.Close()
	appListURL = srv.URL

	if out, _ := act(t, "applist.status", ""); out.(AppList).From != applist.FromProgram {
		t.Errorf("before: %+v", out)
	}
	for range 2 { // the same list again is fine
		out, err := act(t, "applist.refresh", "")
		if err != nil || out.(AppList).From != applist.FromSigned || !out.(AppList).Made.Equal(made) {
			t.Fatalf("refresh: %+v, %v", out, err)
		}
	}
	if b, _ := applist.Current().PHPBuild("wordpress"); b.Version != "99.1" {
		t.Errorf("WordPress is still %s", b.Version)
	}
	answer = append([]byte("x"), raw...)
	if _, err := act(t, "applist.refresh", ""); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Errorf("a changed list: %v", err)
	}
	answer, status = nil, 404
	if _, err := act(t, "applist.refresh", ""); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("no list there: %v", err)
	}
	if b, _ := applist.Current().PHPBuild("wordpress"); b.Version != "99.1" {
		t.Errorf("a failed refresh changed the list: %s", b.Version)
	}
}

// fakeBun is a build of Bun whose program is a shell script.
func fakeBun(t *testing.T, version, script string) runtimes.Build {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	h := &zip.FileHeader{Name: "bun-linux/bun"}
	h.SetMode(0o755)
	w, _ := z.CreateHeader(h)
	w.Write([]byte("#!/bin/sh\n" + script + "\n"))
	z.Close()
	sum := sha256.Sum256(buf.Bytes())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(buf.Bytes()) }))
	t.Cleanup(srv.Close)
	return runtimes.Build{RuntimeBuild: applist.RuntimeBuild{Runtime: "bun", Line: "1", Version: version, Arch: runtimes.Arch(),
		URL: srv.URL + "/bun.zip", SHA256: hex.EncodeToString(sum[:]), Format: "zip", Strip: 1, Bin: "."}}
}

func TestRuntimeUpdates(t *testing.T) {
	root := runtimes.Root
	runtimes.Root = t.TempDir()
	defer func() { runtimes.Root = root }()
	ctx, log := context.Background(), &logBuf{}
	offer := func(b runtimes.Build) {
		t.Cleanup(applist.Use(&applist.List{Runtimes: []applist.RuntimeBuild{b.RuntimeBuild}}))
	}
	here := func(version, newer string) {
		t.Helper()
		l := runtimesHere()
		if len(l) != 1 || l[0].Version != version || l[0].Newer != newer {
			t.Errorf("here: %+v, not %s (newer: %q)", l, version, newer)
		}
	}

	one := fakeBun(t, "1.3.9", "echo 1.3.9")
	offer(one)
	if l := runtimesHere(); len(l) != 0 {
		t.Errorf("nothing's here yet: %+v", l)
	}
	if _, err := updateRuntime(ctx, one, nil, log); err == nil {
		t.Error("updated a version that isn't here")
	}
	if err := ensureRuntime(ctx, one, log); err != nil {
		t.Fatal(err)
	}
	here("1.3.9", "")

	// A newer one in the list changes nothing until someone asks for it.
	two := fakeBun(t, "1.3.10", "echo 1.3.10")
	offer(two)
	if err := ensureRuntime(ctx, two, log); err != nil {
		t.Fatal(err)
	}
	here("1.3.9", "1.3.10")
	if _, err := updateRuntime(ctx, two, nil, log); err != nil {
		t.Fatal(err)
	}
	here("1.3.10", "")

	// An older one in the list isn't taken.
	offer(one)
	if _, err := updateRuntime(ctx, one, nil, log); err != nil {
		t.Fatal(err)
	}
	here("1.3.10", "")

	// One that doesn't run here leaves the one from before in place.
	bad := fakeBun(t, "1.4.0", "echo 'GLIBC_2.99 not found' >&2; exit 1")
	offer(bad)
	if _, err := updateRuntime(ctx, bad, nil, log); err == nil || !strings.Contains(err.Error(), "GLIBC_2.99") || !strings.Contains(err.Error(), "1.3.10 is still there") {
		t.Errorf("a build that doesn't run: %v", err)
	}
	here("1.3.10", "1.4.0")
	if left, _ := filepath.Glob(filepath.Join(runtimes.Root, "*")); len(left) != 1 {
		t.Errorf("left behind: %v", left)
	}
}
