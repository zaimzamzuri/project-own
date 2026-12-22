package panel

// Apps and game servers in the recovery kit, and bringing them back.

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/projectownhq/own/internal/apps"
	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

// kitApp is an app in the recovery kit. Its passwords are inside its
// backups; the kit only needs what's chosen when installing, and the key.
type kitApp struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Domain   string            `json:"domain,omitempty"` // web apps
	MemoryMB int               `json:"memoryMb,omitempty"`
	Options  map[string]string `json:"options,omitempty"`
	Custom   *apps.CustomSpec  `json:"custom,omitempty"` // your own app's compose file
	Key      string            `json:"key"`
}

// kitApps lists the apps with a backup key for the kit.
func kitApps(st *store.State, keys map[string]string) []kitApp {
	out := []kitApp{}
	for _, a := range st.Apps {
		key := keys[a.ID]
		if key == "" {
			continue
		}
		ka := kitApp{ID: a.ID, Name: a.Name, MemoryMB: a.MemoryMB, Options: a.Options, Custom: a.Custom, Key: key}
		if site := st.SiteByID(a.SiteID); site != nil {
			ka.Domain = site.Domain
		}
		out = append(out, ka)
	}
	return out
}

// checkKitApp checks an app from an uploaded kit as strictly as a new one,
// and that nothing here has its ID or domain.
func (s *Server) checkKitApp(ka kitApp) error {
	if err := validate.ID(ka.ID); err != nil {
		return err
	}
	app, err := appOf(ka.Name, ka.Custom)
	if err != nil {
		return err
	}
	if ka.Custom != nil {
		if err := ka.Custom.Check(); err != nil {
			return err
		}
	}
	if app.Game != nil {
		if _, err := app.Game.CheckOptions(ka.Options); err != nil {
			return err
		}
	} else if err := validate.Domain(ka.Domain); err != nil {
		return err
	}
	if ka.Key == "" {
		return fmt.Errorf("the kit has no backup key for it")
	}
	var clash string
	s.store.View(func(st *store.State) {
		for _, a := range st.Apps {
			if a.ID == ka.ID {
				clash = app.Title + " is already on this server"
			}
		}
		if ka.Domain != "" {
			if x := st.SiteByDomain(ka.Domain); x != nil {
				clash = ka.Domain + " is already used by the site " + x.Domain
			}
		}
	})
	if clash != "" {
		return errf(http.StatusConflict, clash)
	}
	return nil
}

// recoverApp sets an app up again with its old ID (and site, for a web
// app), restores its newest backup and starts it.
func (s *Server) recoverApp(ctx context.Context, j *Job, ka kitApp, at time.Time) error {
	s.freshAppList(ctx, j)
	app, err := appOf(ka.Name, ka.Custom)
	if err != nil {
		return err
	}
	args := map[string]any{"id": ka.ID, "name": ka.Name, "key": ka.Key, "custom": ka.Custom}
	rec := &store.App{ID: ka.ID, Name: ka.Name, Version: app.Version, Custom: ka.Custom, CreatedAt: time.Now().UTC()}
	var site *store.Site
	if g := app.Game; g != nil {
		port, release := 0, func() {}
		if !g.Discover {
			if port, release, err = s.reserveGamePort(g); err != nil {
				return err
			}
		}
		defer release()
		opts, _ := g.CheckOptions(ka.Options)
		memory := ka.MemoryMB
		if g.MinHeapMB > 0 {
			si := s.sysInfo(ctx)
			if memory < g.MinHeapMB || (si.MemTotalMB > 0 && memory > si.MemTotalMB-256) {
				memory = defaultHeap(si.MemTotalMB, g.MinHeapMB)
			}
		}
		rec.Port, rec.Public, rec.MemoryMB, rec.Options = port, strconv.Itoa(port)+"/"+g.Protocol, memory, opts
		if g.Discover {
			rec.Public = ""
		}
		args["port"], args["memoryMb"], args["options"] = port, memory, opts
	} else {
		port, release, err := s.reserveApp(ka.Domain)
		if err != nil {
			return err
		}
		defer release()
		siteID := auth.RandomID()
		site = &store.Site{ID: siteID, Domain: ka.Domain, Kind: "proxy", ProxyPort: port, AppID: ka.ID,
			SysUser: ols.SysUser(siteID), Root: ols.Site{Domain: ka.Domain}.Root(), SSL: "selfsigned", CreatedAt: time.Now().UTC()}
		if _, err := s.call(ctx, j, "site.prepare", toOLS(site)); err != nil {
			return err
		}
		if _, err := s.call(ctx, j, "ols.apply", s.olsConfig(append(s.liveSites(), site))); err != nil {
			s.dropSite(ctx, j, site)
			return err
		}
		rec.Port, rec.SiteID = port, siteID
		args["port"], args["domain"] = port, ka.Domain
	}
	s.store.Update(func(st *store.State) error {
		if site != nil {
			st.Sites = append(st.Sites, site)
		}
		st.Apps = append(st.Apps, rec)
		st.Plans = append(st.Plans, defaultAppPlan(app, rec.ID))
		return nil
	})
	args["at"] = at
	resp, err := s.call(ctx, j, "appbackup.recover", args)
	if err != nil {
		j.logf("Removing what was set up, so it can be tried again")
		s.removeAppNow(ctx, j, rec.ID, true)
		return err
	}
	s.appIs(rec.ID, resp)
	s.store.Update(func(st *store.State) error {
		st.Settings.KitSites = append(st.Settings.KitSites, rec.ID) // its key is the kit's
		return nil
	})
	if app.Game != nil && app.Game.Discover {
		if _, err := s.discoverPorts(ctx, j, rec); err != nil {
			j.logf("%s is back, but its ports couldn't be read (%v): update it or reinstall to open them", app.Title, err)
		}
	}
	s.store.View(func(st *store.State) {
		for _, a := range st.Apps {
			if a.ID == rec.ID {
				rec.Public = a.Public
			}
		}
	})
	if rec.Public != "" {
		s.refreshFirewall(ctx, j)
	}
	return nil
}
