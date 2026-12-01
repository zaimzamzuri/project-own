package helper

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/projectownhq/own/internal/ols"
)

func TestValidateDeploy(t *testing.T) {
	ok := DeploySpec{Site: ols.Site{}, Repo: "git@github.com:me/app.git", Branch: "main", WebDir: "public", Shared: []string{".env", "storage"}}
	if err := ValidateDeploy(ok); err != nil {
		t.Fatalf("good spec refused: %v", err)
	}
	for _, repo := range []string{"https://github.com/me/app.git", "ssh://git@git.example.com:2222/me/app.git", "git@gitlab.com:group/sub/app.git"} {
		d := ok
		d.Repo = repo
		if err := ValidateDeploy(d); err != nil {
			t.Errorf("repo %q refused: %v", repo, err)
		}
	}
	bad := []func(*DeploySpec){
		func(d *DeploySpec) { d.Repo = "https://user:secret@github.com/me/app.git" },
		func(d *DeploySpec) { d.Repo = "--upload-pack=touch /tmp/x" },
		func(d *DeploySpec) { d.Repo = "ext::sh -c touch% /tmp/pwned" },
		func(d *DeploySpec) { d.Repo = "file:///etc" },
		func(d *DeploySpec) { d.Branch = "--orphan" },
		func(d *DeploySpec) { d.Branch = "main..evil" },
		func(d *DeploySpec) { d.WebDir = "../.." },
		func(d *DeploySpec) { d.WebDir = "/etc" },
		func(d *DeploySpec) { d.WebDir = "public/../../x" },
		func(d *DeploySpec) { d.Shared = []string{"../../etc/passwd"} },
		func(d *DeploySpec) { d.Shared = []string{".git"} },
		func(d *DeploySpec) { d.Shared = []string{"/root"} },
		func(d *DeploySpec) { d.Build = strings.Repeat("x", 5000) },
	}
	for i, f := range bad {
		d := ok
		d.Shared = append([]string(nil), ok.Shared...)
		f(&d)
		if err := ValidateDeploy(d); err == nil {
			t.Errorf("bad spec %d accepted: %+v", i, d)
		}
	}
	for _, r := range []string{"20261129-120000", "20261129-120000-2", "before-git"} {
		if !releaseRe.MatchString(r) {
			t.Errorf("release %q refused", r)
		}
	}
	for _, r := range []string{"../x", "current", "20261129"} {
		if releaseRe.MatchString(r) {
			t.Errorf("release %q accepted", r)
		}
	}
}

// An app's build gets its settings on standard input: every value arrives
// exactly as written, with nothing in it run or expanded.
func TestBuildSettings(t *testing.T) {
	in := settingsInput(map[string]string{"SECRET_KEY_BASE": "abc", "DATABASE_URL": "mysql2://u:p@h/db", "TRICKY": `$(touch pwned) "q" 'a' \n $HOME`, "PATH": "/evil", "bad name": "x"})
	if in != "DATABASE_URL=mysql2://u:p@h/db\x00SECRET_KEY_BASE=abc\x00TRICKY=$(touch pwned) \"q\" 'a' \\n $HOME\x00" {
		t.Fatalf("settings input: %q", in)
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	cmd := exec.Command("bash", "-c", buildScript, dir, "/usr/bin/env")
	cmd.Stdin = strings.NewReader(in)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SECRET_KEY_BASE=abc\n", "DATABASE_URL=mysql2://u:p@h/db\n", "TRICKY=$(touch pwned) \"q\" 'a' \\n $HOME\n"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
		t.Error("a value was run")
	}
}
