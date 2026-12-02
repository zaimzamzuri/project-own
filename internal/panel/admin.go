package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/mail"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

// ---- users

type userView struct {
	ID          string                 `json:"id"`
	Username    string                 `json:"username"`
	Role        store.Role             `json:"role"`
	Sites       map[string]store.Level `json:"sites,omitempty"`
	TOTPEnabled bool                   `json:"totpEnabled"`
	Disabled    bool                   `json:"disabled"`
	CreatedAt   time.Time              `json:"createdAt"`
}

func viewUser(u *store.User) userView {
	return userView{u.ID, u.Username, u.Role, u.Sites, u.TOTPEnabled, u.Disabled, u.CreatedAt}
}

func (s *Server) listUsers(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	out := []userView{}
	s.store.View(func(st *store.State) {
		for _, u := range st.Users {
			out = append(out, viewUser(u))
		}
	})
	return out, nil
}

// checkSiteLevels validates a member's site map against existing sites.
func (s *Server) checkSiteLevels(levels map[string]store.Level) error {
	var err error
	s.store.View(func(st *store.State) {
		for id, l := range levels {
			if !l.Valid() {
				err = errf(http.StatusBadRequest, "access levels are manage, deploy or view")
				return
			}
			if x := st.SiteByID(id); x == nil || x.DeletedAt != nil {
				err = errf(http.StatusBadRequest, "one of the chosen sites doesn't exist")
				return
			}
		}
	})
	return err
}

func (s *Server) createUser(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Username string                 `json:"username"`
		Password string                 `json:"password"`
		Role     store.Role             `json:"role"`
		Sites    map[string]store.Level `json:"sites"`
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
	if !a.Role.Valid() {
		return nil, errf(http.StatusBadRequest, "choose a role: owner, admin or member")
	}
	if a.Role == store.RoleOwner && !p.isOwner() {
		return nil, errf(http.StatusForbidden, "only owners can add owners")
	}
	if a.Role != store.RoleMember {
		a.Sites = nil
	}
	if err := s.checkSiteLevels(a.Sites); err != nil {
		return nil, err
	}
	hash, err := auth.HashPassword(a.Password)
	if err != nil {
		return nil, err
	}
	u := &store.User{ID: auth.RandomID(), Username: a.Username, PasswordHash: hash, Role: a.Role, Sites: a.Sites, CreatedAt: time.Now().UTC()}
	err = s.store.Update(func(st *store.State) error {
		if st.UserByName(a.Username) != nil {
			return errf(http.StatusConflict, "someone already has the username "+a.Username)
		}
		st.Users = append(st.Users, u)
		return nil
	})
	s.audited(r, p, "user.create", a.Username, err)
	if err != nil {
		return nil, err
	}
	return viewUser(u), nil
}

