package helper

import (
	"archive/zip"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	// A Ruby app: its own gems first in PATH, GEM_HOME in its folder, Rails
	// and Rack in production; the same for its build commands. Other kinds
	// get none of it.
	rb := ols.Site{ID: "abc123def456", Domain: "rb.example.com", Kind: "ruby", Runtime: "ruby@3.4", ProxyPort: 30003, SysUser: "own_abc123def456"}
	ru := appUnit(rb)
	for _, want := range []string{
		"Environment=PATH=/srv/own/sites/rb.example.com/gems/bin:/opt/own/runtimes/ruby-3.4/bin:",
		"Environment=GEM_HOME=/srv/own/sites/rb.example.com/gems\n", "Environment=RAILS_ENV=production\n",
		"Environment=RACK_ENV=production\n", "Environment=RAILS_LOG_TO_STDOUT=1\n",
	} {
		if !strings.Contains(ru, want) {
			t.Errorf("Ruby unit lacks %q:\n%s", want, ru)
		}
	}
	if !strings.HasPrefix(sitePath(rb), "/srv/own/sites/rb.example.com/gems/bin:") || len(runtimeEnv(rb)) == 0 {
		t.Error("a Ruby app's build commands don't get its gems")
	}
	if strings.Contains(u, "GEM_HOME") || runtimeEnv(s) != nil {
		t.Error("a Node.js app got Ruby's settings")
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

func TestWaitPortsFree(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	// held: not free (the check listens on every address, so it can't bind either)
	if waitPortsFree(context.Background(), []int{port}, 300*time.Millisecond) {
		t.Error("a port in use was reported free")
	}
	go func() { time.Sleep(200 * time.Millisecond); l.Close() }()
	if !waitPortsFree(context.Background(), []int{port}, 3*time.Second) {
		t.Error("a port let go wasn't noticed")
	}
}
