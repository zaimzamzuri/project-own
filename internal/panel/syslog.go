package panel

// Sending the server's logs to a log server (syslog), from the Security
// page: everything, or only security (sign-ins, the activity log, bans).
// Only owners and admins set it; the helper runs rsyslog.

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

func (s *Server) getSyslog(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var out *store.Syslog
	s.store.View(func(st *store.State) { out = st.Settings.Syslog })
	return map[string]any{"syslog": out}, nil
}

func (s *Server) setSyslog(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var c helper.SyslogConfig
	if err := decodeBody(r, &c); err != nil {
		return nil, err
	}
	if err := c.Check(); err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	_, err := s.call(ctx, nil, "syslog.apply", map[string]any{"config": c})
	s.audited(r, p, "syslog.set", c.Host, err)
	if err != nil {
		return nil, err
	}
	v := &store.Syslog{Host: c.Host, Port: c.Port, Protocol: c.Protocol, What: c.What, OwnCA: c.CA != "", Since: time.Now().UTC(), By: p.user.Username}
	s.store.Update(func(st *store.State) error { st.Settings.Syslog = v; return nil })
	return map[string]any{"syslog": v}, nil
}

func (s *Server) removeSyslog(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	_, err := s.call(r.Context(), nil, "syslog.apply", map[string]any{"config": nil})
	s.audited(r, p, "syslog.off", "", err)
	if err != nil {
		return nil, err
	}
	s.store.Update(func(st *store.State) error { st.Settings.Syslog = nil; return nil })
	return map[string]any{"syslog": nil}, nil
}

// testSyslog writes a line to look for at the log server.
func (s *Server) testSyslog(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	resp, err := s.call(r.Context(), nil, "syslog.test", nil)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	json.Unmarshal(resp.Result, &out)
	return out, nil
}
