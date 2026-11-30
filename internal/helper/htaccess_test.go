package helper

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func TestScanHtaccess(t *testing.T) {
	root := t.TempDir()
	put := func(p, s string) {
		t.Helper()
		full := filepath.Join(root, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// a WordPress site
	put("blog.example.com/public/.htaccess", "RewriteEngine On")
	put("blog.example.com/public/wp-content/.htaccess", "x")
	put("blog.example.com/public/wp-content/uploads/.htaccess", "x")
	put("blog.example.com/public/wp-content/uploads/2026/.htaccess", "too deep")
	put("blog.example.com/public/node_modules/.htaccess", "skipped")
	// a deployed site: public is a link to the release in use
	put("app.example.com/releases/1/public/.htaccess", "deployed")
	if err := os.Symlink(filepath.Join(root, "app.example.com/releases/1/public"), filepath.Join(root, "app.example.com/public")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	// .htaccess outside public isn't served
	put("blog.example.com/.htaccess", "not served")

	first := scanHtaccess(root)
	var got []string
	for p := range first {
		rel, _ := filepath.Rel(root, p)
		got = append(got, filepath.ToSlash(rel))
	}
	sort.Strings(got)
	want := []string{"app.example.com/public/.htaccess", "blog.example.com/public/.htaccess", "blog.example.com/public/wp-content/.htaccess", "blog.example.com/public/wp-content/uploads/.htaccess"}
	if len(got) != len(want) {
		t.Fatalf("found %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("found %v, want %v", got, want)
		}
	}
	if c := htaccessChanged(first, scanHtaccess(root)); len(c) != 0 {
		t.Errorf("nothing changed, but %v", c)
	}
	// a plugin rewrites the main one; another appears; one goes away
	put("blog.example.com/public/.htaccess", "RewriteEngine On\nRewriteRule ^old$ /new [R=301,L]")
	future := time.Now().Add(time.Minute)
	os.Chtimes(filepath.Join(root, "blog.example.com/public/.htaccess"), future, future)
	put("blog.example.com/public/shop/.htaccess", "new")
	os.Remove(filepath.Join(root, "blog.example.com/public/wp-content/.htaccess"))
	if c := htaccessChanged(first, scanHtaccess(root)); len(c) != 3 {
		t.Errorf("changes: %v", c)
	}
}
