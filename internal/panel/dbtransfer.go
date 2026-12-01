package panel

// A site's database out and in (a download, and an upload that replaces it),
// and a deployed site's kept files (.env, wp-config.php), for OWN DevKit's
// Publish and database sync, and for anyone using the API.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/store"
)

// A database dump up to 4 GB comes in through the panel.
const maxDBImport = 4 << 30

// exportDatabase sends a database as a .sql download.
func (s *Server) exportDatabase(w http.ResponseWriter, r *http.Request) {
	p, err := s.authenticate(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	d, err := s.dbFor(r, p)
	if err != nil {
		writeErr(w, err)
		return
	}
	rc := http.NewResponseController(w)
	rc.SetWriteDeadline(time.Now().Add(2 * time.Hour))
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	dir := filepath.Join(s.cfg.DataDir, "uploads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeErr(w, err)
		return
	}
	id := auth.RandomID()
	path := filepath.Join(dir, id+".sql")
	defer os.Remove(path)
	_, err = s.call(ctx, nil, "db.export", map[string]string{"name": d.Name, "id": id, "engine": engineOf(d)})
	s.audited(r, p, "db.export", d.Name, err)
	if err != nil {
		writeErr(w, err)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil {
		w.Header().Set("Content-Length", fmt.Sprint(st.Size()))
	}
	w.Header().Set("Content-Type", "application/sql")
	w.Header().Set("Content-Disposition", `attachment; filename="`+d.Name+`.sql"`)
	io.Copy(w, f)
}

// importDatabase replaces a site's database with an uploaded .sql dump, as
// a job; the database as it was is kept on the server first.
func (s *Server) importDatabase(w http.ResponseWriter, r *http.Request) {
	p, err := s.authenticate(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	d, err := s.dbFor(r, p)
	if err != nil {
		writeErr(w, err)
		return
	}
	var site *store.Site
	s.store.View(func(st *store.State) {
		if x := st.SiteByID(d.SiteID); x != nil {
			c := *x
			site = &c
		}
	})
	if site == nil {
		writeErr(w, errf(http.StatusBadRequest, "a dump can be loaded into a site's own database: this one belongs to no site"))
		return
	}
	if r.ContentLength <= 0 {
		writeErr(w, errf(http.StatusLengthRequired, "send the dump's size with it"))
		return
	}
	if r.ContentLength > maxDBImport {
		writeErr(w, errf(http.StatusRequestEntityTooLarge, "dumps up to 4 GB can be loaded this way"))
		return
	}
	// the upload, the copy it's loaded from, the database as it was, and
	// the database itself: about four times the dump, and a gigabyte spare
	si := s.sysInfo(r.Context())
	needMB := int(4*r.ContentLength>>20) + 1024
	if si.DiskTotalMB > 0 && si.DiskFreeMB < needMB {
		writeErr(w, errf(http.StatusInsufficientStorage, fmt.Sprintf("loading this dump needs about %s of free disk; this server has %s", mb(needMB), mb(si.DiskFreeMB))))
		return
	}
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(2 * time.Hour))
	dir := filepath.Join(s.cfg.DataDir, "uploads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeErr(w, err)
		return
	}
	id := auth.RandomID()
	path := filepath.Join(dir, id+".sql")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		writeErr(w, err)
		return
	}
	n, err := io.Copy(f, http.MaxBytesReader(w, r.Body, r.ContentLength))
	f.Close()
	if err != nil || n != r.ContentLength {
		os.Remove(path)
		writeErr(w, errf(http.StatusBadRequest, "the upload stopped before the end; try again"))
		return
	}
	j := s.startJob("Load a dump into "+d.Name, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		defer os.Remove(path)
		_, err := s.call(ctx, j, "db.import", map[string]any{"name": d.Name, "id": id, "site": toOLS(site), "engine": engineOf(d)})
		s.audited(r, p, "db.import", d.Name, err)
		return nil, err
	})
	writeJSON(w, http.StatusOK, map[string]string{"job": j.ID})
}

// sharedFileFor checks a kept file's path against the site's deploy.
func (s *Server) sharedFileFor(r *http.Request, p *principal, level store.Level, path string) (*store.Site, error) {
	site, err := s.siteFor(r, p, level)
	if err != nil {
		return nil, err
	}
	var shared []string
	s.store.View(func(st *store.State) {
		if d := st.DeployFor(site.ID); d != nil {
			shared = append(shared, d.Shared...)
		}
	})
	if !slices.Contains(shared, path) {
		return nil, errf(http.StatusBadRequest, "only files kept between deploys (in the site's deploy settings) can be read or written here")
	}
	return site, nil
}

// getSharedFile reads a kept file, such as .env.
func (s *Server) getSharedFile(r *http.Request, p *principal) (any, error) {
	path := r.URL.Query().Get("path")
	site, err := s.sharedFileFor(r, p, store.LevelManage, path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "deploy.file.get", map[string]any{"site": toOLS(site), "path": path})
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	json.Unmarshal(resp.Result, &out)
	if out == nil {
		out = map[string]any{}
	}
	out["path"] = path
	return out, nil
}

// setSharedFile writes a kept file. Its contents are often secrets, so only
// its name goes in the activity log.
func (s *Server) setSharedFile(r *http.Request, p *principal) (any, error) {
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	site, err := s.sharedFileFor(r, p, store.LevelManage, a.Path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	_, err = s.call(ctx, nil, "deploy.file.set", map[string]any{"site": toOLS(site), "path": a.Path, "content": a.Content})
	s.audited(r, p, "deploy.file", site.Domain+": "+a.Path, err)
	return nil, err
}
