package helper

// A copy of the backups kept somewhere else by pulling them: OWN DevKit on
// a PC at home (or any program with an API token) asks the panel for each
// backup store's files and fetches what it doesn't have yet. It works
// behind a home router, as the PC asks and the server answers, and the
// server holds no key to the copy, so a break-in on the server can't touch
// it. The panel serves the files itself, so it may read the backup stores:
// they're encrypted, and their keys stay root's (and in the recovery kit).

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"github.com/projectownhq/own/internal/validate"
)

// BackupRoot is where each site's and app's backup store is.
const BackupRoot = backupRoot

func init() {
	// the backup stores on this server, sites known here or not (one copied
	// back from a PC, to bring a site back)
	register("backup.local", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		ids := []string{}
		entries, _ := os.ReadDir(backupRoot)
		for _, e := range entries {
			if e.IsDir() && validate.ID(e.Name()) == nil {
				if _, err := os.Lstat(filepath.Join(backupRoot, e.Name(), "config")); err == nil {
					ids = append(ids, e.Name())
				}
			}
		}
		return ids, nil
	})
	register("backup.share", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			IDs []string `json:"ids"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, shareRepos(a.IDs)
	})
}

// shareRepos lets the panel's group read the given backup stores (their
// files are encrypted; their keys stay root's).
func shareRepos(ids []string) error {
	g, err := user.LookupGroup(panelGroup())
	if err != nil {
		return err
	}
	gid, _ := strconv.Atoi(g.Gid)
	if err := os.MkdirAll(backupRoot, 0o750); err != nil {
		return err
	}
	os.Chown(backupRoot, 0, gid)
	os.Chmod(backupRoot, 0o750)
	for _, id := range ids {
		if validate.ID(id) != nil {
			return errors.New("bad backup store")
		}
		dir := repoPath(id)
		if _, err := os.Lstat(filepath.Join(dir, "config")); err != nil {
			continue // no backups yet
		}
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			add := fs.FileMode(0o040)
			if d.IsDir() {
				add = 0o050
			}
			if info.Mode().Perm()&add != add {
				os.Chmod(p, info.Mode().Perm()|add)
			}
			os.Lchown(p, -1, gid)
			return nil
		})
	}
	return nil
}

// panelGroup is the group the panel runs as.
func panelGroup() string {
	if g := os.Getenv("OWN_PANEL_USER"); g != "" {
		return g
	}
	return "own"
}
