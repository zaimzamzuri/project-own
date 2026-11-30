package helper

// OpenLiteSpeed reads a site's .htaccess files only when it starts or
// restarts, so a rule that a WordPress plugin writes, or that someone
// uploads over SFTP, would wait for the next change made in the panel.
// While OpenLiteSpeed is the web server, the helper looks at every site's
// .htaccess files every 15 seconds and, when one appears, changes or goes
// away, restarts OpenLiteSpeed gracefully (visits in progress finish; none
// are dropped). Apache reads .htaccess on every visit; Nginx never does.

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/sysx"
)

// htaccessDepth is how deep under a site's public folder .htaccess files are
// looked for: the folder itself and two levels down (WordPress keeps its own
// in public/, public/wp-content/ and public/wp-content/uploads/).
const htaccessDepth = 2

var htaccessEvery = 15 * time.Second

type fileStamp struct {
	mod  time.Time
	size int64
}

// scanHtaccess finds the .htaccess files under each site's public folder.
func scanHtaccess(sitesRoot string) map[string]fileStamp {
	out := map[string]fileStamp{}
	sites, _ := filepath.Glob(filepath.Join(sitesRoot, "*", "public"))
	for _, pub := range sites {
		root, err := filepath.EvalSymlinks(pub) // a deploy's public is a link to the release in use
		if err != nil {
			continue
		}
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				rel, _ := filepath.Rel(root, p)
				if rel != "." && (strings.Count(rel, string(filepath.Separator)) >= htaccessDepth || d.Name() == "node_modules" || d.Name() == "vendor" || d.Name() == ".git") {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Name() == ".htaccess" {
				if fi, err := d.Info(); err == nil {
					out[pub+strings.TrimPrefix(p, root)] = fileStamp{fi.ModTime(), fi.Size()}
				}
			}
			return nil
		})
	}
	return out
}

// htaccessChanged says which .htaccess files differ between two scans.
func htaccessChanged(before, now map[string]fileStamp) []string {
	var changed []string
	for p, st := range now {
		if old, ok := before[p]; !ok || old != st {
			changed = append(changed, p)
		}
	}
	for p := range before {
		if _, ok := now[p]; !ok {
			changed = append(changed, p)
		}
	}
	return changed
}

// watchHtaccess runs until ctx ends.
func watchHtaccess(ctx context.Context) {
	var seen map[string]fileStamp
	tick := time.NewTicker(htaccessEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if activeWeb() != pkgs.OpenLiteSpeed || !olsInstalled() {
			seen = nil
			continue
		}
		now := scanHtaccess(ols.SitesRoot)
		if seen == nil { // the first look only takes note
			seen = now
			continue
		}
		changed := htaccessChanged(seen, now)
		seen = now
		if len(changed) == 0 {
			continue
		}
		// Not in the middle of another change to the web server.
		serial.Lock()
		_, err := sysx.Run(ctx, 2*time.Minute, nil, olsCtl, "restart")
		serial.Unlock()
		what := strings.TrimPrefix(changed[0], ols.SitesRoot+"/")
		if len(changed) > 1 {
			what += " and others"
		}
		if err != nil {
			logLine("A site's .htaccess changed (%s), but OpenLiteSpeed didn't restart to read it: %v", what, err)
		} else {
			logLine("A site's .htaccess changed (%s): OpenLiteSpeed restarted gracefully to read it", what)
		}
	}
}

// logLine writes to the helper's own log (the system journal).
func logLine(format string, a ...any) {
	l := &logBuf{}
	l.Printf(format, a...)
	os.Stderr.WriteString(l.String())
}