func (s *Server) updateUser(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Role      *store.Role             `json:"role"`
		Sites     *map[string]store.Level `json:"sites"`
		Disabled  *bool                   `json:"disabled"`
		Password  *string                 `json:"password"`
		ResetTOTP bool                    `json:"resetTotp"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if a.Sites != nil {
		if err := s.checkSiteLevels(*a.Sites); err != nil {
			return nil, err
		}
	}
	var hash string
	if a.Password != nil {
		if err := validate.Password(*a.Password); err != nil {
			return nil, err
		}
		h, err := auth.HashPassword(*a.Password)
		if err != nil {
			return nil, err
		}
		hash = h
	}
	id := r.PathValue("id")
	var name string
	err := s.store.Update(func(st *store.State) error {
		u := st.UserByID(id)
		if u == nil {
			return errNotFound
		}
		name = u.Username
		if u.Role == store.RoleOwner && !p.isOwner() {
			return errf(http.StatusForbidden, "only owners can change owners")
		}
		if a.Role != nil {
			if !a.Role.Valid() {
				return errf(http.StatusBadRequest, "choose a role: owner, admin or member")
			}
			if *a.Role == store.RoleOwner && !p.isOwner() {
				return errf(http.StatusForbidden, "only owners can make someone an owner")
			}
			if u.Role == store.RoleOwner && *a.Role != store.RoleOwner && st.Owners() <= 1 {
				return errf(http.StatusConflict, "this is the last owner; make someone else an owner first")
			}
			u.Role = *a.Role
			if u.Role != store.RoleMember {
				u.Sites = nil
			}
		}
		if a.Sites != nil && u.Role == store.RoleMember {
			u.Sites = *a.Sites
		}
		if a.Disabled != nil {
			if *a.Disabled && u.Role == store.RoleOwner && st.Owners() <= 1 {
				return errf(http.StatusConflict, "the last owner can't be disabled")
			}
			if *a.Disabled && u.ID == p.user.ID {
				return errf(http.StatusConflict, "you can't disable yourself")
			}
			u.Disabled = *a.Disabled
		}
		if hash != "" {
			u.PasswordHash = hash
		}
		if a.ResetTOTP {
			u.TOTPEnabled, u.TOTPSecret, u.LastTOTPStep = false, "", 0
		}
		return nil
	})
	s.audited(r, p, "user.update", name, err)
	if err == nil && (hash != "" || (a.Disabled != nil && *a.Disabled) || a.ResetTOTP || a.Role != nil) {
		s.sessions.dropUser(id)
	}
	return nil, err
}

func (s *Server) deleteUser(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	id := r.PathValue("id")
	var name string
	err := s.store.Update(func(st *store.State) error {
		u := st.UserByID(id)
		if u == nil {
			return errNotFound
		}
		name = u.Username
		if u.ID == p.user.ID {
			return errf(http.StatusConflict, "you can't remove yourself")
		}
		if u.Role == store.RoleOwner && !p.isOwner() {
			return errf(http.StatusForbidden, "only owners can remove owners")
		}
		if u.Role == store.RoleOwner && st.Owners() <= 1 {
			return errf(http.StatusConflict, "the last owner can't be removed")
		}
		var users []*store.User
		for _, x := range st.Users {
			if x.ID != id {
				users = append(users, x)
			}
		}
		st.Users = users
		var tokens []*store.Token
		for _, t := range st.Tokens {
			if t.UserID != id {
				tokens = append(tokens, t)
			}
		}
		st.Tokens = tokens
		return nil
	})
	s.audited(r, p, "user.delete", name, err)
	if err == nil {
		s.sessions.dropUser(id)
	}
	return nil, err
}

// ---- API tokens

type tokenView struct {
	ID        string                 `json:"id"`
	Name      string                 `json:"name"`
	User      string                 `json:"user"`
	Sites     map[string]store.Level `json:"sites,omitempty"`
	ExpiresAt *time.Time             `json:"expiresAt,omitempty"`
	AllowIPs  []string               `json:"allowIps,omitempty"`
	ReadOnly  bool                   `json:"readOnly,omitempty"`
	CreatedAt time.Time              `json:"createdAt"`
	LastUsed  *time.Time             `json:"lastUsed,omitempty"`
}

func (s *Server) listTokens(r *http.Request, p *principal) (any, error) {
	out := []tokenView{}
	s.store.View(func(st *store.State) {
		for _, t := range st.Tokens {
			if t.UserID == p.user.ID || p.isOwner() {
				name := ""
				if u := st.UserByID(t.UserID); u != nil {
					name = u.Username
				}
				out = append(out, tokenView{t.ID, t.Name, name, t.Sites, t.ExpiresAt, t.AllowIPs, t.ReadOnly, t.CreatedAt, t.LastUsed})
			}
		}
	})
	return out, nil
}

func (s *Server) createToken(r *http.Request, p *principal) (any, error) {
	if p.token != nil || p.via == "cli" {
		return nil, errf(http.StatusForbidden, "make tokens from the panel itself")
	}
	var a struct {
		Name        string                 `json:"name"`
		Sites       map[string]store.Level `json:"sites"`
		ExpiresDays int                    `json:"expiresDays"`
		AllowIPs    []string               `json:"allowIps"`
		ReadOnly    bool                   `json:"readOnly"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" || len(a.Name) > 60 || strings.ContainsAny(a.Name, "\n\r\t") {
		return nil, errf(http.StatusBadRequest, "give the token a short name, such as \"GitHub deploy\"")
	}
	for id, l := range a.Sites {
		if !l.Valid() {
			return nil, errf(http.StatusBadRequest, "access levels are manage, deploy or view")
		}
		if l.Rank() > p.level(id).Rank() {
			return nil, errf(http.StatusForbidden, "a token can't have more access than you do")
		}
	}
	if a.Sites != nil {
		if err := s.checkSiteLevels(a.Sites); err != nil {
			return nil, err
		}
	}
	for _, ip := range a.AllowIPs {
		if net.ParseIP(ip) == nil {
			if _, _, err := net.ParseCIDR(ip); err != nil {
				return nil, errf(http.StatusBadRequest, ip+" isn't an IP address or range")
			}
		}
	}
	full, id, hash := auth.NewToken()
	t := &store.Token{ID: id, Name: a.Name, UserID: p.user.ID, Hash: hash, Sites: a.Sites, AllowIPs: a.AllowIPs, ReadOnly: a.ReadOnly, CreatedAt: time.Now().UTC()}
	if a.ExpiresDays > 0 {
		exp := time.Now().UTC().AddDate(0, 0, a.ExpiresDays)
		t.ExpiresAt = &exp
	}
	err := s.store.Update(func(st *store.State) error {
		st.Tokens = append(st.Tokens, t)
		return nil
	})
	s.audited(r, p, "token.create", a.Name, err)
	if err != nil {
		return nil, err
	}
	return map[string]string{"token": full, "id": id, "note": "Copy this token now; it won't be shown again."}, nil
}

