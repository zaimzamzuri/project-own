package panel

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"rsc.io/qr"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

const (
	sessionCookie = "own_session"
	setupCookie   = "own_setup"
	sessionIdle   = 2 * time.Hour
	sessionMax    = 24 * time.Hour
	csrfHeader    = "X-CSRF-Token"
)

// ---- sessions

type session struct {
	userID     string
	csrf       string
	ip         string
	created    time.Time
	seen       time.Time
	pending2FA bool // signed in, but must set up two-factor before anything else
}

// sessionStore keeps sign-ins in memory and in a file, so restarting the
// panel (for example during an upgrade) doesn't sign everyone out. The file
// holds only hashes of the cookies, so reading it doesn't let anyone sign in.
type sessionStore struct {
	mu    sync.Mutex
	m     map[string]*session // key: hash of the cookie value
	path  string              // "" keeps sessions in memory only
	dirty bool                // "last seen" times changed since the last save
}

type sessionRecord struct {
	Key        string    `json:"key"`
	UserID     string    `json:"userId"`
	CSRF       string    `json:"csrf"`
	IP         string    `json:"ip"`
	Created    time.Time `json:"created"`
	Seen       time.Time `json:"seen"`
	Pending2FA bool      `json:"pending2fa,omitempty"`
}

func newSessionStore(path string) *sessionStore {
	ss := &sessionStore{m: map[string]*session{}, path: path}
	if path == "" {
		return ss
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ss
	}
	var recs []sessionRecord
	if json.Unmarshal(b, &recs) != nil {
		return ss
	}
	for _, r := range recs {
		s := &session{userID: r.UserID, csrf: r.CSRF, ip: r.IP, created: r.Created, seen: r.Seen, pending2FA: r.Pending2FA}
		if r.Key != "" && !s.expired(time.Now()) {
			ss.m[r.Key] = s
		}
	}
	return ss
}

func (s *session) expired(now time.Time) bool {
	return now.Sub(s.seen) > sessionIdle || now.Sub(s.created) > sessionMax
}

// saveLocked writes the sessions to disk; the caller holds ss.mu.
func (ss *sessionStore) saveLocked() {
	ss.dirty = false
	if ss.path == "" {
		return
	}
	now := time.Now()
	recs := []sessionRecord{}
	for k, s := range ss.m {
		if s.expired(now) {
			delete(ss.m, k)
			continue
		}
		recs = append(recs, sessionRecord{Key: k, UserID: s.userID, CSRF: s.csrf, IP: s.ip, Created: s.created, Seen: s.seen, Pending2FA: s.pending2FA})
	}
	b, _ := json.Marshal(recs)
	tmp := ss.path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		log.Printf("couldn't save sessions: %v", err)
		return
	}
	if err := os.Rename(tmp, ss.path); err != nil {
		log.Printf("couldn't save sessions: %v", err)
	}
}

// flush saves "last seen" times; the panel calls it every minute and on exit.
func (ss *sessionStore) flush() {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.dirty {
		ss.saveLocked()
	}
}

func (ss *sessionStore) create(userID, ip string, pending bool) (cookie string, sess *session) {
	cookie = auth.RandomString(32)
	sess = &session{userID: userID, csrf: auth.RandomString(24), ip: ip, created: time.Now(), seen: time.Now(), pending2FA: pending}
	ss.mu.Lock()
	ss.m[auth.HashSecret(cookie)] = sess
	ss.saveLocked()
	ss.mu.Unlock()
	return cookie, sess
}

func (ss *sessionStore) get(cookie string) *session {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	k := auth.HashSecret(cookie)
	s, ok := ss.m[k]
	if !ok {
		return nil
	}
	now := time.Now()
	if s.expired(now) {
		delete(ss.m, k)
		ss.saveLocked()
		return nil
	}
	s.seen = now
	ss.dirty = true
	return s
}

// clearPending lifts the "set up two-factor first" limit on a session.
func (ss *sessionStore) clearPending(cookie string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if s, ok := ss.m[auth.HashSecret(cookie)]; ok {
		s.pending2FA = false
		ss.saveLocked()
	}
}

