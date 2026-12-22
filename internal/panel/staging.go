package panel

// Staging copies: a copy of a site at another domain, with its own copy of
// the site's databases, to try changes on; pushed back to the live site
// when they're right. The helper copies (see helper/staging.go); the panel
// makes the copy's site, its databases' records, its deploy settings and
// its app's settings, and keeps which site and databases it copies.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/runtimes"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

type stagingDBArg struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Engine string `json:"engine"`
}

// stagingKindOK says whether a site can have a staging copy: PHP, static
// and app sites, not a copy itself, nor an app from the catalogue, a
// forward to an app run by hand, a load balancer or a worker (a second
// copy of a bot would answer as the first).
func stagingKindOK(site *store.Site) error {
	_, runsApp := runtimes.KindOf(site.Kind)
	switch {
	case site.StagingOf != "":
		return errf(http.StatusBadRequest, "this is a staging copy already: push it to its live site, or make another copy from the live site")
	case site.AppID != "":
		return errf(http.StatusBadRequest, "an app from the catalogue has no staging copy: back it up before changes instead")
	case site.Worker:
		return errf(http.StatusBadRequest, "a worker has no staging copy: a second copy would answer as the first")
	case site.Kind == "php", site.Kind == "static", runsApp:
		return nil
	}
	return errf(http.StatusBadRequest, "staging copies are for PHP, static and app sites")
}

