package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

// securityView is the Security page: fail2ban, the check-up, the malware
// scan, and whether they run weekly.
type securityView struct {
	helper.SecurityStatus
	Weekly bool `json:"weekly"`
}

func (s *Server) getSecurity(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	st, err := s.securityStatus(ctx)
	if err != nil {
		return nil, err
	}
	v := securityView{SecurityStatus: st}
	s.store.View(func(x *store.State) { v.Weekly = x.Settings.WeeklySecurity })
	return v, nil
}

func (s *Server) securityStatus(ctx context.Context) (helper.SecurityStatus, error) {
	var st helper.SecurityStatus
	resp, err := s.call(ctx, nil, "security.status", nil)
	if err != nil {
		return st, err
	}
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

// securityRun keeps one check-up or scan at a time: each is heavy, and two
// at once would only slow both down.
var securityRun sync.Mutex

// startSecurityCheck runs the check-up ("audit") or the malware scan
// ("scan") as a job.
func (s *Server) startSecurityCheck(r *http.Request, p *principal, kind string) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	if !securityRun.TryLock() {
		return nil, errf(http.StatusConflict, "a security check is already running; wait for it to finish")
	}
	title := map[string]string{"audit": "Security check-up", "scan": "Malware scan"}[kind]
	j := s.startJob(title, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		defer securityRun.Unlock()
		resp, err := s.call(ctx, j, "security."+kind, nil)
		s.audited(r, p, "security."+kind, "", err)
		if err != nil {
			return nil, err
		}
		var out any
		json.Unmarshal(resp.Result, &out)
		return out, nil
	})
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) runAudit(r *http.Request, p *principal) (any, error) {
	return s.startSecurityCheck(r, p, "audit")
}

func (s *Server) runMalwareScan(r *http.Request, p *principal) (any, error) {
	return s.startSecurityCheck(r, p, "scan")
}

func (s *Server) setSecuritySettings(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Weekly bool `json:"weekly"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	err := s.store.Update(func(st *store.State) error { st.Settings.WeeklySecurity = a.Weekly; return nil })
	s.audited(r, p, "security.settings", map[bool]string{true: "weekly checks on", false: "weekly checks off"}[a.Weekly], err)
	if err != nil {
		return nil, err
	}
	return s.getSecurity(r, p)
}

// weeklySecurity runs, at night, whichever of the check-up and malware scan
// are installed, if the owner turned weekly checks on.
func (s *Server) weeklySecurity(ctx context.Context, now time.Time) {
	var on bool
	var last time.Time
	s.store.View(func(st *store.State) { on, last = st.Settings.WeeklySecurity, st.Settings.SecurityRunAt })
	if !on || now.Sub(last) < 7*24*time.Hour || now.Hour() < 2 || now.Hour() >= 5 {
		return
	}
	if !securityRun.TryLock() {
		return
	}
	s.store.Update(func(st *store.State) error { st.Settings.SecurityRunAt = now.UTC(); return nil })
	// A scan can take an hour; the scheduler mustn't wait for it.
	go func() {
		defer securityRun.Unlock()
		c, cancel := context.WithTimeout(ctx, 5*time.Hour)
		defer cancel()
		st, err := s.securityStatus(c)
		if err != nil {
			return
		}
		for _, k := range []struct {
			kind      string
			installed bool
		}{{"audit", st.Lynis}, {"scan", st.ClamAV}} {
			if k.installed {
				_, err := s.call(c, nil, "security."+k.kind, nil)
				s.audit.Add(store.Entry{Actor: "system", Via: "weekly", Action: "security." + k.kind, OK: err == nil, Detail: errText(err)})
			}
		}
	}()
}

// securityChecks are Doctor's checks from the last check-up and scan.
func securityChecks(st helper.SecurityStatus) []Check {
	var out []Check
	if sc := st.Scan; sc != nil && len(sc.Found) > 0 {
		out = append(out, Check{ID: "malware", Level: "bad", Title: "Malware found in " + plural(len(sc.Found), "file", "files"),
			Detail: sc.Found[0].Path + ": " + sc.Found[0].Signature,
			Fix:    "Open Security to see each file. Restore the site from a backup made before it appeared, then update its plugins and change its passwords."})
	}
	if st.ClamAV && !st.Definitions {
		out = append(out, Check{ID: "malware-definitions", Level: "warn", Title: "ClamAV has no virus definitions yet",
			Fix: "They download by themselves a few minutes after installing. If this stays, run `sudo systemctl restart clamav-freshclam`."})
	}
	if a := st.Audit; a != nil && len(a.Warnings) > 0 {
		out = append(out, Check{ID: "audit-warnings", Level: "warn", Title: "The security check-up found " + plural(len(a.Warnings), "warning", "warnings"),
			Detail: a.Warnings[0].Text, Fix: "Open Security to see each one and how to fix it, then run the check-up again."})
	}
	return out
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