func (ss *sessionStore) drop(cookie string) {
	ss.mu.Lock()
	delete(ss.m, auth.HashSecret(cookie))
	ss.saveLocked()
	ss.mu.Unlock()
}

// dropUser signs a user out everywhere (after a password change or removal).
func (ss *sessionStore) dropUser(userID string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	for k, s := range ss.m {
		if s.userID == userID {
			delete(ss.m, k)
		}
	}
	ss.saveLocked()
}

func setCookie(w http.ResponseWriter, r *http.Request, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
}

// ---- login rate limiting

type loginLimiter struct {
	mu    sync.Mutex
	byIP  map[string][]time.Time
	fails map[string]int
	until map[string]time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{byIP: map[string][]time.Time{}, fails: map[string]int{}, until: map[string]time.Time{}}
}

// allow reports whether another attempt may be made from ip for username.
func (l *loginLimiter) allow(ip, username string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	recent := l.byIP[ip][:0]
	for _, t := range l.byIP[ip] {
		if now.Sub(t) < 10*time.Minute {
			recent = append(recent, t)
		}
	}
	l.byIP[ip] = append(recent, now)
	if len(recent) >= 20 {
		return false
	}
	return now.After(l.until[username])
}

func (l *loginLimiter) failed(username string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fails[username]++
	if n := l.fails[username]; n >= 5 {
		wait := time.Duration(1<<min(n-5, 6)) * time.Second // 1s .. 64s
		l.until[username] = time.Now().Add(wait)
	}
}

func (l *loginLimiter) succeeded(username string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, username)
	delete(l.until, username)
}

// ---- who is calling

// authenticate finds the principal for a request: an API token, the CLI
// socket (root), or a session cookie (with CSRF check on changes). A token
// comes first, so root can choose to act with only a token's access.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (*principal, error) {
	p, err := s.findPrincipal(r)
	if err == nil {
		p.mcp, _ = r.Context().Value(keyMCP).(bool)
	}
	return p, err
}

// readOnlyAllowed lists the changes a read-only token may still ask for:
// the MCP endpoint, whose tools check again, and checks that change nothing.
var readOnlyAllowed = map[string]bool{"/api/mcp": true, "/api/doctor/mail": true}

func (s *Server) findPrincipal(r *http.Request) (*principal, error) {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		p, err := s.tokenPrincipal(r, strings.TrimPrefix(h, "Bearer "))
		if err == nil && p.token.ReadOnly && r.Method != http.MethodGet && r.Method != http.MethodHead && !readOnlyAllowed[r.URL.Path] {
			return nil, errf(http.StatusForbidden, "this API token is read-only: it can look, but not change anything")
		}
		return p, err
	}
	if cli, _ := r.Context().Value(keyCLI).(bool); cli {
		return &principal{user: store.User{ID: "root", Username: "root", Role: store.RoleOwner}, via: "cli"}, nil
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, errf(http.StatusUnauthorized, "please sign in")
	}
	sess := s.sessions.get(c.Value)
	if sess == nil {
		return nil, errf(http.StatusUnauthorized, "your session ended; please sign in again")
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		if !auth.SameHash(r.Header.Get(csrfHeader), sess.csrf) {
			return nil, errf(http.StatusForbidden, "this request didn't come from the panel's own page")
		}
	}
	var u *store.User
	s.store.View(func(st *store.State) {
		if x := st.UserByID(sess.userID); x != nil {
			c := *x
			u = &c
		}
	})
	if u == nil || u.Disabled {
		s.sessions.drop(c.Value)
		return nil, errf(http.StatusUnauthorized, "please sign in")
	}
	p := &principal{user: *u, via: "panel", csrf: sess.csrf}
	if sess.pending2FA && !allowedWhilePending(r) {
		return nil, errf(http.StatusForbidden, "set up two-factor sign-in first")
	}
	return p, nil
}

func allowedWhilePending(r *http.Request) bool {
	switch r.URL.Path {
	case "/api/me", "/api/me/totp/begin", "/api/me/totp/verify", "/api/logout":
		return true
	}
	return false
}

