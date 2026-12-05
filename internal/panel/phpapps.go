package panel

// One-click PHP apps (package phpapps), installed into an empty PHP site
// with a database and an admin account made for them.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/auth"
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
		s.store.Update(func(st *store.State) error {
			if x := st.SiteByID(site.ID); x != nil {
				x.PHPApp = app.Title + " " + app.Version
			}
			return nil
		})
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
		res := map[string]any{"app": app.Title, "version": app.Version, "url": out["url"], "admin": out["admin"], "finish": app.Finish}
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