func (s *Server) deleteToken(r *http.Request, p *principal) (any, error) {
	id := r.PathValue("id")
	var name string
	err := s.store.Update(func(st *store.State) error {
		t := st.TokenByID(id)
		if t == nil || (t.UserID != p.user.ID && !p.isOwner()) {
			return errNotFound
		}
		name = t.Name
		var keep []*store.Token
		for _, x := range st.Tokens {
			if x.ID != id {
				keep = append(keep, x)
			}
		}
		st.Tokens = keep
		return nil
	})
	s.audited(r, p, "token.delete", name, err)
	return nil, err
}

// ---- system and packages

func (s *Server) systemInfo(r *http.Request, p *principal) (any, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	resp, err := s.call(ctx, nil, "system.info", nil)
	if err != nil {
		return nil, err
	}
	var si helper.SystemInfo
	json.Unmarshal(resp.Result, &si)
	if !p.isAdmin() {
		si.IPs, si.Packages, si.Services = nil, nil, nil
	}
	return si, nil
}

func (s *Server) listPackages(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "system.info", nil)
	if err != nil {
		return nil, err
	}
	var si helper.SystemInfo
	json.Unmarshal(resp.Result, &si)
	used := 0
	for _, pk := range pkgs.All() {
		if si.Packages[pk.Name] {
			used += pk.MemoryMB
		}
	}
	partial := si.Partial
	if partial == nil {
		partial = map[string]bool{}
	}
	usingAlt := si.UsingAlt
	if usingAlt == nil {
		usingAlt = map[string]string{}
	}
	return map[string]any{"packages": pkgs.All(), "installed": si.Packages, "partial": partial, "usingAlt": usingAlt, "web": webServerOf(si), "webChoice": webChoiceReady && si.WebBlocked == "", "webBlocked": si.WebBlocked, "memTotalMb": si.MemTotalMB,
		"memAvailMb": si.MemAvailMB, "diskFreeMb": si.DiskFreeMB, "estimatedMb": used}, nil
}

