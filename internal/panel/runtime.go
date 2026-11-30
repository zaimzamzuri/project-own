package panel

// The app of a Node.js or Python site: its status, start command, settings
// (environment variables) and log.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/runtimes"
	"github.com/projectownhq/own/internal/store"
)

// appSiteFor is siteFor for sites whose app Project OWN runs.
func (s *Server) appSiteFor(r *http.Request, p *principal, level store.Level) (*store.Site, error) {
	site, err := s.siteFor(r, p, level)
	if err != nil {
		return nil, err
	}
	if !toOLS(site).RunsApp() {
		return nil, errf(http.StatusBadRequest, "this site doesn't run an app")
	}
	return site, nil
}

func (s *Server) getSiteApp(r *http.Request, p *principal) (any, error) {
	site, err := s.appSiteFor(r, p, store.LevelView)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var st helper.AppState
	if resp, err := s.call(ctx, nil, "runtime.status", map[string]any{"site": toOLS(site)}); err == nil {
		json.Unmarshal(resp.Result, &st)
	}
	return map[string]any{"state": st, "start": site.Start, "port": site.ProxyPort, "kind": site.Kind, "runtime": site.Runtime,
		"worker": site.Worker, "lines": runtimes.Lines(site.Kind)}, nil
}

// setSiteApp changes the start command and starts the app with it.
func (s *Server) setSiteApp(r *http.Request, p *principal) (any, error) {
	site, err := s.appSiteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		Start   string  `json:"start"`
		Runtime *string `json:"runtime"` // a new runtime version, such as node@24
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if err := helper.CheckStart(a.Start); err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	site.Start = a.Start
	if a.Runtime != nil {
		if _, _, err := runtimes.Parse(site.Kind, *a.Runtime); err != nil {
			return nil, errf(http.StatusBadRequest, err.Error())
		}
		k, _ := runtimes.KindOf(site.Kind)
		if *a.Runtime == "" && !k.System && site.Kind != "command" {
			return nil, errf(http.StatusBadRequest, "choose a version")
		}
		site.Runtime = *a.Runtime
	}
	j := s.startJob("Start "+site.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		_, err := s.call(ctx, j, "runtime.apply", map[string]any{"site": toOLS(site), "start": a.Start})
		if err == nil {
			s.store.Update(func(st *store.State) error {
				if x := st.SiteByID(site.ID); x != nil {
					x.Start, x.Runtime = a.Start, site.Runtime
				}
				return nil
			})
		}
		s.audited(r, p, "app.start", site.Domain+": "+a.Start, err)
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}

// controlSiteApp restarts (deploy level) or stops (manage level) the app.
func (s *Server) controlSiteApp(r *http.Request, p *principal) (any, error) {
	do := r.PathValue("do")
	level := store.LevelDeploy
	switch do {
	case "restart":
	case "stop":
		level = store.LevelManage
	default:
		return nil, errNotFound
	}
	site, err := s.appSiteFor(r, p, level)
	if err != nil {
		return nil, err
	}
	j := s.startJob(map[string]string{"restart": "Restart ", "stop": "Stop "}[do]+site.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		_, err := s.call(ctx, j, "runtime.control", map[string]any{"site": toOLS(site), "do": do})
		s.audited(r, p, "app."+do, site.Domain, err)
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) siteAppLogs(r *http.Request, p *principal) (any, error) {
	site, err := s.appSiteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "runtime.logs", map[string]any{"site": toOLS(site)})
	if err != nil {
		return nil, err
	}
	var out map[string]string
	json.Unmarshal(resp.Result, &out)
	return out, nil
}

func (s *Server) getSiteAppEnv(r *http.Request, p *principal) (any, error) {
	site, err := s.appSiteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	resp, err := s.call(ctx, nil, "runtime.env.get", map[string]any{"site": toOLS(site)})
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	json.Unmarshal(resp.Result, &env)
	return map[string]any{"env": env}, nil
}

// setSiteAppEnv saves the app's settings and restarts it. The values are
// often secrets, so only the names go in the activity log.
func (s *Server) setSiteAppEnv(r *http.Request, p *principal) (any, error) {
	site, err := s.appSiteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		Env map[string]string `json:"env"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if a.Env == nil {
		a.Env = map[string]string{}
	}
	j := s.startJob("Save "+site.Domain+"'s settings", p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		_, err := s.call(ctx, j, "runtime.env.set", map[string]any{"site": toOLS(site), "env": a.Env})
		s.audited(r, p, "app.env", site.Domain+": "+plural(len(a.Env), "setting", "settings"), err)
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}

// appSiteChecks are Doctor's checks for Node.js and Python sites whose app
// should be running but isn't.
func (s *Server) appSiteChecks(ctx context.Context) []Check {
	var down []string
	for _, site := range s.liveSites() {
		if !toOLS(site).RunsApp() {
			continue
		}
		var st helper.AppState
		if resp, err := s.call(ctx, nil, "runtime.status", map[string]any{"site": toOLS(site)}); err == nil {
			json.Unmarshal(resp.Result, &st)
		}
		if st.State == "failed" || st.State == "activating" && st.Restarts > 2 {
			down = append(down, site.Domain)
		}
	}
	if len(down) == 0 {
		return nil
	}
	return []Check{{ID: "site-apps-down", Level: "bad", Title: "App not running: " + strings.Join(down, ", "),
		Fix: "Open the site and look at its app's log. A missing package or a wrong start command are the usual causes; fix it, then click Restart."}}
}

// listRuntimes is the kinds of app a site can run, and their versions.
func (s *Server) listRuntimes(r *http.Request, p *principal) (any, error) {
	return map[string]any{"kinds": runtimes.Choices()}, nil
}