func (s *Server) tokenPrincipal(r *http.Request, raw string) (*principal, error) {
	id, secret, err := auth.ParseToken(strings.TrimSpace(raw))
	if err != nil {
		return nil, errf(http.StatusUnauthorized, "that API token isn't valid")
	}
	var p *principal
	err = s.store.Update(func(st *store.State) error {
		t := st.TokenByID(id)
		if t == nil || !auth.SameHash(auth.HashSecret(secret), t.Hash) {
			return errf(http.StatusUnauthorized, "that API token isn't valid")
		}
		if t.ExpiresAt != nil && time.Now().After(*t.ExpiresAt) {
			return errf(http.StatusUnauthorized, "that API token has expired")
		}
		if len(t.AllowIPs) > 0 && !ipAllowed(clientIP(r), t.AllowIPs) {
			return errf(http.StatusForbidden, "that API token can't be used from this address")
		}
		u := st.UserByID(t.UserID)
		if u == nil || u.Disabled {
			return errf(http.StatusUnauthorized, "that API token's owner is no longer active")
		}
		now := time.Now().UTC()
		t.LastUsed = &now
		tc, uc := *t, *u
		p = &principal{user: uc, token: &tc, via: "token:" + t.Name}
		return nil
	})
	return p, err
}

// ---- setup

func (s *Server) setupTokenFile() string { return filepath.Join(s.cfg.DataDir, "setup-token") }

func (s *Server) setupDone() bool {
	done := false
	s.store.View(func(st *store.State) { done = st.Settings.SetupDone || st.Owners() > 0 })
	return done
}

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) (any, error) {
	var out map[string]any
	s.store.View(func(st *store.State) {
		out = map[string]any{"setupDone": st.Settings.SetupDone, "hasOwner": st.Owners() > 0, "desktop": s.cfg.Desktop, "mac": s.cfg.Mac}
	})
	return out, nil
}

