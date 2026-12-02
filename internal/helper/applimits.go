package helper

// Catalogue apps' containers in their site user's slice, so the site's
// limits hold the app (all its containers together, the database too) and
// its use is counted with the site's. Docker starts each container in the
// slice its compose file names (cgroup_parent), when it hands cgroups to
// systemd, as it does on cgroups v2; a second compose file of Project
// OWN's names the slice for every service, so the app's own stays as the
// catalogue (or you) wrote it.

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
)

// appSliceFile is the compose file, next to the app's, that puts its
// containers in the slice.
const appSliceFile = "compose.own.yaml"

var serviceRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)

// dockerSlices says whether Docker can start containers in a systemd slice.
func dockerSlices(ctx context.Context) bool {
	r, err := sysx.Run(ctx, 30*time.Second, nil, "docker", "info", "--format", "{{.CgroupDriver}}")
	return err == nil && strings.TrimSpace(r.Output) == "systemd"
}

// appSliceCompose is the compose file that puts every service of the app
// in the slice ("" when it can't be: no cgroups v2, no site user, or a
// Docker that keeps cgroups to itself).
func appSliceCompose(ctx context.Context, id, sysUser string) string {
	if sysUser == "" || !cgroupsReady() {
		return ""
	}
	u, err := user.Lookup(sysUser)
	if err != nil || !dockerSlices(ctx) {
		return ""
	}
	dir := appDir(id)
	// the app's own services, from its compose file alone
	r, err := sysx.Run(ctx, 30*time.Second, nil, "docker", "compose", "--project-name", "own-"+id, "--project-directory", dir,
		"-f", filepath.Join(dir, "compose.yaml"), "config", "--services")
	if err != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Written by Project OWN: the app's containers run in its site's slice, held to the site's limits.\nservices:\n")
	n := 0
	for _, svc := range strings.Fields(r.Output) {
		if !serviceRe.MatchString(svc) {
			continue
		}
		fmt.Fprintf(&b, "  %q:\n    cgroup_parent: %s\n", svc, userSlice(u.Uid))
		n++
	}
	if n == 0 {
		return ""
	}
	return b.String()
}

// placeApp writes (or removes) the app's slice compose file, and says
// whether it changed: its containers move at their next start.
func placeApp(ctx context.Context, id, sysUser string) bool {
	p := filepath.Join(appDir(id), appSliceFile)
	want := appSliceCompose(ctx, id, sysUser)
	cur, err := os.ReadFile(p)
	if want == "" {
		if err != nil {
			return false
		}
		return os.Remove(p) == nil
	}
	if err == nil && string(cur) == want {
		return false
	}
	return writeFileAtomic(p, []byte(want), 0o600) == nil
}

// placeLimitedApps moves the apps of sites with limits into their slices
// (installed before apps went there, they run outside it): one restart.
func placeLimitedApps(ctx context.Context, sites []ols.Site, log *logBuf) {
	for _, s := range sites {
		if s.App == "" || !s.Limits.Any() || s.Validate() != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(appDir(s.App), "compose.yaml")); err != nil {
			continue
		}
		if !placeApp(ctx, s.App, s.SysUser) {
			if !fileExists(filepath.Join(appDir(s.App), appSliceFile)) {
				log.Printf("%s's limits can't hold its app: this server's Docker doesn't hand its containers' cgroups to systemd", s.Domain)
			}
			continue
		}
		if r, err := compose(ctx, s.App, 15*time.Minute, "up", "--detach", "--remove-orphans"); err != nil {
			log.Printf("couldn't restart %s's app so its limits apply to it: %s", s.Domain, sysx.Tail(r.Output, 2))
			continue
		}
		log.Printf("Restarted %s's app so its limits apply to it", s.Domain)
	}
}