// makeStaging makes a staging copy of a site.
func (s *Server) makeStaging(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errf(http.StatusForbidden, "only owners and admins can add sites")
	}
	live, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	if err := stagingKindOK(live); err != nil {
		return nil, err
	}
	var a struct {
		Domain string `json:"domain"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	domain := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(trimLower(a.Domain), "https://"), "http://"), "/")
	if domain == "" {
		domain = "staging." + live.Domain
	}
	if err := validate.Domain(domain); err != nil {
		return nil, err
	}
	var clash string
	var liveDBs []*store.Database
	var deploy *store.Deploy
	s.store.View(func(st *store.State) {
		if x := st.SiteByDomain(domain); x != nil {
			clash = fmt.Sprintf("%s is already used by the site %s", domain, x.Domain)
		}
		for _, d := range st.Databases {
			if d.SiteID == live.ID {
				c := *d
				liveDBs = append(liveDBs, &c)
			}
		}
		if d := st.DeployFor(live.ID); d != nil {
			c := *d
			deploy = &c
		}
	})
	if clash != "" {
		return nil, errf(http.StatusConflict, clash)
	}
	_, runsApp := runtimes.KindOf(live.Kind)
	release := func() {}
	port := 0
	if runsApp {
		port, release, err = s.reservePort(domain, 30000, 40000)
		if err != nil {
			return nil, err
		}
	}
	id := auth.RandomID()
	site := &store.Site{ID: id, Domain: domain, Kind: live.Kind, PHPVersion: live.PHPVersion, ProxyPort: port, Start: live.Start,
		Runtime: live.Runtime, PHPApp: live.PHPApp, Tune: live.Tune, StagingOf: live.ID,
		SysUser: ols.SysUser(id), Root: ols.Site{Domain: domain}.Root(), SSL: "selfsigned", CreatedAt: time.Now().UTC()}
	var pairs []stagingDBArg
	for _, d := range liveDBs {
		pairs = append(pairs, stagingDBArg{From: d.Name, To: dbNameFor(domain), Engine: engineOf(d)})
	}
	j := s.startJob("Make a staging copy of "+live.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		defer release()
		fail := func(err error) (any, error) {
			for _, d := range pairs {
				s.call(context.Background(), nil, "db.drop", map[string]string{"name": d.To, "user": d.To, "engine": d.Engine})
			}
			s.dropSite(context.Background(), j, site)
			s.call(context.Background(), j, "ols.apply", s.olsConfig(s.liveSites()))
			s.audited(r, p, "staging.make", live.Domain+" → "+domain, err)
			return nil, err
		}
		j.logf("Setting up %s", domain)
		if _, err := s.call(ctx, j, "site.prepare", toOLS(site)); err != nil {
			return fail(err)
		}
		if _, err := s.call(ctx, j, "ols.apply", s.olsConfig(append(s.liveSites(), site))); err != nil {
			return fail(err)
		}
		resp, err := s.call(ctx, j, "staging.copy", map[string]any{"from": toOLS(live), "to": toOLS(site), "files": true, "dbs": pairs})
		if err != nil {
			return fail(err)
		}
		var res helper.StagingResult
		json.Unmarshal(resp.Result, &res)
		err = s.store.Update(func(st *store.State) error {
			st.Sites = append(st.Sites, site)
			for _, d := range pairs {
				st.Databases = append(st.Databases, &store.Database{ID: auth.RandomID(), Name: d.To, User: d.To, SiteID: site.ID,
					Engine: d.Engine, CopyOf: d.From, CreatedAt: time.Now().UTC()})
			}
			// backups off: the live site has its own, and a push takes a safety snapshot of it
			st.Plans = append(st.Plans, &store.BackupPlan{SiteID: site.ID, Schedule: "off", KeepLast: 14})
			if deploy != nil {
				// the same repository, deployed only by hand: pick its branch
				st.Deploys = append(st.Deploys, &store.Deploy{SiteID: site.ID, Repo: deploy.Repo, Branch: deploy.Branch, WebDir: deploy.WebDir,
					Build: deploy.Build, Shared: deploy.Shared, HookSecret: auth.RandomString(24)})
			}
			return nil
		})
		if err != nil {
			return fail(err)
		}
		if site.Start != "" {
			s.copyAppSettings(ctx, j, live, site, pairs)
		}
		s.audited(r, p, "staging.make", live.Domain+" → "+domain, nil)
		s.refreshSecurity(ctx, nil)
		open := "Point its DNS at this server to open it"
		if isLocalOnly(domain) {
			open = "Open it at " + validate.SiteURL(domain)
		}
		j.logf("%s is a staging copy of %s. %s; push it to %s when it's ready.", domain, live.Domain, open, live.Domain)
		return map[string]any{"siteId": site.ID, "domain": domain, "wordpress": res.WordPress, "notes": res.Notes}, nil
	})
	return map[string]any{"job": j.ID, "siteId": site.ID}, nil
}

// copyAppSettings gives an app's copy the app's settings, pointed at the
// copy's databases and address, and starts it.
func (s *Server) copyAppSettings(ctx context.Context, j *Job, from, to *store.Site, pairs []stagingDBArg) {
	resp, err := s.call(ctx, j, "runtime.env.get", map[string]any{"site": toOLS(from)})
	env := map[string]string{}
	if err == nil {
		json.Unmarshal(resp.Result, &env)
	}
	for k, v := range env {
		env[k] = renameSettings(v, from.Domain, to.Domain, pairs, false)
	}
	if len(env) > 0 {
		if _, err := s.call(ctx, j, "runtime.env.set", map[string]any{"site": toOLS(to), "env": env}); err != nil {
			j.logf("Its app's settings couldn't be copied: %v", err)
		}
	}
	if _, err := s.call(ctx, j, "runtime.apply", map[string]any{"site": toOLS(to), "start": to.Start}); err != nil {
		j.logf("Its app didn't start: %v", err)
	}
}

// renameSettings changes a setting from one site's databases and address
// to another's; back, when reverse.
func renameSettings(v, fromDomain, toDomain string, pairs []stagingDBArg, reverse bool) string {
	for _, d := range pairs {
		from, to := d.From, d.To
		if reverse {
			from, to = to, from
		}
		v = regexp.MustCompile(`\b`+regexp.QuoteMeta(from)+`\b`).ReplaceAllString(v, to)
	}
	if reverse {
		fromDomain, toDomain = toDomain, fromDomain
	}
	return regexp.MustCompile(`//`+regexp.QuoteMeta(fromDomain)+`\b`).ReplaceAllString(v, "//"+toDomain)
}

