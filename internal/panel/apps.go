package panel

// The app catalogue: install popular open-source apps with one click. Each
// app gets its own site (a reverse proxy to the app on 127.0.0.1).

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/apps"
	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

// How each generated credential is labelled when it's shown once.
var loginSecret = map[string]string{"admin token": "admin_token", "password": "password",
	"admin password": "admin_password", "secret key": "jwt_secret"}

type catalogView struct {
	*apps.App
	Fits   bool   `json:"fits"`
	NoDisk bool   `json:"noDisk,omitempty"` // can't install at all: too little free disk
	Reason string `json:"reason,omitempty"`
	// Blocked says why it can't be installed now: a package it needs is
	// missing, or it's a one-per-server app that's already here.
	Blocked string `json:"blocked,omitempty"`
}

// blocked says why an app can't be installed now, or "" if it can.
func (s *Server) blocked(a *apps.App, si helper.SystemInfo, st *store.State) string {
	if a.Game != nil && a.Game.RelayKey != "" && s.cfg.Desktop {
		return "a relay belongs on a server out on the internet, not on this PC"
	}
	for _, n := range a.Needs {
		if !si.Packages[n] {
			title := n
			if p, err := pkgs.Get(n); err == nil {
				title = p.Title
			}
			return "it needs " + title + "; install that first, from Packages"
		}
	}
	if a.Single {
		for _, x := range st.Apps {
			if x.Name == a.Name {
				return "it's already installed; a server has only one"
			}
		}
	}
	return ""
}

type installedApp struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	Title     string           `json:"title"`
	Version   string           `json:"version"` // what it runs
	Latest    string           `json:"latest"`  // what the catalogue has
	Update    bool             `json:"updateAvailable"`
	Domain    string           `json:"domain"`
	SiteID    string           `json:"siteId"`
	URL       string           `json:"url"`
	After     string           `json:"after"`
	CreatedAt time.Time        `json:"createdAt"`
	Status    helper.AppStatus `json:"status"`
	// Game servers: the public port players connect to, such as 25565/tcp.
	Public  string `json:"public,omitempty"`
	Console bool   `json:"console,omitempty"`
	// Relay is set for a Riftline relay, whose code can be shown again.
	Relay bool `json:"relay,omitempty"`
	// Ports are all a game's public ports; Game names a LinuxGSM game.
	Ports []string `json:"ports,omitempty"`
	Game  string   `json:"game,omitempty"`
}

func (s *Server) sysInfo(ctx context.Context) helper.SystemInfo {
	var si helper.SystemInfo
	if resp, err := s.call(ctx, nil, "system.info", nil); err == nil {
		json.Unmarshal(resp.Result, &si)
	}
	return si
}

// diskSpare is free disk an app install must leave, so sites and databases
// never run into a full disk.
const diskSpare = 1024

// memoryFits says whether a server with total MB of memory counts as having
// need MB. Servers report less than they're sold with (a "2 GB" server shows
// about 1950 MB, a "1 GB" one about 950), so allow 10% less.
func memoryFits(total, need int) bool {
	return total <= 0 || total >= need*9/10
}

// tooSmall says why an app doesn't fit this server: memory (which the owner
// may override) or disk (which they can't, since a full disk breaks every
// site). Both are empty when it fits.
func tooSmall(a *apps.App, si helper.SystemInfo) (memory, disk string) {
	if !memoryFits(si.MemTotalMB, a.MinMemoryMB) {
		memory = fmt.Sprintf("needs a server with at least %s of memory; this one has %s", mb(a.MinMemoryMB), mb(si.MemTotalMB))
	}
	if si.DiskTotalMB > 0 && si.DiskFreeMB < a.DiskMB+diskSpare {
		disk = fmt.Sprintf("needs %s of free disk, plus %s to spare; this server has %s free", mb(a.DiskMB), mb(diskSpare), mb(si.DiskFreeMB))
	}
	return memory, disk
}

