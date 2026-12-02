package panel

// Offsite copies of backups, the recovery kit, and recovering sites onto a
// new server from both.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/balancer"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/runtimes"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

const kitKind = "project-own-recovery-kit"

// kitSite is one site in the recovery kit: enough to set it up again and
// open its backups.
type kitSite struct {
	ID          string   `json:"id"`
	Domain      string   `json:"domain"`
	Aliases     []string `json:"aliases,omitempty"`
	Kind        string   `json:"kind"`
	PHPVersion  string   `json:"phpVersion,omitempty"`
	Databases   []string `json:"databases,omitempty"`
	PGDatabases []string `json:"pgDatabases,omitempty"` // PostgreSQL's; Databases are MariaDB's
	Key         string   `json:"key"`
	// Node.js and Python sites: how the app starts, and its settings (which
	// live outside the site's folder, so they're not in its backups).
	Start   string            `json:"start,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Runtime string            `json:"runtime,omitempty"` // its runtime version, such as node@22
	Worker  bool              `json:"worker,omitempty"`  // no website
	// PHP sites: their Optimize settings (background jobs, XML-RPC and so on).
	Tune ols.Tune `json:"tune,omitempty"`
	// Load balancers: their backends and health check page.
	Backends   []balancer.Backend `json:"backends,omitempty"`
	HealthPath string             `json:"healthPath,omitempty"`
}

// recoveryKit is the file the owner keeps somewhere safe, off the server.
type recoveryKit struct {
	Kind    string         `json:"kind"`
	Version int            `json:"version"`
	Server  string         `json:"server"`
	Created time.Time      `json:"created"`
	Offsite *store.Offsite `json:"offsite,omitempty"`
	Sites   []kitSite      `json:"sites"`
	Apps    []kitApp       `json:"apps,omitempty"` // apps and game servers
}

type offsiteSite struct {
	ID          string     `json:"id"`
	Domain      string     `json:"domain"`
	LastOffsite *time.Time `json:"lastOffsite,omitempty"`
	OffsiteErr  string     `json:"offsiteErr,omitempty"`
}

func (s *Server) getOffsite(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	out := map[string]any{}
	var sites []offsiteSite
	var kitAt time.Time
	stale := 0
	s.store.View(func(st *store.State) {
		out["offsite"] = st.Settings.Offsite
		kitAt = st.Settings.KitAt
		stale = notInKit(st)
		for _, o := range backupOwners(st) {
			v := offsiteSite{ID: o.ID, Domain: o.Label}
			if pl := st.PlanFor(o.ID); pl != nil {
				v.LastOffsite, v.OffsiteErr = pl.LastOffsite, pl.OffsiteErr
			}
			sites = append(sites, v)
		}
	})
	if sites == nil {
		sites = []offsiteSite{}
	}
	out["sites"], out["kitMissing"], out["kitAt"] = sites, stale, nil
	if !kitAt.IsZero() {
		out["kitAt"] = kitAt
	}
	out["server"], _ = os.Hostname()
	if o, _ := out["offsite"].(*store.Offsite); o != nil && o.Kind == "s3" {
		// whether a hacked server could delete the copies (Object Lock)
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if resp, err := s.call(ctx, nil, "offsite.protection", nil); err == nil {
			out["protection"] = resp.Result
		}
	}
	return out, nil
}

func (s *Server) offsiteKey(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "offsite.key", nil)
	if err != nil {
		return nil, err
	}
	var out map[string]string
	json.Unmarshal(resp.Result, &out)
	return out, nil
}

// setOffsite connects a destination (checking it can write there), then
// copies every site's backups to it.
func (s *Server) setOffsite(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	var c helper.OffsiteConfig
	if err := decodeBody(r, &c); err != nil {
		return nil, err
	}
	if err := c.Check(); err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	j := s.startJob("Connect offsite copies", p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		_, err := s.call(ctx, j, "offsite.configure", c)
		where := c.Kind + " " + c.Bucket + c.Host + "/" + c.Path
		s.audited(r, p, "offsite.connect", where, err)
		if err != nil {
			return nil, err
		}
		s.store.Update(func(st *store.State) error {
			st.Settings.Offsite = &store.Offsite{Kind: c.Kind, Endpoint: c.Endpoint, Region: c.Region, Bucket: c.Bucket,
				AccessKey: c.AccessKey, Host: c.Host, Port: c.Port, User: c.User, Path: c.Path,
				ConnectedAt: time.Now().UTC(), ConnectedBy: p.user.Username}
			return nil
		})
		s.copyAllOffsite(ctx, j)
		return nil, nil
	})
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) removeOffsite(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	_, err := s.call(ctx, nil, "offsite.remove", nil)
	if err == nil {
		err = s.store.Update(func(st *store.State) error {
			st.Settings.Offsite = nil
			for _, pl := range st.Plans {
				pl.LastOffsite, pl.OffsiteErr = nil, ""
			}
			return nil
		})
	}
	s.audited(r, p, "offsite.remove", "", err)
	if err != nil {
		return nil, err
	}
	return s.getOffsite(r, p)
}

func (s *Server) copyOffsiteNow(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	if !s.offsiteOn() {
		return nil, errf(http.StatusConflict, "set up offsite copies first")
	}
	j := s.startJob("Copy backups offsite", p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		failed := s.copyAllOffsite(ctx, j)
		var err error
		if failed > 0 {
			err = fmt.Errorf("%s couldn't be copied; see above", plural(failed, "site", "sites"))
		}
		s.audited(r, p, "offsite.copy", "all sites", err)
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) offsiteOn() bool {
	on := false
	s.store.View(func(st *store.State) { on = st.Settings.Offsite != nil })
	return on
}

// copyAllOffsite copies every site's backups and returns how many failed.
func (s *Server) copyAllOffsite(ctx context.Context, j *Job) int {
	var sites []*store.Site
	for _, site := range s.liveSites() {
		if site.AppID == "" {
			sites = append(sites, site)
		}
	}
	failed := 0
	for _, site := range sites {
		if j != nil {
			j.logf("Copying %s", site.Domain)
		}
		if err := s.copyOffsite(ctx, j, site); err != nil {
			failed++
		}
	}
	// Apps and game servers with backups (offsite.copy skips any without).
	var recs []store.App
	s.store.View(func(st *store.State) {
		for _, a := range st.Apps {
			recs = append(recs, *a)
		}
	})
	for _, a := range recs {
		if err := s.copyOffsiteID(ctx, j, a.ID, a.Name); err != nil {
			failed++
		}
	}
	return failed
}

// copyOffsite copies one site's backups and records how it went.
func (s *Server) copyOffsite(ctx context.Context, j *Job, site *store.Site) error {
	return s.copyOffsiteID(ctx, j, site.ID, site.Domain)
}

// copyOffsiteID copies the backups of a site or app (by its ID), named
// label in messages.
func (s *Server) copyOffsiteID(ctx context.Context, j *Job, id, label string) error {
	_, err := s.call(ctx, j, "offsite.copy", map[string]string{"siteId": id})
	now := time.Now().UTC()
	s.store.Update(func(st *store.State) error {
		pl := st.PlanFor(id)
		if pl == nil {
			return nil
		}
		if err == nil {
			pl.LastOffsite, pl.OffsiteErr = &now, ""
		} else {
			pl.OffsiteErr = err.Error()
		}
		return nil
	})
	if err != nil && j != nil {
		j.logf("%s: %v", label, err)
	}
	return err
}

// getKit is the recovery kit: every site's backup key, with what's needed
// to set the site up again. Only owners can download it, and each download
// is in the activity log.
func (s *Server) getKit(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "backup.keys", nil)
	if err != nil {
		return nil, err
	}
	var keys map[string]string
	json.Unmarshal(resp.Result, &keys)
	kit := recoveryKit{Kind: kitKind, Version: 1, Created: time.Now().UTC(), Sites: []kitSite{}}
	s.store.View(func(st *store.State) {
		kit.Server = st.Settings.ServerName
		kit.Offsite = st.Settings.Offsite
		for _, site := range st.Sites {
			key := keys[site.ID]
			// A load balancer has no files to back up: its settings are all it needs.
			if site.DeletedAt != nil || site.AppID != "" || (key == "" && site.Kind != "balancer") {
				continue
			}
			ks := kitSite{ID: site.ID, Domain: site.Domain, Aliases: site.Aliases, Kind: site.Kind, PHPVersion: site.PHPVersion, Key: key, Start: site.Start,
				Runtime: site.Runtime, Worker: site.Worker, Tune: site.Tune, Backends: site.Backends, HealthPath: site.HealthPath}
			for _, d := range st.Databases {
				if d.SiteID != site.ID {
					continue
				}
				if engineOf(d) == "postgresql" {
					ks.PGDatabases = append(ks.PGDatabases, d.Name)
				} else {
					ks.Databases = append(ks.Databases, d.Name)
				}
			}
			kit.Sites = append(kit.Sites, ks)
		}
		kit.Apps = kitApps(st, keys)
	})
	for i, ks := range kit.Sites {
		if ks.Start == "" {
			continue
		}
		var site *store.Site
		s.store.View(func(st *store.State) {
			if x := st.SiteByID(ks.ID); x != nil {
				c := *x
				site = &c
			}
		})
		if site == nil {
			continue
		}
		if resp, err := s.call(ctx, nil, "runtime.env.get", map[string]any{"site": toOLS(site)}); err == nil {
			json.Unmarshal(resp.Result, &kit.Sites[i].Env)
		}
	}
	s.store.Update(func(st *store.State) error {
		st.Settings.KitAt, st.Settings.KitSites = kit.Created, nil
		for _, ks := range kit.Sites {
			st.Settings.KitSites = append(st.Settings.KitSites, ks.ID)
		}
		for _, ka := range kit.Apps {
			st.Settings.KitSites = append(st.Settings.KitSites, ka.ID)
		}
		return nil
	})
	s.audited(r, p, "backup.kit", plural(len(kit.Sites), "site", "sites")+", "+plural(len(kit.Apps), "app", "apps"), nil)
	return kit, nil
}

// offsiteList lists the sites the destination has backups of.
func (s *Server) offsiteList(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	ids := s.localStores(ctx) // copied back here from a PC, say
	if s.offsiteOn() {
		resp, err := s.call(ctx, nil, "offsite.list", nil)
		if err != nil {
			return nil, err
		}
		var there []string
		json.Unmarshal(resp.Result, &there)
		for _, id := range there {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	return map[string]any{"ids": ids, "offsite": s.offsiteOn()}, nil
}

// localStores are the backup stores on this server.
func (s *Server) localStores(ctx context.Context) []string {
	ids := []string{}
	if resp, err := s.call(ctx, nil, "backup.local", nil); err == nil {
		json.Unmarshal(resp.Result, &ids)
	}
	return ids
}

// recoverSites sets sites from a recovery kit up again on this server and
// restores each one's newest backup from the offsite copy.
func (s *Server) recoverSites(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	var a struct {
		Kit   recoveryKit `json:"kit"`
		Sites []string    `json:"sites"`
		// At brings them back as they were then (S3 storage that keeps
		// versions), from before a hacked server deleted or spoiled them.
		At time.Time `json:"at"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if a.Kit.Kind != kitKind || a.Kit.Version != 1 {
		return nil, errf(http.StatusBadRequest, "that isn't a Project OWN recovery kit")
	}
	if !a.At.IsZero() && a.At.After(time.Now()) {
		return nil, errf(http.StatusBadRequest, "pick a time in the past")
	}
	var picked []kitSite
	for _, ks := range a.Kit.Sites {
		if !slices.Contains(a.Sites, ks.ID) {
			continue
		}
		if err := checkKitSite(ks); err != nil {
			return nil, errf(http.StatusBadRequest, ks.Domain+": "+err.Error())
		}
		var clash string
		s.store.View(func(st *store.State) {
			if st.SiteByID(ks.ID) != nil {
				clash = ks.Domain + " is already on this server"
			}
			for _, d := range append([]string{ks.Domain}, ks.Aliases...) {
				if x := st.SiteByDomain(d); x != nil {
					clash = fmt.Sprintf("%s is already used by the site %s", d, x.Domain)
				}
			}
			for _, db := range append(slices.Clone(ks.Databases), ks.PGDatabases...) {
				if st.DatabaseByName(db) != nil {
					clash = "a database called " + db + " already exists"
				}
			}
		})
		if clash != "" {
			return nil, errf(http.StatusConflict, clash)
		}
		picked = append(picked, ks)
	}
	var pickedApps []kitApp
	for _, ka := range a.Kit.Apps {
		if !slices.Contains(a.Sites, ka.ID) {
			continue
		}
		if err := s.checkKitApp(ka); err != nil {
			var he *apiError
			if errors.As(err, &he) {
				return nil, err
			}
			return nil, errf(http.StatusBadRequest, ka.Name+": "+err.Error())
		}
		pickedApps = append(pickedApps, ka)
	}
	if len(picked)+len(pickedApps) == 0 {
		return nil, errf(http.StatusBadRequest, "pick at least one site or app to bring back")
	}
	if !s.offsiteOn() {
		// with no offsite copies, only stores already here (copied back from a PC)
		local := s.localStores(r.Context())
		for _, ks := range picked {
			if ks.Kind != "balancer" && !slices.Contains(local, ks.ID) {
				return nil, errf(http.StatusConflict, "set up offsite copies first, with the same place the old server used, or put "+ks.Domain+"'s backup store in /var/backups/own/"+ks.ID)
			}
		}
		for _, ka := range pickedApps {
			if !slices.Contains(local, ka.ID) {
				return nil, errf(http.StatusConflict, "set up offsite copies first, with the same place the old server used, or put "+ka.Name+"'s backup store in /var/backups/own/"+ka.ID)
			}
		}
	}
	j := s.startJob("Recover sites", p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		results := []map[string]any{}
		failed := 0
		for _, ks := range picked {
			j.logf("— %s", ks.Domain)
			res, err := s.recoverOne(ctx, j, ks, a.At)
			s.audited(r, p, "backup.recover", ks.Domain, err)
			out := map[string]any{"domain": ks.Domain, "ok": err == nil}
			if err != nil {
				failed++
				out["error"] = err.Error()
				j.logf("%s wasn't brought back: %v", ks.Domain, err)
			} else {
				out["loads"], out["backupTime"] = res.Loads, res.Time
			}
			results = append(results, out)
		}
		for _, ka := range pickedApps {
			label := ka.Name
			if ka.Domain != "" {
				label = ka.Domain
			}
			j.logf("— %s", label)
			err := s.recoverApp(ctx, j, ka, a.At)
			s.audited(r, p, "backup.recover", label, err)
			out := map[string]any{"domain": label, "ok": err == nil, "loads": err == nil}
			if err != nil {
				failed++
				out["error"] = err.Error()
				j.logf("%s wasn't brought back: %v", label, err)
			}
			results = append(results, out)
		}
		s.refreshSecurity(ctx, j)
		var err error
		if failed > 0 {
			err = fmt.Errorf("%d of %s couldn't be brought back; see above", failed, plural(len(picked)+len(pickedApps), "site or app", "sites and apps"))
		}
		return map[string]any{"sites": results}, err
	})
	return map[string]string{"job": j.ID}, nil
}

