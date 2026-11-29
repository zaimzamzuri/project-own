package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/projectownhq/own/internal/helper"
)

func (s *Server) getSecurity(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	resp, err := s.call(ctx, nil, "security.status", nil)
	if err != nil {
		return nil, err
	}
	var st helper.SecurityStatus
	json.Unmarshal(resp.Result, &st)
	return st, nil
}

func (s *Server) unban(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		IP string `json:"ip"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	_, err := s.call(ctx, nil, "security.unban", a)
	s.audited(r, p, "security.unban", a.IP, err)
	if err != nil {
		return nil, err
	}
	return s.getSecurity(r, p)
}

// refreshSecurity points fail2ban (if installed) at the current sites and
// panel port. Called after packages or sites change.
func (s *Server) refreshSecurity(ctx context.Context, j *Job) {
	if _, err := s.call(ctx, j, "security.configure", map[string]int{"panelPort": s.panelPort()}); err != nil && j != nil {
		j.logf("fail2ban not updated: %v", err)
	}
}

// checkMail asks whether this server can send email that arrives. It
// contacts outside services, so it only runs when someone clicks.
func (s *Server) checkMail(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "mail.check", nil)
	if err != nil {
		return nil, err
	}
	var checks []helper.MailCheck
	json.Unmarshal(resp.Result, &checks)
	return checks, nil
}