func (s *Server) listApps(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	si := s.sysInfo(ctx)
	mem := si.MemTotalMB
	var catalog []catalogView
	for _, a := range apps.All() {
		memory, disk := tooSmall(a, si)
		v := catalogView{App: a, Fits: memory == "" && disk == "", Reason: memory}
		if disk != "" {
			v.Reason, v.NoDisk = disk, true
		}
		s.store.View(func(st *store.State) { v.Blocked = s.blocked(a, si, st) })
		catalog = append(catalog, v)
	}
	var installed []installedApp
	s.store.View(func(st *store.State) {
		for _, x := range st.Apps {
			a, err := appOf(x.Name, x.Custom)
			if err != nil {
				continue
			}
			v := installedApp{ID: x.ID, Name: a.Name, Title: a.Title, Version: x.Version, Latest: a.Version,
				Update: x.Version != a.Version, SiteID: x.SiteID, After: a.After, CreatedAt: x.CreatedAt, Public: x.Public,
				Console: a.Game != nil && len(a.Game.Console) > 0, Relay: a.Game != nil && a.Game.RelayKey != ""}
			if site := st.SiteByID(x.SiteID); site != nil {
				v.Domain, v.URL = site.Domain, validate.SiteURL(site.Domain)
			}
			if x.Public != "" {
				v.Ports = append([]string{x.Public}, x.MorePorts...)
			}
			if a.Game != nil && a.Game.Discover {
				if name, _, ok := apps.LGSMGame(x.Options["game"]); ok {
					v.Game, v.Title = name, name+" (LinuxGSM)"
				}
			}
			installed = append(installed, v)
		}
	})
	for i := range installed {
		if resp, err := s.call(ctx, nil, "app.status", map[string]string{"id": installed[i].ID}); err == nil {
			json.Unmarshal(resp.Result, &installed[i].Status)
		}
	}
	if installed == nil {
		installed = []installedApp{}
	}
	return map[string]any{"catalog": catalog, "installed": installed, "memTotalMb": mem}, nil
}

func mb(n int) string {
	if n >= 1024 {
		return strconv.FormatFloat(float64(n)/1024, 'f', 1, 64) + " GB"
	}
	return strconv.Itoa(n) + " MB"
}

// reserveApp claims a free port and the domain for an app install until
// release is called, so two installs started together can't both take the
// same port or domain before either is saved.
func (s *Server) reserveApp(domain string) (port int, release func(), err error) {
	return s.reservePort(domain, 20000, 30000)
}

// reservePort is reserveApp for any range of ports: 20000 to 29999 for the
// app catalogue, 30000 to 39999 for Node.js and Python sites.
func (s *Server) reservePort(domain string, lo, hi int) (port int, release func(), err error) {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	var clash string
	s.store.View(func(st *store.State) {
		if x := st.SiteByDomain(domain); x != nil {
			clash = domain + " is already used by the site " + x.Domain
		}
	})
	for _, d := range s.appsBusy {
		if d == domain {
			clash = "something is already being set up at " + domain
		}
	}
	if clash != "" {
		return 0, nil, errf(http.StatusConflict, clash)
	}
	if port = s.freePort(lo, hi); port == 0 {
		return 0, nil, errf(http.StatusConflict, "no free port left for another app")
	}
	if s.appsBusy == nil {
		s.appsBusy = map[int]string{}
	}
	s.appsBusy[port] = domain
	return port, func() {
		s.appMu.Lock()
		delete(s.appsBusy, port)
		s.appMu.Unlock()
	}, nil
}

// freePort picks a port in [lo, hi) that no app or site has and nothing
// uses.
// The caller holds appMu.
func (s *Server) freePort(lo, hi int) int {
	taken := map[int]bool{}
	s.store.View(func(st *store.State) {
		for _, a := range st.Apps {
			taken[a.Port] = true
		}
		for _, x := range st.Sites {
			taken[x.ProxyPort] = true
		}
	})
	for p := range s.appsBusy {
		taken[p] = true
	}
	for p := lo; p < hi; p++ {
		if taken[p] {
			continue
		}
		if l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p)); err == nil {
			l.Close()
			return p
		}
	}
	return 0
}