// checkKitSite checks a site from an uploaded kit as strictly as a new one.
func checkKitSite(ks kitSite) error {
	if err := validate.ID(ks.ID); err != nil {
		return err
	}
	for _, d := range append([]string{ks.Domain}, ks.Aliases...) {
		if err := validate.Domain(d); err != nil {
			return err
		}
	}
	if ks.Tune != (ols.Tune{}) {
		if err := (ols.Site{ID: ks.ID, Domain: ks.Domain, Kind: ks.Kind, PHPVersion: ks.PHPVersion, SysUser: ols.SysUser(ks.ID), Tune: ks.Tune}).Validate(); err != nil {
			return err
		}
	}
	switch ks.Kind {
	case "balancer":
		path := ks.HealthPath
		if path == "" {
			path = "/"
		}
		if err := balancer.Check(ks.Backends, path, 0); err != nil {
			return err
		}
	case "php":
		if err := validate.PHPVersion(ks.PHPVersion); err != nil {
			return err
		}
	case "static":
	default:
		if _, ok := runtimes.KindOf(ks.Kind); !ok {
			return fmt.Errorf("sites of kind %q can't be brought back this way", ks.Kind)
		}
		if err := helper.CheckStart(ks.Start); err != nil {
			return err
		}
		if _, _, err := runtimes.Parse(ks.Kind, ks.Runtime); err != nil {
			return err
		}
	}
	for _, d := range append(slices.Clone(ks.Databases), ks.PGDatabases...) {
		if err := validate.DBName(d); err != nil {
			return err
		}
	}
	if ks.Key == "" && ks.Kind != "balancer" {
		return fmt.Errorf("the kit has no backup key for it")
	}
	return nil
}