func (s *Server) installPackages(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Names []string `json:"names"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if _, err := pkgs.WithRequirements(a.Names); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	si := s.sysInfo(ctx)
	cancel()
	for _, n := range a.Names {
		if pk, err := pkgs.Get(n); err == nil && pk.Choice {
			return nil, errf(http.StatusConflict, pk.Title+" replaces the web server rather than running beside it; switch to it at the top of the Packages page")
		}
		if pk, err := pkgs.Get(n); err == nil && !memoryFits(si.MemTotalMB, pk.MinMemoryMB) {
			return nil, errf(http.StatusConflict, fmt.Sprintf("%s needs a server with at least %s of memory; this one has %s", pk.Title, mb(pk.MinMemoryMB), mb(si.MemTotalMB)))
		}
	}
	j := s.startJob("Install "+strings.Join(a.Names, ", "), p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		_, err := s.call(ctx, j, "pkg.install", map[string]any{"names": a.Names})
		s.audited(r, p, "pkg.install", strings.Join(a.Names, ","), err)
		if err == nil && (slices.Contains(a.Names, "mail") || slices.Contains(a.Names, "spam")) {
			// Right away: the system's own mail settings would let Linux
			// accounts sign in to read mail, and the spam filter only
			// checks mail once Postfix and Dovecot use it.
			mailMu.Lock()
			err = s.applyMail(ctx, j)
			mailMu.Unlock()
		}
		if err == nil {
			s.refreshFirewall(ctx, j)
			s.refreshSecurity(ctx, j)
			j.logf("Installed and ready: %s", titles(a.Names))
		}
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}

// titles turns package names into the names people see, such as "PHP 8.3".
func titles(names []string) string {
	var out []string
	for _, n := range names {
		if p, err := pkgs.Get(n); err == nil {
			out = append(out, p.Title)
		} else {
			out = append(out, n)
		}
	}
	return strings.Join(out, ", ")
}

func (s *Server) removePackage(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Name string `json:"name"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if why := s.stillNeeded(a.Name); why != "" {
		return nil, errf(http.StatusConflict, why)
	}
	if a.Name == "tailscale" {
		if why := s.tailscaleNeeded(r); why != "" {
			return nil, errf(http.StatusConflict, why)
		}
	}
	j := s.startJob("Remove "+a.Name, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		if a.Name == "spam" {
			// Mail stops going through the filter before it goes, so
			// Dovecot never points at a Sieve plugin that's gone.
			mailMu.Lock()
			err := s.applyMailWith(ctx, j, func(c *mail.Config) { c.NoSpam = true })
			mailMu.Unlock()
			if err != nil {
				return nil, err
			}
		}
		_, err := s.call(ctx, j, "pkg.remove", map[string]string{"name": a.Name})
		s.audited(r, p, "pkg.remove", a.Name, err)
		if err == nil {
			s.refreshFirewall(ctx, j) // close the ports it needed
			j.logf("Removed: %s", titles([]string{a.Name}))
		}
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}

// stillNeeded says why a package can't be removed yet, or "" if it can.
// Sites in the bin count too, so bringing one back still works.
func (s *Server) stillNeeded(name string) string {
	var why string
	s.store.View(func(st *store.State) {
		switch {
		case pkgs.IsWebServer(name) && name == s.webServer() && len(st.Sites) > 0:
			why = "sites still use the web server; delete them first (including any in the bin), or switch to another web server"
		case (name == "mariadb" || name == "postgresql") && countEngine(st, name) > 0:
			why = "databases still exist; delete them first"
		case name == "mail" && len(st.MailDomains) > 0:
			why = "domains still have email; turn it off for each on the Email page first"
		case name == "restic":
			for _, pl := range st.Plans {
				if pl.Schedule != "" && pl.Schedule != "off" {
					why = "sites still have backup schedules; turn them off first"
					return
				}
			}
		case strings.HasPrefix(name, "php"):
			v := strings.TrimPrefix(name, "php")
			for _, x := range st.Sites {
				if x.Kind == "php" && x.PHPVersion == v {
					why = fmt.Sprintf("%s uses PHP %s; switch it to another version first", x.Domain, v)
					return
				}
			}
		}
	})
	return why
}

func (s *Server) listPresets(r *http.Request, p *principal) (any, error) {
	type presetView struct {
		pkgs.Preset
		MemoryMB int `json:"memoryMb"`
		DiskMB   int `json:"diskMb"`
	}
	var out []presetView
	for _, pr := range pkgs.Presets {
		v := presetView{Preset: pr}
		all, _ := pkgs.WithRequirements(pr.Packages)
		for _, n := range all {
			pk, _ := pkgs.Get(n)
			v.MemoryMB += pk.MemoryMB
			v.DiskMB += pk.DiskMB
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Server) setupPreset(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	var a struct {
		Preset string `json:"preset"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	pr, err := pkgs.PresetByName(a.Preset)
	if err != nil {
		return nil, err
	}
	s.store.Update(func(st *store.State) error { st.Settings.Preset = pr.Name; return nil })
	if len(pr.Packages) == 0 {
		return map[string]string{"job": ""}, nil
	}
	j := s.startJob("Install the "+pr.Title+" preset", p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		_, err := s.call(ctx, j, "pkg.install", map[string]any{"names": pr.Packages})
		s.audited(r, p, "setup.preset", pr.Name, err)
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}

// firewallRules works out the open ports from what's installed and the settings.
func (s *Server) firewallRules(ctx context.Context, autoRevert bool) helper.FirewallRules {
	var st store.Settings
	var games []string
	s.store.View(func(x *store.State) { st, games = x.Settings, gamePorts(x) })
	port := st.PanelPort
	if port == 0 {
		port = panelPortFrom(s.cfg.Listen)
	}
	r := helper.FirewallRules{PanelPort: port, PanelFrom: st.PanelFrom, AutoRevert: autoRevert}
	if resp, err := s.call(ctx, nil, "system.info", nil); err == nil {
		var si helper.SystemInfo
		json.Unmarshal(resp.Result, &si)
		for name, inst := range si.Packages {
			if pk, err := pkgs.Get(name); err == nil && inst {
				r.Ports = append(r.Ports, pk.Ports...)
			}
		}
	}
	if len(r.Ports) > 0 {
		r.Ports = append(r.Ports, "443/udp") // HTTP/3
	}
	r.Ports = append(r.Ports, st.ExtraPorts...)
	r.Ports = append(r.Ports, games...) // game servers, while they exist
	sort.Strings(r.Ports)
	return r
}

func panelPortFrom(listen string) int {
	_, p, err := net.SplitHostPort(listen)
	if err != nil {
		return 8443
	}
	var n int
	fmt.Sscanf(p, "%d", &n)
	if n == 0 {
		return 8443
	}
	return n
}

// refreshFirewall reapplies the rules after packages change (no auto-revert:
// it only ever opens ports the new software needs).
func (s *Server) refreshFirewall(ctx context.Context, j *Job) {
	var done bool
	s.store.View(func(st *store.State) { done = st.Settings.SetupDone })
	if !done {
		return
	}
	if _, err := s.call(ctx, j, "firewall.apply", s.firewallRules(ctx, false)); err != nil && j != nil {
		j.logf("Firewall not updated: %v", err)
	}
}

func (s *Server) setupFinish(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	kept := s.keepOtherFirewallPorts(ctx)
	rules := s.firewallRules(ctx, true)
	if _, err := s.call(ctx, nil, "firewall.apply", rules); err != nil {
		return nil, err
	}
	err := s.store.Update(func(st *store.State) error {
		st.Settings.SetupDone = true
		if st.Settings.ServerName == "" {
			st.Settings.ServerName, _ = os.Hostname()
		}
		return nil
	})
	os.Remove(s.setupTokenFile())
	s.audited(r, p, "setup.finish", "", err)
	return map[string]any{"firewall": rules, "confirmWithin": 90, "kept": kept}, err
}

// keepOtherFirewallPorts keeps ports open that the server's existing firewall
// already allowed to everyone (a VPN or game server, say), so taking over the
// firewall doesn't cut them off. SSH and the panel are handled already.
func (s *Server) keepOtherFirewallPorts(ctx context.Context) []string {
	resp, err := s.call(ctx, nil, "firewall.status", nil)
	if err != nil {
		return nil
	}
	var st struct {
		Other helper.OtherFirewall `json:"other"`
	}
	json.Unmarshal(resp.Result, &st)
	panel := fmt.Sprintf("%d/tcp", s.panelPort())
	var kept []string
	s.store.Update(func(x *store.State) error {
		have := map[string]bool{panel: true}
		for _, p := range x.Settings.ExtraPorts {
			have[p] = true
		}
		for _, p := range st.Other.OpenPorts {
			if !have[p] {
				have[p] = true
				kept = append(kept, p)
			}
		}
		x.Settings.ExtraPorts = append(x.Settings.ExtraPorts, kept...)
		return nil
	})
	if len(kept) > 0 {
		s.audit.Add(store.Entry{Actor: "system", Via: "setup", Action: "firewall.keep", Target: strings.Join(kept, ","), OK: true})
	}
	return kept
}

func (s *Server) getFirewall(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "firewall.status", nil)
	if err != nil {
		return nil, err
	}
	var status map[string]any
	json.Unmarshal(resp.Result, &status)
	var st store.Settings
	s.store.View(func(x *store.State) { st = x.Settings })
	return map[string]any{"status": status, "planned": s.firewallRules(ctx, false), "extraPorts": st.ExtraPorts, "panelFrom": st.PanelFrom}, nil
}

func (s *Server) setFirewall(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		ExtraPorts []string `json:"extraPorts"`
		PanelFrom  []string `json:"panelFrom"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if _, err := helper.RenderFirewall(helper.FirewallRules{Ports: a.ExtraPorts, PanelPort: 8443, PanelFrom: a.PanelFrom}, []int{22}); err != nil {
		return nil, err
	}
	if !panelReachable(clientIP(r), a.PanelFrom) && p.via != "cli" {
		if slices.Contains(a.PanelFrom, "ssh") {
			return nil, errf(http.StatusConflict, "open the panel through an SSH tunnel first (ssh -L 8443:127.0.0.1:8443 you@this-server, then https://localhost:8443), or you'd lock yourself out")
		}
		return nil, errf(http.StatusConflict, "your own address ("+clientIP(r)+") isn't in the list, so you'd lock yourself out; add it first")
	}
	old := store.Settings{}
	err := s.store.Update(func(st *store.State) error {
		old = st.Settings
		st.Settings.ExtraPorts, st.Settings.PanelFrom = a.ExtraPorts, a.PanelFrom
		return nil
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	if _, err := s.call(ctx, nil, "firewall.apply", s.firewallRules(ctx, true)); err != nil {
		s.store.Update(func(st *store.State) error {
			st.Settings.ExtraPorts, st.Settings.PanelFrom = old.ExtraPorts, old.PanelFrom
			return nil
		})
		return nil, err
	}
	s.audited(r, p, "firewall.set", strings.Join(a.ExtraPorts, ","), nil)
	return map[string]int{"confirmWithin": 90}, nil
}

func (s *Server) confirmFirewall(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	_, err := s.call(ctx, nil, "firewall.confirm", nil)
	return nil, err
}

func (s *Server) listAudit(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	return s.audit.Recent(200), nil
}