func (s *Server) setupBegin(w http.ResponseWriter, r *http.Request) (any, error) {
	if s.setupDone() {
		return nil, errf(http.StatusConflict, "this panel is already set up; sign in instead")
	}
	var a struct {
		Token string `json:"token"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if !s.limiter.allow(clientIP(r), "setup") {
		return nil, errf(http.StatusTooManyRequests, "too many tries; wait a minute")
	}
	want, err := os.ReadFile(s.setupTokenFile())
	fi, statErr := os.Stat(s.setupTokenFile())
	if err != nil || statErr != nil || time.Since(fi.ModTime()) > 24*time.Hour {
		return nil, errf(http.StatusForbidden, "the setup link has expired; run `sudo own setup-link` on the server for a new one")
	}
	if !auth.SameHash(strings.TrimSpace(string(want)), strings.TrimSpace(a.Token)) {
		s.limiter.failed("setup")
		s.audited(r, nil, "setup.begin", "", errf(403, "wrong setup token"))
		return nil, errf(http.StatusForbidden, "that setup link isn't valid")
	}
	cookie := auth.RandomString(32)
	s.setupMu.Lock()
	s.setups[auth.HashSecret(cookie)] = time.Now().Add(time.Hour)
	s.setupMu.Unlock()
	setCookie(w, r, setupCookie, cookie, 3600)
	return nil, nil
}

func (s *Server) inSetup(r *http.Request) bool {
	c, err := r.Cookie(setupCookie)
	if err != nil {
		return false
	}
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	exp, ok := s.setups[auth.HashSecret(c.Value)]
	return ok && time.Now().Before(exp)
}

func qrDataURL(text string) string {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return ""
	}
	code.Scale = 6
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG())
}

func (s *Server) setupOwner(w http.ResponseWriter, r *http.Request) (any, error) {
	if !s.inSetup(r) || s.setupDone() {
		return nil, errf(http.StatusForbidden, "open the setup link first")
	}
	var a struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	a.Username = trimLower(a.Username)
	if err := validate.Username(a.Username); err != nil {
		return nil, err
	}
	if err := validate.Password(a.Password); err != nil {
		return nil, err
	}
	hash, err := auth.HashPassword(a.Password)
	if err != nil {
		return nil, err
	}
	secret := auth.NewTOTPSecret()
	err = s.store.Update(func(st *store.State) error {
		// replace an owner left half-made by an earlier attempt
		st.Users = nil
		st.Users = append(st.Users, &store.User{ID: auth.RandomID(), Username: a.Username, PasswordHash: hash,
			TOTPSecret: secret, Role: store.RoleOwner, CreatedAt: time.Now().UTC()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	uri := auth.TOTPURI("Project OWN", a.Username, secret)
	return map[string]string{"secret": secret, "uri": uri, "qr": qrDataURL(uri)}, nil
}

func (s *Server) setupTOTP(w http.ResponseWriter, r *http.Request) (any, error) {
	if !s.inSetup(r) {
		return nil, errf(http.StatusForbidden, "open the setup link first")
	}
	var a struct {
		Code string `json:"code"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	var userID, username string
	err := s.store.Update(func(st *store.State) error {
		if len(st.Users) != 1 || st.Users[0].TOTPEnabled {
			return errf(http.StatusConflict, "the owner account is already set up; sign in instead")
		}
		u := st.Users[0]
		ok, step := auth.CheckTOTP(u.TOTPSecret, a.Code, time.Now())
		if !ok {
			return errf(http.StatusBadRequest, "that code didn't match; check the time on your phone and try the newest code")
		}
		u.TOTPEnabled, u.LastTOTPStep = true, step
		userID, username = u.ID, u.Username
		return nil
	})
	if err != nil {
		return nil, err
	}
	cookie, sess := s.sessions.create(userID, clientIP(r), false)
	setCookie(w, r, sessionCookie, cookie, int(sessionMax.Seconds()))
	setCookie(w, r, setupCookie, "", -1)
	s.audit.Add(store.Entry{Actor: username, Via: "panel", Action: "setup.owner", IP: clientIP(r), OK: true})
	return map[string]string{"csrf": sess.csrf}, nil
}

// ---- sign in and out

func (s *Server) login(w http.ResponseWriter, r *http.Request) (any, error) {
	var a struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	a.Username = trimLower(a.Username)
	ip := clientIP(r)
	if !s.limiter.allow(ip, a.Username) {
		logFailedSignIn(ip, a.Username) // being slowed down is itself a sign of guessing
		return nil, errf(http.StatusTooManyRequests, "too many sign-in attempts; wait a minute and try again")
	}
	var u store.User
	found := false
	s.store.View(func(st *store.State) {
		if x := st.UserByName(a.Username); x != nil {
			u, found = *x, true
		}
	})
	fail := func(reason string) (any, error) {
		s.limiter.failed(a.Username)
		s.audit.Add(store.Entry{Actor: a.Username, Via: "panel", Action: "login", IP: ip, OK: false, Detail: reason})
		logFailedSignIn(ip, a.Username)
		return nil, errf(http.StatusUnauthorized, "that username or password isn't right")
	}
	if !found || u.Disabled {
		auth.CheckPassword("$argon2id$v=19$m=19456,t=2,p=1$c29tZXNhbHRzb21lc2FsdA$Zm9vZm9vZm9vZm9vZm9vZm9vZm9vZm9vZm9vZm9vZm8", a.Password) // same time either way
		return fail("unknown or disabled user")
	}
	if ok, _ := auth.CheckPassword(u.PasswordHash, a.Password); !ok {
		return fail("wrong password")
	}
	pending := false
	if u.TOTPEnabled {
		if strings.TrimSpace(a.Code) == "" {
			return map[string]bool{"needCode": true}, nil
		}
		err := s.store.Update(func(st *store.State) error {
			x := st.UserByID(u.ID)
			ok, step := auth.CheckTOTP(x.TOTPSecret, a.Code, time.Now())
			if !ok || step <= x.LastTOTPStep {
				return errf(http.StatusUnauthorized, "that two-factor code didn't match")
			}
			x.LastTOTPStep = step
			return nil
		})
		if err != nil {
			s.limiter.failed(a.Username)
			s.audit.Add(store.Entry{Actor: a.Username, Via: "panel", Action: "login", IP: ip, OK: false, Detail: "wrong code"})
			logFailedSignIn(ip, a.Username)
			return nil, err
		}
	} else if (u.Role == store.RoleOwner || u.Role == store.RoleAdmin) && !s.cfg.Desktop {
		pending = true // owners and admins must turn on two-factor before doing anything
		// (except on Project OWN Desktop, which only this PC can reach)
	}
	s.limiter.succeeded(a.Username)
	cookie, sess := s.sessions.create(u.ID, ip, pending)
	setCookie(w, r, sessionCookie, cookie, int(sessionMax.Seconds()))
	s.audit.Add(store.Entry{Actor: u.Username, Via: "panel", Action: "login", IP: ip, OK: true})
	return map[string]any{"csrf": sess.csrf, "needTotpSetup": pending}, nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) (any, error) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.sessions.drop(c.Value)
	}
	setCookie(w, r, sessionCookie, "", -1)
	return nil, nil
}