// recoverOne installs what the site needs, sets it up with its old ID, and
// restores its newest backup.
func (s *Server) recoverOne(ctx context.Context, j *Job, ks kitSite, at time.Time) (*helper.RecoverResult, error) {
	si := s.sysInfo(ctx)
	var need []string
	for _, pk := range []string{webServerOf(si), "restic"} {
		if !si.Packages[pk] {
			need = append(need, pk)
		}
	}
	if ks.Kind == "php" && !si.Packages["php"+ks.PHPVersion] && !si.Partial["php"+ks.PHPVersion] {
		need = append(need, "php"+ks.PHPVersion)
	}
	if len(ks.Databases) > 0 && !si.Packages["mariadb"] {
		need = append(need, "mariadb")
	}
	if len(ks.PGDatabases) > 0 && !si.Packages["postgresql"] {
		need = append(need, "postgresql")
	}
	kind, runsApp := runtimes.KindOf(ks.Kind)
	if runsApp && ks.Runtime == "" && kind.Package != "" && !si.Packages[kind.Package] {
		need = append(need, kind.Package)
	}
	if len(need) > 0 {
		j.logf("Installing what it needs: %s", titles(need))
		if _, err := s.call(ctx, j, "pkg.install", map[string]any{"names": need}); err != nil {
			return nil, err
		}
		s.refreshFirewall(ctx, j)
	}
	site := &store.Site{ID: ks.ID, Domain: strings.ToLower(ks.Domain), Aliases: ks.Aliases, Kind: ks.Kind, PHPVersion: ks.PHPVersion,
		SysUser: ols.SysUser(ks.ID), Root: ols.Site{Domain: ks.Domain}.Root(), SSL: "selfsigned", CreatedAt: time.Now().UTC()}
	if ks.Kind == "php" {
		site.Tune = ks.Tune
	}
	if ks.Kind == "balancer" {
		site.Backends, site.HealthPath = ks.Backends, ks.HealthPath
	}
	if runsApp {
		site.Runtime, site.Worker = ks.Runtime, ks.Worker
		// An app gets a free port here; the old one may be taken.
		port, release, err := s.reservePort(site.Domain, 30000, 40000)
		if err != nil {
			return nil, err
		}
		defer release()
		site.ProxyPort, site.Start = port, ks.Start
	}
	if _, err := s.call(ctx, j, "site.prepare", toOLS(site)); err != nil {
		return nil, err
	}
	if _, err := s.call(ctx, j, "ols.apply", s.olsConfig(append(s.liveSites(), site))); err != nil {
		s.dropSite(ctx, j, site)
		return nil, err
	}
	schedule := "daily"
	if site.Kind == "balancer" {
		schedule = "off"
	}
	s.store.Update(func(st *store.State) error {
		st.Sites = append(st.Sites, site)
		st.Plans = append(st.Plans, &store.BackupPlan{SiteID: site.ID, Schedule: schedule, KeepLast: 14})
		return nil
	})
	if site.Kind == "balancer" {
		// Nothing to restore: it's back as soon as its settings are.
		j.logf("%s is back, sending visitors to %s", site.Domain, backendList(site.Backends))
		return &helper.RecoverResult{}, nil
	}
	resp, err := s.call(ctx, j, "backup.recover", map[string]any{"site": toOLS(site), "key": ks.Key, "databases": ks.Databases, "pgDatabases": ks.PGDatabases, "at": at})
	if err != nil {
		// Keep the site: its folder and settings are fine, and the restore
		// can be tried again from its Backups tab once the problem is fixed.
		return nil, err
	}
	var res helper.RecoverResult
	json.Unmarshal(resp.Result, &res)
	if site.Start != "" {
		// Its settings first, then start it on its restored code.
		if len(ks.Env) > 0 {
			if _, err := s.call(ctx, j, "runtime.env.set", map[string]any{"site": toOLS(site), "env": ks.Env}); err != nil {
				j.logf("Its settings couldn't be put back: %v", err)
			}
		}
		_, err := s.call(ctx, j, "runtime.apply", map[string]any{"site": toOLS(site), "start": site.Start})
		res.Loads = err == nil
		if err != nil {
			j.logf("Its app didn't start: %v", err)
		}
	}
	s.store.Update(func(st *store.State) error {
		// Its key is the one in the kit it came back from.
		if !slices.Contains(st.Settings.KitSites, site.ID) {
			st.Settings.KitSites = append(st.Settings.KitSites, site.ID)
		}
		for _, db := range ks.Databases {
			if st.DatabaseByName(db) == nil {
				st.Databases = append(st.Databases, &store.Database{ID: auth.RandomID(), Name: db, User: db, SiteID: site.ID, Engine: "mariadb", CreatedAt: time.Now().UTC()})
			}
		}
		for _, db := range ks.PGDatabases {
			if st.DatabaseByName(db) == nil {
				st.Databases = append(st.Databases, &store.Database{ID: auth.RandomID(), Name: db, User: db, SiteID: site.ID, Engine: "postgresql", CreatedAt: time.Now().UTC()})
			}
		}
		return nil
	})
	return &res, nil
}

