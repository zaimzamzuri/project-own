package helper

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/projectownhq/own/internal/phpapps"
)

func TestPlacePHPApp(t *testing.T) {
	mk := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	there := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	site := func() (root, docroot string) {
		root = filepath.Join(t.TempDir(), "shop.example.com")
		docroot = filepath.Join(root, "public")
		mk(filepath.Join(docroot, "index.html")) // the welcome page
		os.MkdirAll(filepath.Join(root, "logs"), 0o750)
		os.MkdirAll(filepath.Join(root, "tmp"), 0o700)
		return root, docroot
	}
	venturiFiles := []string{"venturi", ".htaccess", "app/boot.php", "storage/.gitignore", "public/index.php", "public/.htaccess", "public/media/.gitignore"}
	vt, _, err := phpapps.Get("venturi")
	if err != nil {
		t.Fatal(err)
	}

	// Venturi: public/ into the public folder, the rest beside it
	root, docroot := site()
	tmp := filepath.Join(root, ".own-unpack")
	for _, f := range venturiFiles {
		mk(filepath.Join(tmp, f))
	}
	placed, err := placePHPApp(vt, "shop.example.com", root, docroot, tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"venturi", ".htaccess", "app/boot.php", "storage/.gitignore", "public/index.php", "public/.htaccess", "public/media/.gitignore", "logs", "tmp"} {
		if !there(filepath.Join(root, p)) {
			t.Errorf("%s isn't in place", p)
		}
	}
	if there(filepath.Join(docroot, "index.html")) || there(filepath.Join(docroot, "public")) {
		t.Error("the welcome page goes, and public/ isn't nested")
	}
	want := []string{docroot, filepath.Join(root, ".htaccess"), filepath.Join(root, "app"), filepath.Join(root, "storage"), filepath.Join(root, "venturi")}
	slices.Sort(placed)
	slices.Sort(want)
	if !slices.Equal(placed, want) {
		t.Errorf("placed %v, want %v (never the site's logs or tmp)", placed, want)
	}

	// a site folder that already has one of Venturi's names: refused before anything moves
	root, docroot = site()
	mk(filepath.Join(root, "storage", "mine.txt"))
	tmp = filepath.Join(root, ".own-unpack")
	for _, f := range venturiFiles {
		mk(filepath.Join(tmp, f))
	}
	if _, err := placePHPApp(vt, "shop.example.com", root, docroot, tmp); err == nil || !strings.Contains(err.Error(), "already has storage") {
		t.Errorf("an existing storage folder: %v", err)
	}
	if !there(filepath.Join(docroot, "index.html")) || there(filepath.Join(root, "venturi")) {
		t.Error("nothing moves when it's refused")
	}

	// a download that isn't Venturi, or that carries a name the site keeps
	root, docroot = site()
	tmp = filepath.Join(root, ".own-unpack")
	mk(filepath.Join(tmp, "public", "index.php"))
	if _, err := placePHPApp(vt, "shop.example.com", root, docroot, tmp); err == nil {
		t.Error("a zip without the venturi command")
	}
	mk(filepath.Join(tmp, "venturi"))
	mk(filepath.Join(tmp, "logs", "x"))
	if _, err := placePHPApp(vt, "shop.example.com", root, docroot, tmp); err == nil || !strings.Contains(err.Error(), "logs") {
		t.Errorf("a zip with logs/: %v", err)
	}

	// any other app goes into the public folder whole
	wp, _, _ := phpapps.Get("wordpress")
	root, docroot = site()
	tmp = filepath.Join(root, ".own-unpack")
	mk(filepath.Join(tmp, "wp-includes", "version.php"))
	mk(filepath.Join(tmp, "index.php"))
	placed, err = placePHPApp(wp, "shop.example.com", root, docroot, tmp)
	if err != nil || len(placed) != 1 || placed[0] != docroot || !there(filepath.Join(docroot, "wp-includes", "version.php")) || there(filepath.Join(docroot, "index.html")) {
		t.Errorf("wordpress: %v %v", placed, err)
	}
}