// pushStaging pushes a staging copy's files, databases or both to its live
// site, a safety snapshot of the live site taken first.
func (s *Server) pushStaging(r *http.Request, p *principal) (any, error) {
	stg, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		Files    bool `json:"files"`
		Database bool `json:"database"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if !a.Files && !a.Database {
		return nil, errf(http.StatusBadRequest, "choose what to push: its files, its databases, or both")
	}
	if stg.StagingOf == "" {
		return nil, errf(http.StatusBadRequest, "this site isn't a staging copy")
	}
	var live *store.Site
	var pairs []stagingDBArg
	s.store.View(func(st *store.State) {
		if x := st.SiteByID(stg.StagingOf); x != nil && x.DeletedAt == nil {
			c := *x
			live = &c
		}
		if live == nil {
			return
		}
		for _, d := range st.Databases {
			if d.SiteID != stg.ID || d.CopyOf == "" {
				continue
			}
			if x := st.DatabaseByName(d.CopyOf); x != nil && x.SiteID == live.ID && engineOf(x) == engineOf(d) {
				pairs = append(pairs, stagingDBArg{From: d.Name, To: x.Name, Engine: engineOf(d)})
			}
		}
	})
	if live == nil {
		return nil, errf(http.StatusBadRequest, "its live site isn't here any more")
	}
	if !p.can(live.ID, store.LevelManage) {
		return nil, errNotAllowed
	}
	if a.Database && len(pairs) == 0 {
		return nil, errf(http.StatusBadRequest, "the copy has no databases of the live site's to push")
	}
	dbs := pairs
	if !a.Database {
		dbs = nil
	}
	what := map[bool]string{true: "files and databases", false: "files"}[a.Files && a.Database]
	if !a.Files {
		what = "databases"
	}
	j := s.startJob("Push "+stg.Domain+" to "+live.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		resp, err := s.call(ctx, j, "staging.copy", map[string]any{"from": toOLS(stg), "to": toOLS(live), "files": a.Files, "dbs": dbs, "push": true})
		var res helper.StagingResult
		if resp.Result != nil {
			json.Unmarshal(resp.Result, &res)
		}
		s.audited(r, p, "staging.push", stg.Domain+" → "+live.Domain+": "+what, err)
		if err != nil {
			return map[string]any{"safetySnapshot": res.Safety}, err
		}
		if live.Start != "" && a.Files {
			if _, err := s.call(ctx, j, "runtime.apply", map[string]any{"site": toOLS(live), "start": live.Start}); err != nil {
				j.logf("%s's app didn't start again: %v", live.Domain, err)
			}
		}
		j.logf("%s now has %s's %s. The safety snapshot from before is in its Backups.", live.Domain, stg.Domain, what)
		return map[string]any{"safetySnapshot": res.Safety, "wordpress": res.WordPress}, nil
	})
	return map[string]any{"job": j.ID}, nil
}

// stagingView is what a site's page shows about staging: the live site of
// a copy, or the copies of a live site.
func stagingView(st *store.State, site *store.Site) map[string]any {
	out := map[string]any{}
	if site.StagingOf != "" {
		if x := st.SiteByID(site.StagingOf); x != nil {
			out["of"] = map[string]string{"id": x.ID, "domain": x.Domain}
		}
		return out
	}
	copies := []map[string]string{}
	for _, x := range st.Sites {
		if x.StagingOf == site.ID && x.DeletedAt == nil {
			copies = append(copies, map[string]string{"id": x.ID, "domain": x.Domain})
		}
	}
	out["copies"] = copies
	out["canCopy"] = stagingKindOK(site) == nil
	return out
}
