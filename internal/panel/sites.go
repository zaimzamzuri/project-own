package panel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/balancer"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/runtimes"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

func sprintf(format string, a ...any) string { return fmt.Sprintf(format, a...) }

func toOLS(s *store.Site) ols.Site {
	return ols.Site{ID: s.ID, Domain: s.Domain, Aliases: s.Aliases, Kind: s.Kind, PHPVersion: s.PHPVersion, ProxyPort: s.ProxyPort, SysUser: s.SysUser, App: s.AppID,
		Runtime: s.Runtime, Worker: s.Worker, Tune: s.Tune, Backends: s.Backends, Tasks: s.Tasks, Limits: s.Limits, Preview: s.Preview}
}

// olsConfig is the whole web server setup for the given live sites.
func (s *Server) olsConfig(sites []*store.Site) ols.Config {
	var name string
	s.store.View(func(st *store.State) { name = st.Settings.ServerName })
	if name == "" {
		name = "own"
	}
	c := ols.Config{ServerName: name}
	for _, x := range sites {
		c.Sites = append(c.Sites, toOLS(x))
	}
	return c
}

func (s *Server) liveSites() []*store.Site {
	var out []*store.Site
	s.store.View(func(st *store.State) {
		for _, x := range st.LiveSites() {
			c := *x
			out = append(out, &c)
		}
	})
	return out
}

// siteView is a site as the panel shows it, with the caller's level.
type siteView struct {
	*store.Site
	Level     store.Level       `json:"level"`
	Databases []string          `json:"databases"`
	Plan      *store.BackupPlan `json:"plan,omitempty"`
	Mail      bool              `json:"mail,omitempty"` // its domain has email
	Staging   map[string]any    `json:"staging,omitempty"`
}

func (s *Server) viewSite(st *store.State, x *store.Site, p *principal) siteView {
	c := *x
	v := siteView{Site: &c, Level: p.level(x.ID), Databases: []string{}}
	for _, d := range st.Databases {
		if d.SiteID == x.ID {
			v.Databases = append(v.Databases, d.Name)
		}
	}
	if pl := st.PlanFor(x.ID); pl != nil {
		pc := *pl
		v.Plan = &pc
	}
	v.Mail = st.MailDomainFor(x.ID) != nil
	v.Staging = stagingView(st, x)
	return v
}

func (s *Server) listSites(r *http.Request, p *principal) (any, error) {
	out := []siteView{}
	s.store.View(func(st *store.State) {
		for _, x := range st.LiveSites() {
			if p.can(x.ID, store.LevelView) {
				out = append(out, s.viewSite(st, x, p))
			}
		}
	})
	return out, nil
}

// siteFor loads a live site the principal may act on at level need.
func (s *Server) siteFor(r *http.Request, p *principal, need store.Level) (*store.Site, error) {
	id := r.PathValue("id")
	var site *store.Site
	s.store.View(func(st *store.State) {
		if x := st.SiteByID(id); x != nil && x.DeletedAt == nil {
			c := *x
			site = &c
		}
	})
	if site == nil || !p.can(site.ID, store.LevelView) {
		return nil, errNotFound
	}
	if !p.can(site.ID, need) {
		return nil, errNotAllowed
	}
	return site, nil
}

func (s *Server) getSite(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelView)
	if err != nil {
		return nil, err
	}
	var v siteView
	s.store.View(func(st *store.State) { v = s.viewSite(st, st.SiteByID(site.ID), p) })
	return v, nil
}

var dbSafe = regexp.MustCompile(`[^a-z0-9]+`)

// dbNameFor suggests a database name from a domain: shop.example.com -> shop_x4k2.
func dbNameFor(domain string) string {
	first := strings.Split(domain, ".")[0]
	base := strings.Trim(dbSafe.ReplaceAllString(first, "_"), "_")
	if base == "" || base[0] < 'a' || base[0] > 'z' {
		base = "site" + base
	}
	if base == "pg" || strings.HasPrefix(base, "pg_") {
		base = "site_" + base // PostgreSQL keeps names starting pg_ for itself
	}
	if len(base) > 20 {
		base = base[:20]
	}
	return base + "_" + auth.RandomID()[:4]
}

