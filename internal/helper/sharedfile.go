package helper

// A deployed site's kept files (its .env, wp-config.php...), read and
// written from the panel and the API, so OWN DevKit can set a new site up
// before its first deploy. Only text files in the site's shared folder, by
// a relative path; read and written as the site's own user, so a link
// planted there leads nowhere the site couldn't already reach.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
)

// well under what sysx keeps of a command's output (64 KB); a .env or
// wp-config.php is a few KB
const maxSharedFile = 48 << 10

func init() {
	register("deploy.file.get", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
			Path string   `json:"path"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		full, err := sharedFilePath(a.Site, a.Path)
		if err != nil {
			return nil, err
		}
		r, err := sysx.Run(ctx, time.Minute, nil, "runuser", "-u", a.Site.SysUser, "--", "/bin/sh", "-c",
			`[ -f "$1" ] || { echo OWN-NO-FILE; exit 0; }; [ "$(wc -c < "$1")" -le `+strconv.Itoa(maxSharedFile)+` ] || { echo OWN-TOO-BIG; exit 0; }; printf OWN-FILE; cat "$1"`, "sh", full)
		if err != nil {
			return nil, errors.New("couldn't read it: " + sysx.Tail(r.Output, 2))
		}
		switch {
		case strings.HasPrefix(r.Output, "OWN-NO-FILE"):
			return map[string]any{"exists": false, "content": ""}, nil
		case strings.HasPrefix(r.Output, "OWN-TOO-BIG"):
			return nil, errors.New("it's bigger than 48 KB")
		}
		return map[string]any{"exists": true, "content": strings.TrimPrefix(r.Output, "OWN-FILE")}, nil
	})
	register("deploy.file.set", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site    ols.Site `json:"site"`
			Path    string   `json:"path"`
			Content string   `json:"content"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		full, err := sharedFilePath(a.Site, a.Path)
		if err != nil {
			return nil, err
		}
		if len(a.Content) > maxSharedFile || strings.ContainsRune(a.Content, 0) {
			return nil, errors.New("up to 48 KB of text")
		}
		// before the first deploy there's no shared folder yet: made as a
		// deploy makes it
		if _, err := os.Stat(sharedDir(a.Site)); err != nil {
			uid, _, err := lookupIDs(a.Site.SysUser)
			if err != nil {
				return nil, err
			}
			if err := os.MkdirAll(sharedDir(a.Site), 0o750); err != nil {
				return nil, err
			}
			os.Chown(sharedDir(a.Site), uid, webGID())
			os.Chmod(sharedDir(a.Site), 0o750|os.ModeSetgid)
		}
		// as the site's user: its shared folder, the file's folders, then the
		// file, readable by its user and the web server's group only
		r, err := sysx.RunInput(ctx, time.Minute, a.Content, "runuser", "-u", a.Site.SysUser, "--", "/bin/sh", "-c",
			`umask 027 && mkdir -p "$(dirname "$1")" && cat > "$1"`, "sh", full)
		if err != nil {
			return nil, errors.New("couldn't save it: " + sysx.Tail(r.Output, 2))
		}
		log.Printf("Saved %s for %s", a.Path, a.Site.Domain)
		return nil, nil
	})
}

// sharedFilePath is a kept file's place in a site's shared folder.
func sharedFilePath(s ols.Site, p string) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	if !relPathRe.MatchString(p) || hasDotDotRe.MatchString(p) || len(p) > 200 {
		return "", errors.New("a kept file is a path inside the repository, such as .env or config/settings.php")
	}
	return filepath.Join(sharedDir(s), filepath.FromSlash(p)), nil
}
