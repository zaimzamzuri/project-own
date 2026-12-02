package panel

// The backup stores, for a copy kept somewhere else by pulling them (OWN
// DevKit on a PC at home, or a script on a NAS, with an API token of an
// owner or admin; read-only is enough). Only the stores' files are served,
// encrypted as they are: opening them takes the recovery kit. Each file is
// named after the SHA-256 of its contents (but config), so a copy can check
// what it fetched; files can be fetched in parts (Range), to carry on after
// a break.
//
//	GET /api/mirror                        the stores: id, label, kind
//	GET /api/mirror/{id}/files             a store's files: path, size
//	GET /api/mirror/{id}/file?path=PATH    one file

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

// mirrorRoot is where the backup stores are (a variable, for tests).
var mirrorRoot = helper.BackupRoot

// restic's layout: what a copy needs (never its locks).
var mirrorPathRe = regexp.MustCompile(`^(config|(keys|index|snapshots)/[0-9a-f]{64}|data/[0-9a-f]{2}/[0-9a-f]{64})$`)

type mirrorStore struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"` // site or app
}

type mirrorFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// mirrorStores are the sites and apps whose backups a copy can fetch.
func (s *Server) mirrorStores(ctx context.Context) ([]mirrorStore, error) {
	var owners []backupOwner
	apps := map[string]bool{}
	s.store.View(func(st *store.State) {
		owners = backupOwners(st)
		for _, a := range st.Apps {
			apps[a.ID] = true
		}
	})
	var ids []string
	for _, o := range owners {
		ids = append(ids, o.ID)
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if _, err := s.call(cctx, nil, "backup.share", map[string]any{"ids": ids}); err != nil {
		return nil, err
	}
	out := []mirrorStore{}
	for _, o := range owners {
		if _, err := os.Stat(filepath.Join(mirrorRoot, o.ID, "config")); err != nil {
			continue // no backups (yet)
		}
		kind := "site"
		if apps[o.ID] {
			kind = "app"
		}
		out = append(out, mirrorStore{o.ID, o.Label, kind})
	}
	return out, nil
}

func (s *Server) mirrorList(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errf(http.StatusForbidden, "copies of the backups need an owner's or admin's token")
	}
	stores, err := s.mirrorStores(r.Context())
	if err != nil {
		return nil, err
	}
	var server string
	s.store.View(func(st *store.State) { server = st.Settings.ServerName })
	return map[string]any{"server": server, "stores": stores}, nil
}

// mirrorStoreFor is one store a copy may fetch, by the path's {id}.
func (s *Server) mirrorStoreFor(r *http.Request, p *principal) (string, error) {
	if !p.isAdmin() {
		return "", errf(http.StatusForbidden, "copies of the backups need an owner's or admin's token")
	}
	id := r.PathValue("id")
	known := false
	s.store.View(func(st *store.State) {
		for _, o := range backupOwners(st) {
			known = known || o.ID == id
		}
	})
	if !known {
		return "", errNotFound
	}
	return filepath.Join(mirrorRoot, id), nil
}

func (s *Server) mirrorFiles(r *http.Request, p *principal) (any, error) {
	dir, err := s.mirrorStoreFor(r, p)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if _, err := s.call(cctx, nil, "backup.share", map[string]any{"ids": []string{r.PathValue("id")}}); err != nil {
		return nil, err
	}
	files := []mirrorFile{}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			rel, _ := filepath.Rel(dir, p)
			rel = filepath.ToSlash(rel)
			if mirrorPathRe.MatchString(rel) {
				if info, err := d.Info(); err == nil {
					files = append(files, mirrorFile{rel, info.Size()})
				}
			}
		}
		return nil
	})
	if len(files) == 0 {
		return nil, errf(http.StatusNotFound, "no backups of it yet")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return map[string]any{"files": files}, err
}

// mirrorFile serves one of a store's files (in parts, if asked).
func (s *Server) mirrorFile(w http.ResponseWriter, r *http.Request) {
	p, err := s.authenticate(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	dir, err := s.mirrorStoreFor(r, p)
	if err != nil {
		writeErr(w, err)
		return
	}
	rel := r.URL.Query().Get("path")
	if !mirrorPathRe.MatchString(rel) || strings.Contains(rel, "..") {
		writeErr(w, errf(http.StatusBadRequest, "that isn't a file of a backup store"))
		return
	}
	f, err := os.Open(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		writeErr(w, errNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeErr(w, errNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", info.ModTime(), f)
}