// notInKit counts the sites with backups whose key isn't in the owner's
// recovery kit. A site without a backup yet has no key to put in it.
func notInKit(st *store.State) int {
	n := 0
	for _, o := range backupOwners(st) {
		if slices.Contains(st.Settings.KitSites, o.ID) {
			continue
		}
		if pl := st.PlanFor(o.ID); pl != nil && pl.LastOK != nil {
			n++
		}
	}
	return n
}

// backupOwner is a site or app whose backups Project OWN keeps.
type backupOwner struct{ ID, Label string }

// backupOwners lists the sites (not in the bin, not an app's) and the apps
// and game servers, each with a name people recognise.
func backupOwners(st *store.State) []backupOwner {
	var out []backupOwner
	for _, site := range st.Sites {
		if site.DeletedAt == nil && site.AppID == "" {
			out = append(out, backupOwner{site.ID, site.Domain})
		}
	}
	for _, a := range st.Apps {
		label := a.Name
		if x := st.SiteByID(a.SiteID); x != nil {
			label = x.Domain
		} else if a.Public != "" {
			label = a.Name + " (port " + a.Public + ")"
		}
		out = append(out, backupOwner{a.ID, label})
	}
	return out
}

// offsiteChecks are Doctor's checks for offsite copies and the kit.
func (s *Server) offsiteChecks() []Check {
	var out []Check
	s.store.View(func(st *store.State) {
		if st.Settings.Offsite == nil {
			return
		}
		var failing, late []string
		missing := notInKit(st)
		for _, o := range backupOwners(st) {
			pl := st.PlanFor(o.ID)
			if pl == nil || pl.LastOK == nil {
				continue // no backups to copy yet
			}
			switch {
			case pl.OffsiteErr != "":
				failing = append(failing, o.Label)
			case pl.LastOffsite == nil || pl.LastOK.Sub(*pl.LastOffsite) > 2*time.Hour:
				late = append(late, o.Label)
			}
		}
		if len(failing) > 0 {
			out = append(out, Check{ID: "offsite-failing", Level: "bad", Title: "Offsite copies are failing: " + strings.Join(failing, ", "),
				Fix: "Open Backups to see the error. Check the destination still exists and its key or password still works, then click Copy now."})
		}
		if len(late) > 0 {
			out = append(out, Check{ID: "offsite-late", Level: "warn", Title: "Not copied offsite since the last backup: " + strings.Join(late, ", "),
				Fix: "Open Backups and click Copy now."})
		}
		if missing > 0 {
			title := "Download the recovery kit"
			if !st.Settings.KitAt.IsZero() {
				title = "Download the recovery kit again: " + plural(missing, "site or app is", "sites or apps are") + " newer than yours"
			}
			out = append(out, Check{ID: "recovery-kit", Level: "warn", Title: title,
				Fix: "Open Backups and download it. Without the kit, the offsite copies can't be opened if this server is lost. Keep it somewhere safe, off this server."})
		}
	})
	return out
}
