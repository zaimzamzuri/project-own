package panel

// A PHP site's Optimize card: what's on, and turning things on and off.
// Web server items (XML-RPC, keeping PHP warm, PHP's memory) are the
// site's settings, applied with the web config; background jobs are both
// (a setting in the app, and a timer the helper keeps in step with the
// sites); the rest are changed inside the app by the helper.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/optimize"
	"github.com/projectownhq/own/internal/store"
)

type optimizeItem struct {
	optimize.Item
	helper.ItemState
}

func (s *Server) phpSiteFor(r *http.Request, p *principal, level store.Level) (*store.Site, error) {
	site, err := s.siteFor(r, p, level)
	if err != nil {
		return nil, err
	}
	if site.Kind != "php" {
		return nil, errf(http.StatusBadRequest, "only PHP sites have an Optimize card")
	}
	return site, nil
}

// optimizeState asks the helper how the site's items stand.
func (s *Server) optimizeState(ctx context.Context, site *store.Site) (string, []optimizeItem, error) {
	resp, err := s.call(ctx, nil, "optimize.status", map[string]any{"site": toOLS(site)})
	if err != nil {
		return "", nil, err
	}
	var out struct {
		App    string                      `json:"app"`
		States map[string]helper.ItemState `json:"states"`
	}
	json.Unmarshal(resp.Result, &out)
	var items []optimizeItem
	for _, it := range optimize.For(out.App) {
		items = append(items, optimizeItem{Item: it, ItemState: out.States[it.ID]})
	}
	return out.App, items, nil
}

func (s *Server) getOptimize(r *http.Request, p *principal) (any, error) {
	site, err := s.phpSiteFor(r, p, store.LevelView)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	app, items, err := s.optimizeState(ctx, site)
	if err != nil {
		return nil, err
	}
	return map[string]any{"app": app, "items": items}, nil
}

// setOptimize turns an item on or off, runs an action, or (recommended)
// turns on every recommended item that's off and runs the recommended actions.
func (s *Server) setOptimize(r *http.Request, p *principal) (any, error) {
	site, err := s.phpSiteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		Item        string `json:"item"`
		On          bool   `json:"on"`
		Recommended bool   `json:"recommended"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if !a.Recommended {
		if _, ok := optimize.Get(a.Item); !ok {
			return nil, errf(http.StatusBadRequest, "unknown item")
		}
	}
	j := s.startJob("Optimize "+site.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		_, items, err := s.optimizeState(ctx, site)
		if err != nil {
			return nil, err
		}
		type step struct {
			id string
			on bool
		}
		var todo []step
		for _, it := range items {
			switch {
			case a.Recommended:
				if it.Recommended && it.Unavailable == "" && (it.Kind == "action" || (it.Kind == "switch" && !it.On)) {
					todo = append(todo, step{it.ID, true})
				}
			case it.ID == a.Item:
				// (something unavailable that's on can still be turned off)
				if it.Unavailable != "" && !(it.Kind == "switch" && it.On && !a.On) {
					return nil, fmt.Errorf("%s: %s", it.Title, it.Unavailable)
				}
				if it.Kind == "info" {
					return nil, fmt.Errorf("%s is a measurement, not a setting", it.Title)
				}
				todo = append(todo, step{it.ID, a.On || it.Kind == "action"})
			}
		}
		if len(todo) == 0 {
			if a.Recommended {
				j.logf("Everything recommended is already on")
				return map[string]any{"done": []string{}}, nil
			}
			return nil, fmt.Errorf("that isn't offered for this site")
		}
		var done []string
		for _, st := range todo {
			it, _ := optimize.Get(st.id)
			if err := s.optimizeOne(ctx, j, site.ID, it, st.on); err != nil {
				s.audited(r, p, "site.optimize", site.Domain+": "+it.ID, err)
				if a.Recommended {
					j.logf("%s: not done (%v)", it.Title, err)
					continue
				}
				return nil, err
			}
			s.audited(r, p, "site.optimize", fmt.Sprintf("%s: %s %s", site.Domain, it.ID, map[bool]string{true: "on", false: "off"}[st.on]), nil)
			j.logf("%s: %s", it.Title, map[bool]string{true: "done", false: "turned off"}[st.on || it.Kind == "action"])
			done = append(done, it.ID)
		}
		return map[string]any{"done": done}, nil
	})
	return map[string]string{"job": j.ID}, nil
}

// optimizeOne changes one item. Settings of the site are saved and applied
// with the web config; if that fails they go back as they were.
func (s *Server) optimizeOne(ctx context.Context, j *Job, siteID string, it optimize.Item, on bool) error {
	site := s.liveSite(siteID)
	if site == nil {
		return fmt.Errorf("the site is gone")
	}
	tune := site.Tune
	switch it.ID {
	case "wp-xmlrpc":
		tune.BlockXMLRPC = on
	case "php-warm":
		tune.KeepWarm = on
	case "nc-memory":
		tune.PHPMemoryMB = map[bool]int{true: 512, false: 0}[on]
	}
	if app := optimize.CronOf(it.ID); app != "" && on {
		tune.Cron = app
	}
	inApp := func() error {
		_, err := s.call(ctx, j, "optimize.apply", map[string]any{"site": toOLS(site), "item": it.ID, "on": on})
		return err
	}
	// Turning background jobs off: the app takes its jobs back first, then
	// the timer goes. Turning them on: the timer first, then the app stops
	// running them itself, so no job is ever missed.
	if app := optimize.CronOf(it.ID); app != "" && !on {
		if err := inApp(); err != nil {
			return err
		}
		tune.Cron = ""
	}
	if tune != site.Tune {
		if err := s.applyTune(ctx, j, siteID, tune); err != nil {
			return err
		}
	}
	if it.ID == "wp-cleanup" {
		j.logf("Backing the site up first")
		if _, err := s.backupNow(ctx, j, site, "safety"); err != nil {
			return fmt.Errorf("the backup before the clean-up failed, so nothing was deleted: %w", err)
		}
	}
	if !it.Web && !(optimize.CronOf(it.ID) != "" && !on) {
		return inApp()
	}
	return nil
}

// applyTune saves a site's tuning and applies the web config with it (which
// also starts or stops its background-jobs timer). If that fails, the old
// tuning comes back.
func (s *Server) applyTune(ctx context.Context, j *Job, siteID string, tune ols.Tune) error {
	var old ols.Tune
	set := func(t ols.Tune) {
		s.store.Update(func(st *store.State) error {
			if x := st.SiteByID(siteID); x != nil {
				x.Tune = t
			}
			return nil
		})
	}
	s.store.View(func(st *store.State) {
		if x := st.SiteByID(siteID); x != nil {
			old = x.Tune
		}
	})
	set(tune)
	if _, err := s.call(ctx, j, "ols.apply", s.olsConfig(s.liveSites())); err != nil {
		set(old)
		return err
	}
	return nil
}

// liveSite is a copy of a site that isn't in the bin.
func (s *Server) liveSite(id string) *store.Site {
	var out *store.Site
	s.store.View(func(st *store.State) {
		if x := st.SiteByID(id); x != nil && x.DeletedAt == nil {
			c := *x
			out = &c
		}
	})
	return out
}
