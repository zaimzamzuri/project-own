package panel

// One-click PHP apps (package phpapps), installed into an empty PHP site
// with a database and an admin account made for them, and updated from here
// if they don't do that themselves.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/applist"
	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/phpapps"
	"github.com/projectownhq/own/internal/store"
)

func (s *Server) listPHPApps(r *http.Request, p *principal) (any, error) {
	return map[string]any{"apps": phpapps.All()}, nil
}

func (s *Server) installPHPApp(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		App   string `json:"app"`
		Title string `json:"title"`
		Email string `json:"email"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	app, _, err := phpapps.Get(a.App)
	if err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	if site.Kind != "php" {
		return nil, errf(http.StatusBadRequest, "PHP apps go on a PHP site")
	}
	if site.PHPApp != "" {
		return nil, errf(http.StatusConflict, site.Domain+" already runs "+site.PHPApp)
	}
	a.Title = strings.TrimSpace(a.Title)
	if a.Title == "" {
		a.Title = site.Domain
	}
	a.Email = strings.TrimSpace(a.Email)
	if a.Email == "" {
		a.Email = "admin@" + strings.TrimPrefix(site.Domain, "www.")
	}
	password := auth.RandomString(24)
	name := dbNameFor(site.Domain + "-" + app.Name)
	dbPass := newDBPassword()
	j := s.startJob("Install "+app.Title+" on "+site.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		fail := func(err error) (any, error) {
			s.audited(r, p, "phpapp.install", app.Name+" on "+site.Domain, err)
			return nil, err
		}
		s.freshAppList(ctx, j)
		if !s.sysInfo(ctx).Packages["mariadb"] {
			j.logf("Installing MariaDB first")
			if _, err := s.call(ctx, j, "pkg.install", map[string]any{"names": []string{"mariadb"}}); err != nil {
				return fail(err)
			}
		}
		if _, err := s.call(ctx, j, "db.create", map[string]string{"name": name, "user": name, "password": dbPass}); err != nil {
			return fail(err)
		}
		db := &store.Database{ID: auth.RandomID(), Name: name, User: name, SiteID: site.ID, Engine: "mariadb", CreatedAt: time.Now().UTC()}
		s.store.Update(func(st *store.State) error { st.Databases = append(st.Databases, db); return nil })
		resp, err := s.call(ctx, j, "phpapp.install", map[string]any{"site": toOLS(site), "app": app.Name, "title": a.Title, "email": a.Email,
			"password": password, "dbName": name, "dbUser": name, "dbPass": dbPass})
		if err != nil {
			return fail(err)
		}
		var out map[string]string
		json.Unmarshal(resp.Result, &out)
		s.phpAppIs(site.ID, app.Title, out["version"])
		// The installer tuned the app (see helper.tuneNewApp); its background
		// jobs and PHP memory are the site's settings, applied here.
		if cur := s.liveSite(site.ID); cur != nil && (out["cron"] != "" || out["phpMemoryMb"] != "") {
			tune := cur.Tune
			tune.Cron = out["cron"]
			if out["phpMemoryMb"] == "512" {
				tune.PHPMemoryMB = 512
			}
			if err := s.applyTune(ctx, j, site.ID, tune); err != nil {
				j.logf("Its background jobs couldn't be set up (%v): turn them on from the site's Optimize card", err)
			}
		}
		s.audited(r, p, "phpapp.install", app.Name+" on "+site.Domain, nil)
		res := map[string]any{"app": app.Title, "version": out["version"], "url": out["url"], "admin": out["admin"], "finish": app.Finish}
		if app.Finish == "browser" {
			res["database"] = map[string]string{"name": name, "user": name, "password": dbPass, "host": "localhost"}
			j.logf("%s is ready to finish in the browser at %s", app.Title, out["url"])
		} else {
			label, user := "user", "admin"
			if out["user"] != "" {
				user = out["user"]
			}
			if app.SignIn == "email" {
				label = "email"
			}
			res["login"] = []map[string]string{{"label": label, "value": user}, {"label": "password", "value": password}}
			j.logf("%s is installed. Sign in at %s", app.Title, out["admin"])
		}
		return res, nil
	})
	return map[string]any{"job": j.ID, "note": fmt.Sprintf("Installing %s %s", app.Title, app.Version)}, nil
}

// phpAppIs records which app a site runs.
func (s *Server) phpAppIs(site, title, version string) {
	s.store.Update(func(st *store.State) error {
		if x := st.SiteByID(site); x != nil {
			x.PHPApp = strings.TrimSpace(title + " " + version)
		}
		return nil
	})
}

// phpAppsHere are the apps on these sites that are updated from the panel,
// by site ID.
func (s *Server) phpAppsHere(ctx context.Context, sites []*store.Site) (map[string]helper.PHPAppVersion, error) {
	list := []ols.Site{}
	for _, x := range sites {
		if x.Kind == "php" {
			list = append(list, toOLS(x))
		}
	}
	out := map[string]helper.PHPAppVersion{}
	if len(list) == 0 {
		return out, nil
	}
	resp, err := s.call(ctx, nil, "phpapp.versions", map[string]any{"sites": list})
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(resp.Result, &out)
}

// getPHPApp says which version of an app a site runs, for one that's
// updated from the panel, however it got there; "app" is null for others.
func (s *Server) getPHPApp(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	here, err := s.phpAppsHere(ctx, []*store.Site{site})
	if err != nil {
		return nil, err
	}
	out := map[string]any{"app": nil}
	if v, ok := here[site.ID]; ok {
		out["app"] = v
		if site.PHPApp != v.Title+" "+v.Version { // updated by hand, or copied in
			s.phpAppIs(site.ID, v.Title, v.Version)
		}
	}
	return out, nil
}

func (s *Server) updatePHPApp(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	if site.Kind != "php" {
		return nil, errf(http.StatusBadRequest, "PHP apps go on a PHP site")
	}
	j := s.startJob("Update the app on "+site.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		done := func(what string, err error) {
			s.audited(r, p, "phpapp.update", strings.TrimSpace(what+" on "+site.Domain), err)
		}
		s.freshAppList(ctx, j)
		if err := s.needRestic(ctx, j); err != nil {
			done("", err)
			return nil, err
		}
		maria, pg := s.siteDBs(site.ID)
		resp, err := s.call(ctx, j, "phpapp.update", map[string]any{"site": toOLS(site), "databases": maria, "pgDatabases": pg})
		var res helper.PHPAppUpdated
		json.Unmarshal(resp.Result, &res)
		done(strings.TrimSpace(res.App+" "+res.Version), err)
		if err != nil {
			return nil, err
		}
		s.phpAppIs(site.ID, res.App, res.Version)
		if res.Safety != "" {
			j.logf("The safety snapshot from before is in the site's Backups")
		}
		return res, nil
	})
	return map[string]string{"job": j.ID}, nil
}

// phpAppChecks are Doctor's findings about the apps that are updated from
// the panel.
func (s *Server) phpAppChecks(ctx context.Context) []Check {
	var sites []*store.Site
	s.store.View(func(st *store.State) {
		for _, x := range st.LiveSites() {
			if x.Kind == "php" {
				c := *x
				sites = append(sites, &c)
			}
		}
	})
	here, err := s.phpAppsHere(ctx, sites)
	if err != nil {
		return nil
	}
	var out []Check
	for _, x := range sites {
		v, ok := here[x.ID]
		if !ok || (!v.Newer && !v.Unsafe) {
			continue
		}
		c := Check{ID: "phpapp-" + x.ID, Level: "warn", Title: fmt.Sprintf("%s: %s %s is out", x.Domain, v.Title, v.Newest),
			Detail: "It runs " + v.Version + ".",
			Fix:    "Open the site and click Update on its app's card. A safety snapshot is taken first."}
		if v.Unsafe {
			c.Level, c.Title = "bad", fmt.Sprintf("%s runs %s %s, which has a known security problem", x.Domain, v.Title, v.Version)
			c.Detail = "It's fixed since " + applist.Current().SafeFrom[v.App] + "."
		}
		if v.Why != "" {
			c.Fix = v.Why + "."
		}
		out = append(out, c)
	}
	return out
}
