package panel

// Project OWN Desktop: the panel on your own PC (in WSL), for building sites
// locally. The panel listens only on localhost there, so instead of a setup
// link and two-factor sign-in, the desktop app signs you in with a one-time
// link it gets from `sudo own desktop-link`: whoever can run that is root on
// the machine already.

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

// plainHTTP: Project OWN Desktop answers only this computer (127.0.0.1),
// where browsers trust plain http://localhost, so it skips the self-signed
// certificate and the warning it brings. Servers always use HTTPS.
func (s *Server) plainHTTP() bool {
	return s.cfg.Desktop && strings.HasPrefix(s.cfg.Listen, "127.0.0.1:")
}

func (s *Server) scheme() string {
	if s.plainHTTP() {
		return "http"
	}
	return "https"
}

// desktopLinkLife is how long a sign-in link works: long enough for a
// browser to open, short enough that one left in a terminal is useless.
const desktopLinkLife = 2 * time.Minute

// isLocalOnly says whether a domain only exists on this machine: browsers
// send every NAME.localhost to the computer they run on.
func isLocalOnly(domain string) bool {
	if strings.HasSuffix(domain, ".worker") {
		return true // a worker has no website
	}
	return domain == "localhost" || strings.HasSuffix(domain, ".localhost")
}

// desktopLink makes the owner on first use, then a one-time sign-in link.
// Only the root command line may ask, and only on a desktop install.
func (s *Server) desktopLink(r *http.Request, p *principal) (any, error) {
	if !s.cfg.Desktop {
		return nil, errf(http.StatusNotFound, "this isn't Project OWN Desktop; servers use `sudo own setup-link`")
	}
	if p.via != "cli" {
		return nil, errNotAllowed
	}
	var a struct {
		Name string `json:"name"` // the owner's name, the first time
	}
	decodeBody(r, &a) // the body is optional
	name := trimLower(a.Name)
	if validate.Username(name) != nil {
		name = "owner"
	}
	created := false
	err := s.store.Update(func(st *store.State) error {
		if st.Owners() > 0 {
			return nil
		}
		// A password nobody knows: sign-in is by link. The owner can set one
		// under Your account.
		hash, err := auth.HashPassword(auth.RandomString(32))
		if err != nil {
			return err
		}
		st.Users = append(st.Users, &store.User{ID: auth.RandomID(), Username: name, PasswordHash: hash,
			Role: store.RoleOwner, CreatedAt: time.Now().UTC()})
		created = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	token := auth.RandomString(32)
	s.setupMu.Lock()
	if s.desktopLinks == nil {
		s.desktopLinks = map[string]time.Time{}
	}
	for k, exp := range s.desktopLinks {
		if time.Now().After(exp) {
			delete(s.desktopLinks, k)
		}
	}
	s.desktopLinks[auth.HashSecret(token)] = time.Now().Add(desktopLinkLife)
	s.setupMu.Unlock()
	detail := ""
	if created {
		detail = "made the owner " + name
	}
	s.audit.Add(store.Entry{Actor: "root", Via: "cli", Action: "desktop.link", OK: true, Detail: detail})
	return map[string]any{"url": fmt.Sprintf("%s://localhost:%d/#/link/%s", s.scheme(), s.panelPort(), token), "created": created}, nil
}

// linkLogin signs the owner in with a desktop link, once.
func (s *Server) linkLogin(w http.ResponseWriter, r *http.Request) (any, error) {
	if !s.cfg.Desktop {
		return nil, errf(http.StatusNotFound, "not found")
	}
	var a struct {
		Token string `json:"token"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	ip := clientIP(r)
	if !s.limiter.allow(ip, "desktop-link") {
		return nil, errf(http.StatusTooManyRequests, "too many tries; wait a minute")
	}
	key := auth.HashSecret(strings.TrimSpace(a.Token))
	s.setupMu.Lock()
	exp, ok := s.desktopLinks[key]
	delete(s.desktopLinks, key)
	s.setupMu.Unlock()
	if !ok || time.Now().After(exp) {
		s.limiter.failed("desktop-link")
		s.audit.Add(store.Entry{Actor: "?", Via: "panel", Action: "login", IP: ip, OK: false, Detail: "old or unknown desktop link"})
		return nil, errf(http.StatusForbidden, "that link has expired or was used already; open the panel from Project OWN Desktop again")
	}
	var owner *store.User
	s.store.View(func(st *store.State) {
		for _, u := range st.Users {
			if u.Role == store.RoleOwner && !u.Disabled {
				c := *u
				owner = &c
				return
			}
		}
	})
	if owner == nil {
		return nil, errf(http.StatusConflict, "there's no owner to sign in as; run `sudo own desktop-link` again")
	}
	cookie, sess := s.sessions.create(owner.ID, ip, false)
	setCookie(w, r, sessionCookie, cookie, int(sessionMax.Seconds()))
	s.audit.Add(store.Entry{Actor: owner.Username, Via: "panel", Action: "login", IP: ip, OK: true, Detail: "desktop link"})
	return map[string]string{"csrf": sess.csrf}, nil
}
