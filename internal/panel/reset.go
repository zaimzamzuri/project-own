package panel

// A way back in for someone who forgot their password or lost the phone
// with their two-factor codes, the only owner included. Root on the server
// asks for a one-time link (sudo own reset-password NAME); the link sets a
// new password and clears two-factor, which owners and admins then set up
// again as they sign in. Being root on the server is the proof. There's no
// emailed reset: many servers can't send mail, and a stolen mailbox would
// then be a stolen server.

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

const resetLinkLife = 30 * time.Minute

type resetLink struct {
	userID string
	until  time.Time
}

// resetLinkFor makes a one-time reset link for someone; only the root
// command line may ask.
func (s *Server) resetLinkFor(r *http.Request, p *principal) (any, error) {
	if p.via != "cli" {
		return nil, errNotAllowed
	}
	var a struct {
		Username string `json:"username"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	name := trimLower(a.Username)
	var id string
	var disabled bool
	var names []string
	s.store.View(func(st *store.State) {
		for _, u := range st.Users {
			names = append(names, u.Username)
		}
		if u := st.UserByName(name); u != nil {
			id, disabled = u.ID, u.Disabled
		}
	})
	if id == "" {
		sort.Strings(names)
		return nil, errf(http.StatusNotFound, fmt.Sprintf("no one is called %q here; the people here are: %s", name, strings.Join(names, ", ")))
	}
	token := auth.RandomString(32)
	s.setupMu.Lock()
	if s.resetLinks == nil {
		s.resetLinks = map[string]resetLink{}
	}
	for k, l := range s.resetLinks {
		if time.Now().After(l.until) || l.userID == id {
			delete(s.resetLinks, k) // a new link replaces the old one
		}
	}
	s.resetLinks[auth.HashSecret(token)] = resetLink{id, time.Now().Add(resetLinkLife)}
	s.setupMu.Unlock()
	s.audit.Add(store.Entry{Actor: "root", Via: "cli", Action: "user.resetlink", Target: name, OK: true})
	return map[string]any{"token": token, "minutes": int(resetLinkLife.Minutes()), "disabled": disabled,
		"desktop": s.cfg.Desktop, "scheme": s.scheme(), "port": s.panelPort()}, nil
}

// resetFor finds whose reset link this is, without using it up.
func (s *Server) resetFor(token string) (store.User, bool) {
	s.setupMu.Lock()
	l, ok := s.resetLinks[auth.HashSecret(strings.TrimSpace(token))]
	s.setupMu.Unlock()
	if !ok || time.Now().After(l.until) {
		return store.User{}, false
	}
	var u store.User
	found := false
	s.store.View(func(st *store.State) {
		if x := st.UserByID(l.userID); x != nil {
			u, found = *x, true
		}
	})
	return u, found
}

func (s *Server) resetCheck(w http.ResponseWriter, r *http.Request) (any, error) {
	var a struct {
		Token string `json:"token"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if !s.limiter.allow(clientIP(r), "reset") {
		return nil, errf(http.StatusTooManyRequests, "too many tries; wait a minute")
	}
	u, ok := s.resetFor(a.Token)
	if !ok {
		s.limiter.failed("reset")
		return nil, errf(http.StatusForbidden, "that link has expired or was used already; run sudo own reset-password on the server for a new one")
	}
	return map[string]any{"username": u.Username, "twoFactor": u.TOTPEnabled, "desktop": s.cfg.Desktop}, nil
}

// resetUse sets the new password with a reset link, once.
func (s *Server) resetUse(w http.ResponseWriter, r *http.Request) (any, error) {
	var a struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	ip := clientIP(r)
	if !s.limiter.allow(ip, "reset") {
		return nil, errf(http.StatusTooManyRequests, "too many tries; wait a minute")
	}
	u, ok := s.resetFor(a.Token)
	if !ok {
		s.limiter.failed("reset")
		return nil, errf(http.StatusForbidden, "that link has expired or was used already; run sudo own reset-password on the server for a new one")
	}
	if err := validate.Password(a.Password); err != nil {
		return nil, err
	}
	hash, err := auth.HashPassword(a.Password)
	if err != nil {
		return nil, err
	}
	s.setupMu.Lock()
	delete(s.resetLinks, auth.HashSecret(strings.TrimSpace(a.Token)))
	s.setupMu.Unlock()
	err = s.store.Update(func(st *store.State) error {
		x := st.UserByID(u.ID)
		if x == nil {
			return errNotFound
		}
		x.PasswordHash = hash
		x.TOTPEnabled, x.TOTPSecret, x.LastTOTPStep = false, "", 0
		return nil
	})
	s.audit.Add(store.Entry{Actor: u.Username, Via: "reset link", Action: "user.reset", IP: ip, OK: err == nil, Detail: "new password; two-factor cleared"})
	if err != nil {
		return nil, err
	}
	s.sessions.dropUser(u.ID)
	return map[string]any{"username": u.Username}, nil
}
