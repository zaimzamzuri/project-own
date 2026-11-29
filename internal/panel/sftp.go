package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

func (s *Server) sftpStatus(ctx context.Context, site *store.Site) (helper.SFTPStatus, error) {
	var st helper.SFTPStatus
	resp, err := s.call(ctx, nil, "sftp.status", map[string]any{"site": toOLS(site)})
	if err == nil {
		json.Unmarshal(resp.Result, &st)
	}
	return st, err
}

func (s *Server) sftpView(r *http.Request, site *store.Site, st helper.SFTPStatus) map[string]any {
	host := site.Domain
	return map[string]any{"enabled": st.Enabled, "user": st.User, "port": st.Port, "keys": st.Keys,
		"host": host, "folder": site.Root, "url": "sftp://" + st.User + "@" + host + ":" + strconv.Itoa(st.Port)}
}

func (s *Server) getSFTP(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelView)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	st, err := s.sftpStatus(ctx, site)
	if err != nil {
		return nil, err
	}
	return s.sftpView(r, site, st), nil
}

// setSFTP turns SFTP on for a site, makes a new password, or adds a key.
// A new password is shown once, like database passwords.
func (s *Server) setSFTP(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		NewPassword bool   `json:"newPassword"`
		Key         string `json:"key"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	cur, err := s.sftpStatus(ctx, site)
	if err != nil {
		return nil, err
	}
	pw := ""
	if a.NewPassword || (!cur.Enabled && a.Key == "") {
		pw = auth.RandomString(18) // 24 URL-safe characters
	}
	_, err = s.call(ctx, nil, "sftp.enable", map[string]any{"site": toOLS(site), "password": pw, "key": a.Key})
	what := "on"
	switch {
	case a.Key != "":
		what = "key added"
	case cur.Enabled:
		what = "new password"
	}
	s.audited(r, p, "sftp.set", site.Domain+": "+what, err)
	if err != nil {
		return nil, err
	}
	st, _ := s.sftpStatus(ctx, site)
	out := s.sftpView(r, site, st)
	if pw != "" {
		out["password"] = pw
	}
	return out, nil
}

func (s *Server) disableSFTP(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	_, err = s.call(ctx, nil, "sftp.disable", map[string]any{"site": toOLS(site)})
	s.audited(r, p, "sftp.off", site.Domain, err)
	if err != nil {
		return nil, err
	}
	st, _ := s.sftpStatus(ctx, site)
	return s.sftpView(r, site, st), nil
}