func (s *Server) installApp(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Name   string           `json:"name"`
		Domain string           `json:"domain"`
		Anyway bool             `json:"anyway"` // install even if the server seems too small
		Custom *apps.CustomSpec `json:"custom"` // your own app (name "custom")
		// Game servers only.
		EULA     bool              `json:"eula"`
		MemoryMB int               `json:"memoryMb"`
		Options  map[string]string `json:"options"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	app, err := appOf(a.Name, a.Custom)
	if err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	if a.Custom != nil {
		if err := a.Custom.Check(); err != nil {
			return nil, errf(http.StatusBadRequest, err.Error())
		}
	}
	if app.Game != nil {
		return s.installGame(r, p, app, a.EULA, a.MemoryMB, a.Options, a.Anyway)
	}
	domain := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(trimLower(a.Domain), "https://"), "http://"), "/")
	if err := validate.Domain(domain); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	si := s.sysInfo(ctx)
	cancel()
	var why string
	s.store.View(func(st *store.State) { why = s.blocked(app, si, st) })
	if why != "" {
		return nil, errf(http.StatusConflict, app.Title+": "+why)
	}
	memory, disk := tooSmall(app, si)
	if disk != "" {
		return nil, errf(http.StatusConflict, app.Title+" "+disk)
	}
	if memory != "" && !a.Anyway {
		return nil, errf(http.StatusConflict, app.Title+" "+memory)
	}
	port, release, err := s.reserveApp(domain)
	if err != nil {
		return nil, err
	}
	secrets := map[string]string{}
	for _, n := range app.SecretNames() {
		secrets[n] = auth.RandomString(24)
	}
	appID, siteID := auth.RandomID(), auth.RandomID()
	site := &store.Site{ID: siteID, Domain: domain, Kind: "proxy", ProxyPort: port, AppID: appID,
		SysUser: ols.SysUser(siteID), Root: ols.Site{Domain: domain}.Root(), SSL: "selfsigned", CreatedAt: time.Now().UTC()}
	j := s.startJob("Install "+app.Title, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		defer release()
		fail := func(err error) (any, error) {
			s.audited(r, p, "app.install", app.Name+" at "+domain, err)
			return nil, err
		}
		j.logf("Setting up %s for %s", domain, app.Title)
		if _, err := s.call(ctx, j, "site.prepare", toOLS(site)); err != nil {
			return fail(err)
		}
		if _, err := s.call(ctx, j, "ols.apply", s.olsConfig(append(s.liveSites(), site))); err != nil {
			s.dropSite(ctx, j, site)
			return fail(err)
		}
		rec := &store.App{ID: appID, Name: app.Name, Version: app.Version, SiteID: siteID, Port: port, Custom: a.Custom, CreatedAt: time.Now().UTC()}
		s.store.Update(func(st *store.State) error {
			st.Sites = append(st.Sites, site)
			st.Apps = append(st.Apps, rec)
			st.Plans = append(st.Plans, defaultAppPlan(app, appID))
			return nil
		})
		if _, err := s.call(ctx, j, "app.install", map[string]any{"id": appID, "name": app.Name, "port": port, "domain": domain, "secrets": secrets, "custom": a.Custom, "sysUser": site.SysUser}); err != nil {
			j.logf("Removing what was set up, so nothing is left half-installed")
			s.removeAppNow(ctx, j, appID, true)
			return fail(err)
		}
		s.refreshSecurity(ctx, nil)
		login := []map[string]string{}
		for _, label := range app.Login {
			v := "admin"
			if k, ok := loginSecret[label]; ok {
				v = secrets[k]
			}
			login = append(login, map[string]string{"label": label, "value": v})
		}
		s.audited(r, p, "app.install", app.Name+" at "+domain, nil)
		j.logf("%s is ready at %s", app.Title, validate.SiteURL(domain))
		return map[string]any{"appId": appID, "siteId": siteID, "url": validate.SiteURL(domain), "login": login, "after": app.After}, nil
	})
	return map[string]string{"job": j.ID, "appId": appID}, nil
}

// removeAppNow stops an app and removes its site; deleteData also removes
// its files and databases.
func (s *Server) removeAppNow(ctx context.Context, j *Job, appID string, deleteData bool) error {
	var site *store.Site
	s.store.View(func(st *store.State) {
		for _, a := range st.Apps {
			if a.ID == appID {
				if x := st.SiteByID(a.SiteID); x != nil {
					c := *x
					site = &c
				}
			}
		}
	})
	if _, err := s.call(ctx, j, "app.remove", map[string]any{"id": appID, "deleteData": deleteData}); err != nil {
		return err
	}
	if site != nil {
		var rest []*store.Site
		for _, x := range s.liveSites() {
			if x.ID != site.ID {
				rest = append(rest, x)
			}
		}
		if _, err := s.call(ctx, j, "ols.apply", s.olsConfig(rest)); err != nil {
			return err
		}
		s.dropSite(ctx, j, site)
	}
	return s.store.Update(func(st *store.State) error {
		for i, a := range st.Apps {
			if a.ID == appID {
				st.Apps = append(st.Apps[:i], st.Apps[i+1:]...)
				break
			}
		}
		// Its backups stay on the server (and offsite) until removed by hand;
		// only the schedule goes.
		for i, pl := range st.Plans {
			if pl.SiteID == appID {
				st.Plans = append(st.Plans[:i], st.Plans[i+1:]...)
				break
			}
		}
		if site != nil {
			for i, x := range st.Sites {
				if x.ID == site.ID {
					st.Sites = append(st.Sites[:i], st.Sites[i+1:]...)
					break
				}
			}
			for i, pl := range st.Plans {
				if pl.SiteID == site.ID {
					st.Plans = append(st.Plans[:i], st.Plans[i+1:]...)
					break
				}
			}
		}
		return nil
	})
}

func (s *Server) appFor(r *http.Request) (*store.App, error) {
	id := r.PathValue("id")
	var app *store.App
	s.store.View(func(st *store.State) {
		for _, a := range st.Apps {
			if a.ID == id {
				c := *a
				app = &c
			}
		}
	})
	if app == nil {
		return nil, errNotFound
	}
	return app, nil
}

func (s *Server) removeApp(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	app, err := s.appFor(r)
	if err != nil {
		return nil, err
	}
	deleteData := r.URL.Query().Get("deleteData") == "1"
	j := s.startJob("Remove an app", p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		err := s.removeAppNow(ctx, j, app.ID, deleteData)
		if app.Public != "" && err == nil {
			j.logf("Closing port %s in the firewall", app.Public)
			s.refreshFirewall(ctx, j)
		}
		what := app.Name
		if deleteData {
			what += " with its data"
		}
		s.audited(r, p, "app.remove", what, err)
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}

// appChecks are Doctor's checks for installed apps: any that stopped, and
// any with a newer version in the catalogue.
func (s *Server) appChecks(ctx context.Context) []Check {
	var list []store.App
	s.store.View(func(st *store.State) {
		for _, a := range st.Apps {
			list = append(list, *a)
		}
	})
	var out, updates []string
	var checks []Check
	for _, x := range list {
		a, err := appOf(x.Name, x.Custom)
		if err != nil {
			continue
		}
		if x.Version != a.Version {
			updates = append(updates, a.Title+" "+a.Version)
		}
		var st helper.AppStatus
		if resp, err := s.call(ctx, nil, "app.status", map[string]string{"id": x.ID}); err == nil {
			json.Unmarshal(resp.Result, &st)
		}
		if !st.Running {
			out = append(out, a.Title)
		}
	}
	if len(out) > 0 {
		checks = append(checks, Check{ID: "apps-stopped", Level: "bad", Title: "Not running: " + strings.Join(out, ", "),
			Fix: "Open Apps and look at its log. Restarting the server, or Docker with `sudo systemctl restart docker`, often helps."})
	}
	if len(updates) > 0 {
		checks = append(checks, Check{ID: "apps-update", Level: "warn", Title: "App updates: " + strings.Join(updates, ", "),
			Fix: "Open Apps and click Update. Each app keeps its data and passwords; it's offline for a minute or two while it restarts."})
	}
	return checks
}

// updateApp moves an app to the version in the catalogue, keeping its data
// and passwords.
func (s *Server) updateApp(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	rec, err := s.appFor(r)
	if err != nil {
		return nil, err
	}
	app, err := appOf(rec.Name, rec.Custom)
	if err != nil {
		return nil, errf(http.StatusConflict, err.Error())
	}
	var domain, sysUser string
	s.store.View(func(st *store.State) {
		if site := st.SiteByID(rec.SiteID); site != nil {
			domain, sysUser = site.Domain, site.SysUser
		}
	})
	secrets := map[string]string{} // only used for secrets a newer version adds
	for _, n := range app.SecretNames() {
		secrets[n] = auth.RandomString(24)
	}
	what := fmt.Sprintf("%s from %s to %s", app.Name, rec.Version, app.Version)
	j := s.startJob("Update "+app.Title, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		_, err := s.call(ctx, j, "app.update", map[string]any{"id": rec.ID, "name": app.Name, "port": rec.Port, "domain": domain, "secrets": secrets,
			"memoryMb": rec.MemoryMB, "options": rec.Options, "custom": rec.Custom, "sysUser": sysUser})
		if err == nil {
			err = s.store.Update(func(st *store.State) error {
				for _, a := range st.Apps {
					if a.ID == rec.ID {
						a.Version = app.Version
					}
				}
				return nil
			})
			j.logf("%s now runs %s", app.Title, app.Version)
			if app.Game != nil && app.Game.Discover {
				// A newer game may use other ports.
				if _, perr := s.discoverPorts(ctx, j, rec); perr == nil {
					s.refreshFirewall(ctx, j)
				}
			}
		}
		s.audited(r, p, "app.update", what, err)
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) appLogs(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	app, err := s.appFor(r)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "app.logs", map[string]string{"id": app.ID})
	if err != nil {
		return nil, err
	}
	var out map[string]string
	json.Unmarshal(resp.Result, &out)
	return out, nil
}

// appOf is an installed app's catalogue entry or, for your own app, one
// made from its compose file.
func appOf(name string, custom *apps.CustomSpec) (*apps.App, error) {
	if name == "custom" {
		if custom == nil {
			return nil, fmt.Errorf("your own app needs its compose file")
		}
		return apps.CustomApp(*custom, ""), nil
	}
	return apps.Get(name)
}
