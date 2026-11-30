package helper

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/projectownhq/own/internal/ols"
)

func TestAppUnit(t *testing.T) {
	s := ols.Site{ID: "abc123def456", Domain: "api.example.com", Kind: "node", ProxyPort: 30001, SysUser: "own_abc123def456"}
	u := appUnit(s)
	for _, want := range []string{
		"User=own_abc123def456", "Environment=PORT=30001", "Environment=HOST=127.0.0.1",
		"WorkingDirectory=/srv/own/sites/api.example.com/public", "EnvironmentFile=-/etc/own/app-env/abc123def456.env",
		"ExecStart=/bin/bash /etc/own/app-start/abc123def456.sh", "Restart=always",
		"NoNewPrivileges=yes", "ProtectSystem=strict", "ReadWritePaths=/srv/own/sites/api.example.com", "CapabilityBoundingSet=",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("unit lacks %q:\n%s", want, u)
		}
	}
	sc := startScript(s, "  npm start  ")
	if !strings.Contains(sc, "cd /srv/own/sites/api.example.com/public || exit 1\nexec npm start\n") {
		t.Errorf("start script:\n%s", sc)
	}
	py := ols.Site{ID: "abc123def456", Domain: "py.example.com", Kind: "python", ProxyPort: 30002, SysUser: "own_abc123def456"}
	if !strings.Contains(appUnit(py), "Environment=PATH=/srv/own/sites/py.example.com/venv/bin:") || !strings.HasPrefix(sitePath(py), "/srv/own/sites/py.example.com/venv/bin:") {
		t.Error("a Python app doesn't use its own environment first")
	}
}

func TestCheckStart(t *testing.T) {
	for _, ok := range []string{"npm start", "node server.js", "gunicorn --bind 127.0.0.1:$PORT app:app", `python app.py --name "x y"`} {
		if err := CheckStart(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "   ", "npm start\nrm -rf /", "a\x00b", strings.Repeat("x", 501)} {
		if CheckStart(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestAppEnv(t *testing.T) {
	env := map[string]string{"DATABASE_URL": `mysql://u:p@localhost/db`, "QUOTE": `say "hi" \ bye`, "DOLLAR": "$HOME stays", "EMPTY": ""}
	text, err := formatAppEnv(env)
	if err != nil {
		t.Fatal(err)
	}
	back := parseAppEnv(text)
	for k, v := range env {
		if back[k] != v {
			t.Errorf("%s: %q came back as %q\n%s", k, v, back[k], text)
		}
	}
	for _, bad := range []map[string]string{
		{"PORT": "80"},                 // set by Project OWN
		{"BAD-NAME": "x"},              // not a name
		{"X": "line1\nline2"},          // breaks the file
		{"1ST": "x"},                   // can't start with a digit
		{"PATH": "/tmp/evil:/usr/bin"}, // set by Project OWN
	} {
		if _, err := formatAppEnv(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestUnzip(t *testing.T) {
	dir := t.TempDir()
	zpath := filepath.Join(dir, "a.zip")
	f, _ := os.Create(zpath)
	z := zip.NewWriter(f)
	for name, body := range map[string]string{"bun-linux-x64/bun": "#!bin", "bun-linux-x64/README.md": "hi"} {
		w, _ := z.Create(name)
		w.Write([]byte(body))
	}
	z.Close()
	f.Close()
	out := filepath.Join(dir, "out")
	os.MkdirAll(out, 0o755)
	if err := unzip(zpath, out, 1); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(out, "bun")); err != nil || st.Mode()&0o111 == 0 {
		t.Errorf("bun = %v, %v (it must be runnable)", st, err)
	}
	// a name that climbs out of the folder is refused
	evil := filepath.Join(dir, "evil.zip")
	f, _ = os.Create(evil)
	z = zip.NewWriter(f)
	w, _ := z.Create("x/../../escaped")
	w.Write([]byte("no"))
	z.Close()
	f.Close()
	if err := unzip(evil, out, 0); err == nil {
		t.Error("a zip slip was unpacked")
	}
}
