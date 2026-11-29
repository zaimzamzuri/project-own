package helper

import (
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