func (s *Server) me(r *http.Request, p *principal) (any, error) {
	pending := false
	if c, err := r.Cookie(sessionCookie); err == nil {
		if sess := s.sessions.get(c.Value); sess != nil {
			pending = sess.pending2FA
		}
	}
	var setupDone bool
	s.store.View(func(st *store.State) { setupDone = st.Settings.SetupDone })
	return map[string]any{
		"id": p.user.ID, "username": p.user.Username, "role": p.user.Role, "sites": p.user.Sites,
		"totpEnabled": p.user.TOTPEnabled, "csrf": p.csrf, "via": p.via, "needTotpSetup": pending,
		"setupDone": setupDone, "version": s.cfg.Version, "desktop": s.cfg.Desktop, "mac": s.cfg.Mac,
	}, nil
}

func (s *Server) changePassword(r *http.Request, p *principal) (any, error) {
	if p.token != nil || p.via == "cli" {
		return nil, errf(http.StatusForbidden, "change your password from the panel itself")
	}
	var a struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if ok, _ := auth.CheckPassword(p.user.PasswordHash, a.Current); !ok {
		return nil, errf(http.StatusForbidden, "your current password isn't right")
	}
	if err := validate.Password(a.New); err != nil {
		return nil, err
	}
	hash, err := auth.HashPassword(a.New)
	if err != nil {
		return nil, err
	}
	err = s.store.Update(func(st *store.State) error {
		st.UserByID(p.user.ID).PasswordHash = hash
		return nil
	})
	s.audited(r, p, "user.password", p.user.Username, err)
	if err == nil {
		s.sessions.dropUser(p.user.ID)
	}
	return nil, err
}

func (s *Server) totpBegin(r *http.Request, p *principal) (any, error) {
	if p.token != nil || p.via == "cli" {
		return nil, errNotAllowed
	}
	if p.user.TOTPEnabled {
		return nil, errf(http.StatusConflict, "two-factor sign-in is already on")
	}
	secret := auth.NewTOTPSecret()
	err := s.store.Update(func(st *store.State) error {
		st.UserByID(p.user.ID).TOTPSecret = secret
		return nil
	})
	if err != nil {
		return nil, err
	}
	uri := auth.TOTPURI("Project OWN", p.user.Username, secret)
	return map[string]string{"secret": secret, "uri": uri, "qr": qrDataURL(uri)}, nil
}

func (s *Server) totpVerify(r *http.Request, p *principal) (any, error) {
	var a struct {
		Code string `json:"code"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	err := s.store.Update(func(st *store.State) error {
		u := st.UserByID(p.user.ID)
		if u.TOTPSecret == "" {
			return errf(http.StatusBadRequest, "start two-factor setup first")
		}
		ok, step := auth.CheckTOTP(u.TOTPSecret, a.Code, time.Now())
		if !ok {
			return errf(http.StatusBadRequest, "that code didn't match; try the newest one")
		}
		u.TOTPEnabled, u.LastTOTPStep = true, step
		return nil
	})
	s.audited(r, p, "user.totp", p.user.Username, err)
	if err != nil {
		return nil, err
	}
	// lift the "set up two-factor first" limit on this session
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.sessions.clearPending(c.Value)
	}
	return nil, nil
}

// logFailedSignIn writes one line to the journal for each failed sign-in,
// for fail2ban to read. The address comes first and the typed username last
// (quoted), so a username can't make the line name someone else's address.
func logFailedSignIn(ip, username string) {
	if net.ParseIP(ip) == nil {
		return
	}
	if len(username) > 64 {
		username = username[:64]
	}
	fmt.Fprintf(os.Stderr, "failed sign-in from %s for user %q\n", ip, username)
}
