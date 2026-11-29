package helper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSiteLogTail(t *testing.T) {
	root := t.TempDir()
	logs := filepath.Join(root, "logs")
	os.Mkdir(logs, 0o750)
	var b strings.Builder
	for i := 1; i <= 300; i++ {
		b.WriteString("line " + strings.Repeat("x", i%7) + "\n")
	}
	b.WriteString("the last line\n")
	os.WriteFile(filepath.Join(logs, "error.log"), []byte(b.String()), 0o640)
	me := os.Getuid()

	got, err := siteLogTail(root, "error.log", me, 3)
	if err != nil || !strings.HasSuffix(got, "\nthe last line") || strings.Count(got, "\n") != 2 {
		t.Fatalf("tail: %q %v", got, err)
	}
	if _, err := siteLogTail(root, "access.log", me, 3); !os.IsNotExist(err) {
		t.Errorf("a missing log should be reported as missing: %v", err)
	}
	if _, err := siteLogTail(root, "error.log", me+1, 3); err == nil {
		t.Error("a logs folder that isn't the web server's was read")
	}

	// the site's user swaps its logs folder for a link to somewhere else
	secret := t.TempDir()
	os.WriteFile(filepath.Join(secret, "error.log"), []byte("secret\n"), 0o600)
	os.Rename(logs, logs+".old")
	os.Symlink(secret, logs)
	if got, err := siteLogTail(root, "error.log", me, 3); err == nil || strings.Contains(got, "secret") {
		t.Fatalf("followed a link to another folder: %q %v", got, err)
	}
	os.Remove(logs)
	os.Mkdir(logs, 0o750)
	os.Symlink(filepath.Join(secret, "error.log"), filepath.Join(logs, "error.log"))
	if got, err := siteLogTail(root, "error.log", me, 3); err == nil || strings.Contains(got, "secret") {
		t.Fatalf("followed a link to another file: %q %v", got, err)
	}
}

func TestTailLinesFromALongLog(t *testing.T) {
	f, _ := os.CreateTemp(t.TempDir(), "log")
	f.WriteString("a cut-off first line" + strings.Repeat("x", logReadBytes) + "\nsecond\nthird\n")
	fi, _ := f.Stat()
	if got := tailLines(f, fi.Size(), 5); got != "second\nthird" {
		t.Errorf("got %.40q", got)
	}
	if got := tailLines(f, fi.Size(), 1); got != "third" {
		t.Errorf("got %q", got)
	}
}

func TestNoLinks(t *testing.T) {
	base := t.TempDir()
	os.MkdirAll(filepath.Join(base, "top", "homedir", "public_html"), 0o755)
	if err := noLinks(filepath.Join(base, "top", "homedir", "public_html")); err != nil {
		t.Errorf("a plain folder: %v", err)
	}
	// a backup whose homedir is a link to / would have root copy /etc
	os.MkdirAll(filepath.Join(base, "evil"), 0o755)
	os.Symlink("/", filepath.Join(base, "evil", "homedir"))
	if err := noLinks(filepath.Join(base, "evil", "homedir", "etc")); err == nil {
		t.Error("a path through a link to / was accepted")
	}
	os.Symlink(filepath.Join(base, "top"), filepath.Join(base, "linked-top"))
	if _, err := readSmall(filepath.Join(base, "linked-top", "homedir", "x")); err == nil || !strings.Contains(err.Error(), "link") {
		t.Errorf("reading through a linked top folder: %v", err)
	}
}