func newDBPassword() string { return auth.RandomString(24) } // 32 URL-safe characters

func (s *Server) createSite(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errf(http.StatusForbidden, "only owners and admins can add sites")
	}
	var a struct {
		Domain     string   `json:"domain"`
		Aliases    []string `json:"aliases"`
		Kind       string   `json:"kind"`
		PHPVersion string   `json:"phpVersion"`
		ProxyPort  int      `json:"proxyPort"`
		Start      string   `json:"start"`
		Runtime    string   `json:"runtime"` // apps: such as node@22; "" is the server's own package
		Worker     bool     `json:"worker"`  // apps: no website, such as a Discord bot
		Database   bool     `json:"database"`
		DBEngine   string   `json:"databaseEngine"` // mariadb (the default) or postgresql
		WWW        bool     `json:"www"`
		// A load balancer's servers, and the page its health checks ask for.
		Backends   []balancer.Backend `json:"backends"`
		HealthPath string             `json:"healthPath"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	a.Domain = trimLower(a.Domain)
	a.Domain = strings.TrimPrefix(strings.TrimPrefix(a.Domain, "https://"), "http://")
	a.Domain = strings.TrimSuffix(a.Domain, "/")
	if a.Worker {
		// A worker has no website, only a name, kept apart from real domains.
		a.Domain = strings.TrimSuffix(a.Domain, ".worker") + ".worker"
		a.Aliases, a.WWW = nil, false
	}
	if err := validate.Domain(a.Domain); err != nil {
		return nil, err
	}
	if a.WWW && !strings.HasPrefix(a.Domain, "www.") {
		a.Aliases = append(a.Aliases, "www."+a.Domain)
	}
	for i := range a.Aliases {
		a.Aliases[i] = trimLower(a.Aliases[i])
		if err := validate.Domain(a.Aliases[i]); err != nil {
			return nil, err
		}
	}
	if a.Kind == "" {
		a.Kind = "php"
	}
	kind, runsApp := runtimes.KindOf(a.Kind)
	switch {
	case a.Kind == "php", a.Kind == "static", a.Kind == "proxy", a.Kind == "balancer", runsApp:
	default:
		return nil, errf(http.StatusBadRequest, "choose a PHP or static site, an app (Node.js, Python, Bun, Deno, Go, Java or any command), an app you run yourself, or a load balancer")
	}
	if a.Kind == "balancer" {
		if a.HealthPath == "" {
			a.HealthPath = "/"
		}
		if err := balancer.Check(a.Backends, a.HealthPath, s.panelPort()); err != nil {
			return nil, errf(http.StatusBadRequest, err.Error())
		}
	} else {
		a.Backends, a.HealthPath = nil, ""
	}
	if a.Worker && !runsApp {
		return nil, errf(http.StatusBadRequest, "only an app that Project OWN runs can be a worker with no website")
	}
	if runsApp {
		if a.Runtime == "" && !kind.System && a.Kind != "command" {
			a.Runtime = a.Kind + "@" + runtimes.Lines(a.Kind)[0]
		}
		if _, _, err := runtimes.Parse(a.Kind, a.Runtime); err != nil {
			return nil, errf(http.StatusBadRequest, err.Error())
		}
	} else {
		a.Runtime, a.Worker = "", false
	}
	if a.Kind == "proxy" {
		if a.ProxyPort < 1024 || a.ProxyPort > 65535 || a.ProxyPort == s.panelPort() || (a.ProxyPort >= 20000 && a.ProxyPort < 40000) {
			return nil, errf(http.StatusBadRequest, "pick the port your app listens on: 1024 to 65535, not the panel's, and not 20000 to 39999 (Project OWN's own apps use those)")
		}
	} else {
		a.ProxyPort = 0
	}
	runtimePkg := ""
	if runsApp && a.Runtime == "" {
		runtimePkg = kind.Package // the server's own Node.js or Python
	}
	dbEngine, err := checkEngine(a.DBEngine)
	if err != nil {
		return nil, err
	}
	if runsApp {
		a.Start = strings.TrimSpace(a.Start)
		if a.Start == "" {
			a.Start = kind.Start
		}
		if err := helper.CheckStart(a.Start); err != nil {
			return nil, errf(http.StatusBadRequest, err.Error())
		}
	} else {
		a.Start = ""
	}
	if a.Kind == "php" {
		if a.PHPVersion == "" {
			a.PHPVersion = pkgs.DefaultPHP
		}
		if err := validate.PHPVersion(a.PHPVersion); err != nil {
			return nil, err
		}
	} else {
		a.PHPVersion = ""
		a.Database = a.Database && a.Kind != "static" && a.Kind != "balancer" // an app may want a database
	}
	var clash string
	s.store.View(func(st *store.State) {
		for _, d := range append([]string{a.Domain}, a.Aliases...) {
			if x := st.SiteByDomain(d); x != nil {
				clash = fmt.Sprintf("%s is already used by the site %s", d, x.Domain)
				return
			}
		}
	})
	if clash != "" {
		return nil, errf(http.StatusConflict, clash)
	}
	release := func() {}
	if runsApp {
		port, rel, err := s.reservePort(a.Domain, 30000, 40000)
		if err != nil {
			return nil, err
		}
		a.ProxyPort, release = port, rel
	}
	id := auth.RandomID()
	site := &store.Site{ID: id, Domain: a.Domain, Aliases: a.Aliases, Kind: a.Kind, PHPVersion: a.PHPVersion, ProxyPort: a.ProxyPort, Start: a.Start,
		Runtime: a.Runtime, Worker: a.Worker, Backends: a.Backends, HealthPath: a.HealthPath,
		SysUser: ols.SysUser(id), Root: ols.Site{Domain: a.Domain}.Root(), SSL: "selfsigned", CreatedAt: time.Now().UTC()}
	j := s.startJob("Add the site "+a.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		defer release()
		if runtimePkg != "" && !s.sysInfo(ctx).Packages[runtimePkg] {
			j.logf("Installing %s first", titles([]string{runtimePkg}))
			if _, err := s.call(ctx, j, "pkg.install", map[string]any{"names": []string{runtimePkg}}); err != nil {
				s.audited(r, p, "site.create", a.Domain, err)
				return nil, err
			}
		}
		j.logf("Setting up %s", a.Domain)
		if _, err := s.call(ctx, j, "site.prepare", toOLS(site)); err != nil {
			s.audited(r, p, "site.create", a.Domain, err)
			return nil, err
		}
		sites := append(s.liveSites(), site)
		if _, err := s.call(ctx, j, "ols.apply", s.olsConfig(sites)); err != nil {
			s.dropSite(ctx, j, site)
			s.audited(r, p, "site.create", a.Domain, err)
			return nil, err
		}
		result := map[string]any{"siteId": site.ID}
		var db *store.Database
		if a.Database {
			name := dbNameFor(a.Domain)
			pw := newDBPassword()
			if err := s.ensureEngine(ctx, j, dbEngine); err != nil {
				j.logf("The site works, but its database couldn't be made: %v", err)
			} else if _, err := s.call(ctx, j, "db.create", map[string]string{"name": name, "user": name, "password": pw, "engine": dbEngine}); err != nil {
				j.logf("The site works, but its database couldn't be made: %v", err)
			} else {
				db = &store.Database{ID: auth.RandomID(), Name: name, User: name, SiteID: site.ID, Engine: dbEngine, CreatedAt: time.Now().UTC()}
				result["database"] = dbConnection(db, pw)
			}
		}
		err := s.store.Update(func(st *store.State) error {
			st.Sites = append(st.Sites, site)
			if db != nil {
				st.Databases = append(st.Databases, db)
			}
			plan := "daily"
			if site.Kind == "balancer" {
				plan = "off" // its settings are in the recovery kit; it has no files of its own
			}
			st.Plans = append(st.Plans, &store.BackupPlan{SiteID: site.ID, Schedule: plan, KeepLast: 14})
			return nil
		})
		if err == nil && site.Start != "" {
			if _, err := s.call(ctx, j, "runtime.apply", map[string]any{"site": toOLS(site), "start": site.Start}); err != nil {
				j.logf("The site is set up, but its app's service isn't yet: %v", err)
			}
		}
		s.audited(r, p, "site.create", a.Domain, err)
		if err == nil {
			s.refreshSecurity(ctx, nil)
			if site.Worker {
				j.logf("%s is ready. Deploy it from Git or upload it, and it runs.", strings.TrimSuffix(a.Domain, ".worker"))
			} else if isLocalOnly(a.Domain) {
				j.logf("%s is ready: open %s", a.Domain, validate.SiteURL(a.Domain))
			} else {
				j.logf("%s is ready. Point its DNS at this server, then it can get a free certificate.", a.Domain)
			}
		}
		return result, err
	})
	return map[string]any{"job": j.ID, "siteId": site.ID}, nil
}

func (s *Server) updateSite(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		PHPVersion *string   `json:"phpVersion"`
		Aliases    *[]string `json:"aliases"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	updated := *site
	if a.PHPVersion != nil {
		if site.Kind != "php" {
			return nil, errf(http.StatusBadRequest, "a static site has no PHP version")
		}
		if err := validate.PHPVersion(*a.PHPVersion); err != nil {
			return nil, err
		}
		updated.PHPVersion = *a.PHPVersion
	}
	if a.Aliases != nil {
		updated.Aliases = nil
		for _, al := range *a.Aliases {
			al = trimLower(al)
			if err := validate.Domain(al); err != nil {
				return nil, err
			}
			var clash bool
			s.store.View(func(st *store.State) {
				x := st.SiteByDomain(al)
				clash = x != nil && x.ID != site.ID
			})
			if clash {
				return nil, errf(http.StatusConflict, al+" is already used by another site")
			}
			updated.Aliases = append(updated.Aliases, al)
		}
	}
	sites := s.liveSites()
	for i, x := range sites {
		if x.ID == site.ID {
			sites[i] = &updated
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if _, err := s.call(ctx, nil, "ols.apply", s.olsConfig(sites)); err != nil {
		s.audited(r, p, "site.update", site.Domain, err)
		return nil, err
	}
	err = s.store.Update(func(st *store.State) error {
		x := st.SiteByID(site.ID)
		x.PHPVersion, x.Aliases = updated.PHPVersion, updated.Aliases
		return nil
	})
	s.audited(r, p, "site.update", site.Domain, err)
	return nil, err
}

func (s *Server) deleteSite(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	if site.AppID != "" {
		return nil, errf(http.StatusConflict, "this site belongs to an app; remove the app on the Apps page instead")
	}
	hasMail := false
	s.store.View(func(st *store.State) { hasMail = st.MailDomainFor(site.ID) != nil })
	if hasMail {
		return nil, errf(http.StatusConflict, "this site's domain has email; turn its email off on the Email page first")
	}
	var rest []*store.Site
	for _, x := range s.liveSites() {
		if x.ID != site.ID {
			rest = append(rest, x)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if _, err := s.call(ctx, nil, "ols.apply", s.olsConfig(rest)); err != nil {
		return nil, err
	}
	resp, err := s.call(ctx, nil, "site.trash", toOLS(site))
	if err != nil {
		s.call(ctx, nil, "ols.apply", s.olsConfig(s.liveSites()))
		return nil, err
	}
	s.call(ctx, nil, "share.stop", map[string]string{"site": site.ID}) // a share link would only show an error now
	s.call(ctx, nil, "sftp.disable", map[string]any{"site": toOLS(site)})
	defer s.refreshSecurity(context.Background(), nil)
	var res struct {
		Trash string `json:"trash"`
	}
	json.Unmarshal(resp.Result, &res)
	err = s.store.Update(func(st *store.State) error {
		x := st.SiteByID(site.ID)
		now := time.Now().UTC()
		x.DeletedAt, x.Trash = &now, res.Trash
		return nil
	})
	s.audited(r, p, "site.delete", site.Domain, err)
	return map[string]string{"message": site.Domain + " is in the bin for 7 days; restore it from there if you change your mind."}, err
}

func (s *Server) listBin(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	out := []*store.Site{}
	s.store.View(func(st *store.State) {
		for _, x := range st.Sites {
			if x.DeletedAt != nil {
				c := *x
				out = append(out, &c)
			}
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].DeletedAt.After(*out[j].DeletedAt) })
	return out, nil
}

func (s *Server) binSite(id string) *store.Site {
	var site *store.Site
	s.store.View(func(st *store.State) {
		if x := st.SiteByID(id); x != nil && x.DeletedAt != nil {
			c := *x
			site = &c
		}
	})
	return site
}

func (s *Server) restoreFromBin(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	site := s.binSite(r.PathValue("id"))
	if site == nil {
		return nil, errNotFound
	}
	var clash bool
	s.store.View(func(st *store.State) { clash = st.SiteByDomain(site.Domain) != nil })
	if clash {
		return nil, errf(http.StatusConflict, site.Domain+" is in use by another site now")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	if _, err := s.call(ctx, nil, "site.restore", map[string]any{"site": toOLS(site), "trash": site.Trash}); err != nil {
		return nil, err
	}
	restored := *site
	restored.DeletedAt = nil
	if _, err := s.call(ctx, nil, "ols.apply", s.olsConfig(append(s.liveSites(), &restored))); err != nil {
		return nil, err
	}
	err := s.store.Update(func(st *store.State) error {
		x := st.SiteByID(site.ID)
		x.DeletedAt, x.Trash = nil, ""
		return nil
	})
	// A Node.js or Python app was stopped when its site went to the bin.
	if err == nil && site.Start != "" {
		if _, err := s.call(ctx, nil, "runtime.apply", map[string]any{"site": toOLS(&restored), "start": site.Start}); err != nil {
			s.audited(r, p, "site.restore", site.Domain, err)
			return map[string]string{"message": site.Domain + " is back, but its app didn't start: " + err.Error()}, nil
		}
	}
	s.audited(r, p, "site.restore", site.Domain, err)
	return nil, err
}

func (s *Server) purgeFromBin(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	site := s.binSite(r.PathValue("id"))
	if site == nil {
		return nil, errNotFound
	}
	err := s.purge(r.Context(), site)
	s.audited(r, p, "site.purge", site.Domain, err)
	return nil, err
}

// dropSite deletes a site that never went live, or an app's site, for good:
// its folder (through the bin, so the helper only ever deletes from there)
// and its Linux user. It's for clean-ups, so it carries on past errors.
func (s *Server) dropSite(ctx context.Context, j *Job, site *store.Site) {
	var trash string
	if resp, err := s.call(ctx, j, "site.trash", toOLS(site)); err == nil {
		var out struct {
			Trash string `json:"trash"`
		}
		json.Unmarshal(resp.Result, &out)
		trash = out.Trash
	}
	s.call(ctx, j, "site.purge", map[string]string{"id": site.ID, "trash": trash})
}

// purge deletes a binned site for good, with its databases.
func (s *Server) purge(ctx context.Context, site *store.Site) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var dbs []*store.Database
	s.store.View(func(st *store.State) {
		for _, d := range st.Databases {
			if d.SiteID == site.ID {
				c := *d
				dbs = append(dbs, &c)
			}
		}
	})
	for _, d := range dbs {
		if _, err := s.call(ctx, nil, "db.drop", map[string]string{"name": d.Name, "user": d.User, "engine": engineOf(d)}); err != nil {
			return err
		}
	}
	if _, err := s.call(ctx, nil, "site.purge", map[string]string{"id": site.ID, "trash": site.Trash}); err != nil {
		return err
	}
	return s.store.Update(func(st *store.State) error {
		var sites []*store.Site
		for _, x := range st.Sites {
			if x.ID != site.ID {
				sites = append(sites, x)
			}
		}
		st.Sites = sites
		var keep []*store.Database
		for _, d := range st.Databases {
			if d.SiteID != site.ID {
				keep = append(keep, d)
			}
		}
		st.Databases = keep
		var plans []*store.BackupPlan
		for _, pl := range st.Plans {
			if pl.SiteID != site.ID {
				plans = append(plans, pl)
			}
		}
		st.Plans = plans
		for _, u := range st.Users {
			delete(u.Sites, site.ID)
		}
		return nil
	})
}

// ---- databases

func (s *Server) listDatabases(r *http.Request, p *principal) (any, error) {
	type dbView struct {
		*store.Database
		Site string `json:"site,omitempty"`
	}
	out := []dbView{}
	s.store.View(func(st *store.State) {
		for _, d := range st.Databases {
			if p.isAdmin() || (d.SiteID != "" && p.can(d.SiteID, store.LevelView)) {
				c := *d
				v := dbView{Database: &c}
				if x := st.SiteByID(d.SiteID); x != nil {
					v.Site = x.Domain
				}
				out = append(out, v)
			}
		}
	})
	return out, nil
}

func (s *Server) createDatabase(r *http.Request, p *principal) (any, error) {
	var a struct {
		Name   string `json:"name"`
		SiteID string `json:"siteId"`
		Engine string `json:"engine"` // mariadb (the default) or postgresql
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	engine, err := checkEngine(a.Engine)
	if err != nil {
		return nil, err
	}
	a.Name = trimLower(a.Name)
	if err := validate.DBName(a.Name); err != nil {
		return nil, err
	}
	if len(a.Name) > 32 {
		return nil, errf(http.StatusBadRequest, "use at most 32 characters for a database name")
	}
	if reservedDBName(a.Name) {
		return nil, errf(http.StatusBadRequest, a.Name+" is a name the database server keeps for itself; pick another")
	}
	if a.SiteID == "" && !p.isAdmin() {
		return nil, errNotAllowed
	}
	if a.SiteID != "" && !p.can(a.SiteID, store.LevelManage) {
		return nil, errNotAllowed
	}
	var exists bool
	s.store.View(func(st *store.State) { exists = st.DatabaseByName(a.Name) != nil })
	if exists {
		return nil, errf(http.StatusConflict, "a database called "+a.Name+" already exists")
	}
	pw := newDBPassword()
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if _, err := s.call(ctx, nil, "db.create", map[string]string{"name": a.Name, "user": a.Name, "password": pw, "engine": engine}); err != nil {
		s.audited(r, p, "db.create", a.Name, err)
		return nil, err
	}
	d := &store.Database{ID: auth.RandomID(), Name: a.Name, User: a.Name, SiteID: a.SiteID, Engine: engine, CreatedAt: time.Now().UTC()}
	err = s.store.Update(func(st *store.State) error {
		st.Databases = append(st.Databases, d)
		return nil
	})
	s.audited(r, p, "db.create", a.Name, err)
	out := dbConnection(d, pw)
	out["note"] = "Save this password now; it won't be shown again."
	return out, err
}

// checkEngine names a database engine: MariaDB unless PostgreSQL is asked for.
func checkEngine(e string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(e)) {
	case "", "mariadb", "mysql":
		return "mariadb", nil
	case "postgresql", "postgres", "pgsql":
		return "postgresql", nil
	}
	return "", errf(http.StatusBadRequest, "the database can be MariaDB or PostgreSQL")
}

// engineOf is a database's engine; databases made before PostgreSQL came
// are MariaDB's.
func engineOf(d *store.Database) string {
	if d.Engine == "postgresql" {
		return "postgresql"
	}
	return "mariadb"
}

func countEngine(st *store.State, engine string) int {
	n := 0
	for _, d := range st.Databases {
		if engineOf(d) == engine {
			n++
		}
	}
	return n
}

// reservedDBName is a name MariaDB or PostgreSQL keeps for itself.
func reservedDBName(n string) bool {
	switch n {
	case "mysql", "sys", "information_schema", "performance_schema", "postgres", "template0", "template1", "public", "root":
		return true
	}
	return strings.HasPrefix(n, "pg_")
}

// dbConnection is what an app needs to reach a database: host, port, its
// name, user and password, and all of it as one DATABASE_URL.
func dbConnection(d *store.Database, pw string) map[string]string {
	out := map[string]string{"name": d.Name, "user": d.User, "password": pw, "engine": engineOf(d)}
	if engineOf(d) == "postgresql" {
		out["host"], out["port"] = "127.0.0.1", "5432"
		out["url"] = "postgresql://" + d.User + ":" + pw + "@127.0.0.1:5432/" + d.Name
	} else {
		out["host"], out["port"] = "localhost", "3306"
		out["url"] = "mysql://" + d.User + ":" + pw + "@127.0.0.1:3306/" + d.Name
	}
	return out
}

// ensureEngine installs a database engine's package if it isn't yet.
func (s *Server) ensureEngine(ctx context.Context, j *Job, engine string) error {
	if s.sysInfo(ctx).Packages[engine] {
		return nil
	}
	if j != nil {
		j.logf("Installing %s first", titles([]string{engine}))
	}
	_, err := s.call(ctx, j, "pkg.install", map[string]any{"names": []string{engine}})
	return err
}

func (s *Server) dbFor(r *http.Request, p *principal) (*store.Database, error) {
	var d *store.Database
	s.store.View(func(st *store.State) {
		if x := st.DatabaseByName(r.PathValue("name")); x != nil {
			c := *x
			d = &c
		}
	})
	if d == nil {
		return nil, errNotFound
	}
	if !p.isAdmin() && (d.SiteID == "" || !p.can(d.SiteID, store.LevelManage)) {
		return nil, errNotAllowed
	}
	return d, nil
}

func (s *Server) dropDatabase(r *http.Request, p *principal) (any, error) {
	d, err := s.dbFor(r, p)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if _, err := s.call(ctx, nil, "db.drop", map[string]string{"name": d.Name, "user": d.User, "engine": engineOf(d)}); err != nil {
		return nil, err
	}
	err = s.store.Update(func(st *store.State) error {
		var keep []*store.Database
		for _, x := range st.Databases {
			if x.Name != d.Name {
				keep = append(keep, x)
			}
		}
		st.Databases = keep
		return nil
	})
	s.audited(r, p, "db.drop", d.Name, err)
	return nil, err
}

func (s *Server) resetDatabasePassword(r *http.Request, p *principal) (any, error) {
	d, err := s.dbFor(r, p)
	if err != nil {
		return nil, err
	}
	pw := newDBPassword()
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	_, err = s.call(ctx, nil, "db.password", map[string]string{"user": d.User, "password": pw, "engine": engineOf(d)})
	s.audited(r, p, "db.password", d.Name, err)
	if err != nil {
		return nil, err
	}
	out := dbConnection(d, pw)
	out["note"] = "Save this password now; it won't be shown again."
	return out, nil
}

// ---- backups

// siteDBs names a site's databases by engine, as the helper's backup
// commands take them: "databases" (MariaDB) and "pgDatabases".
func (s *Server) siteDBs(siteID string) (maria, pg []string) {
	maria, pg = []string{}, []string{}
	s.store.View(func(st *store.State) {
		for _, d := range st.Databases {
			if d.SiteID != siteID {
				continue
			}
			if engineOf(d) == "postgresql" {
				pg = append(pg, d.Name)
			} else {
				maria = append(maria, d.Name)
			}
		}
	})
	return maria, pg
}

func (s *Server) listBackups(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelView)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "backup.list", map[string]any{"site": toOLS(site)})
	if err != nil {
		return nil, err
	}
	var snaps []helper.Snapshot
	json.Unmarshal(resp.Result, &snaps)
	var plan *store.BackupPlan
	s.store.View(func(st *store.State) {
		if pl := st.PlanFor(site.ID); pl != nil {
			c := *pl
			plan = &c
		}
	})
	return map[string]any{"backups": snaps, "plan": plan}, nil
}

// backupNow runs a backup and applies the site's keep rule.
func (s *Server) backupNow(ctx context.Context, j *Job, site *store.Site, kind string) (string, error) {
	maria, pg := s.siteDBs(site.ID)
	resp, err := s.call(ctx, j, "backup.run", map[string]any{"site": toOLS(site), "databases": maria, "pgDatabases": pg, "kind": kind})
	now := time.Now().UTC()
	keep := 14
	s.store.Update(func(st *store.State) error {
		pl := st.PlanFor(site.ID)
		if pl == nil {
			pl = &store.BackupPlan{SiteID: site.ID, Schedule: "daily", KeepLast: 14}
			st.Plans = append(st.Plans, pl)
		}
		pl.LastRun = &now
		if err == nil {
			pl.LastOK, pl.LastErr = &now, ""
		} else {
			pl.LastErr = err.Error()
		}
		keep = pl.KeepLast
		return nil
	})
	if err != nil {
		return "", err
	}
	if _, err := s.call(ctx, j, "backup.forget", map[string]any{"site": toOLS(site), "keepLast": keep}); err != nil && j != nil {
		j.logf("Old backups couldn't be cleaned up: %v", err)
	}
	// The backup itself worked; a failed offsite copy shows in Doctor and
	// on the Backups page, and is tried again after the next backup.
	if kind != "safety" && s.offsiteOn() {
		s.copyOffsite(ctx, j, site)
	}
	var res struct {
		Snapshot string `json:"snapshot"`
	}
	json.Unmarshal(resp.Result, &res)
	return res.Snapshot, nil
}

func (s *Server) runBackup(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelDeploy)
	if err != nil {
		return nil, err
	}
	j := s.startJob("Back up "+site.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		id, err := s.backupNow(ctx, j, site, "manual")
		s.audited(r, p, "backup.run", site.Domain, err)
		return map[string]string{"snapshot": id}, err
	})
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) restoreBackup(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		Snapshot string `json:"snapshot"`
		What     string `json:"what"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if a.What == "" {
		a.What = "all"
	}
	j := s.startJob("Restore "+site.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		maria, pg := s.siteDBs(site.ID)
		resp, err := s.call(ctx, j, "backup.restore", map[string]any{"site": toOLS(site), "snapshot": a.Snapshot,
			"what": a.What, "databases": maria, "pgDatabases": pg, "check": true})
		s.audited(r, p, "backup.restore", site.Domain, err)
		var res map[string]string
		json.Unmarshal(resp.Result, &res)
		return res, err
	})
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) setBackupPlan(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		Schedule string `json:"schedule"`
		KeepLast int    `json:"keepLast"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	switch a.Schedule {
	case "off", "hourly", "daily", "weekly":
	default:
		return nil, errf(http.StatusBadRequest, "choose off, hourly, daily or weekly")
	}
	if a.KeepLast < 1 || a.KeepLast > 1000 {
		return nil, errf(http.StatusBadRequest, "keep between 1 and 1000 backups")
	}
	err = s.store.Update(func(st *store.State) error {
		pl := st.PlanFor(site.ID)
		if pl == nil {
			pl = &store.BackupPlan{SiteID: site.ID}
			st.Plans = append(st.Plans, pl)
		}
		pl.Schedule, pl.KeepLast = a.Schedule, a.KeepLast
		return nil
	})
	s.audited(r, p, "backup.plan", site.Domain, err)
	return nil, err
}
