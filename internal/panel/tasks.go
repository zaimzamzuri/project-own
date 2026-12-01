package panel

// A site's scheduled tasks (cron jobs): kept with the site (so they follow
// it into the bin and back), run by the helper's timers (helper/tasks.go).
// Managing them needs the site's manage level: a task runs as the site's
// user, as its deploy builds do. Only a task's schedule goes in the
// activity log: commands can hold secrets.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/store"
)

const maxTasks = 20

func taskSiteOK(site *store.Site) error {
	if site.Kind == "balancer" || site.Kind == "proxy" {
		return errf(http.StatusBadRequest, "this kind of site has no folder to run tasks in")
	}
	return nil
}

func (s *Server) listTasks(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelView)
	if err != nil {
		return nil, err
	}
	return s.tasksView(r.Context(), site), nil
}

// tasksView is a site's tasks, each with how its last run went.
func (s *Server) tasksView(ctx context.Context, site *store.Site) map[string]any {
	tasks := append([]ols.Task{}, site.Tasks...)
	status := map[string]helper.TaskStatus{}
	if len(tasks) > 0 {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if resp, err := s.call(cctx, nil, "tasks.status", map[string]any{"site": toOLS(site)}); err == nil {
			var list []helper.TaskStatus
			json.Unmarshal(resp.Result, &list)
			for _, x := range list {
				status[x.ID] = x
			}
		}
	}
	out := []map[string]any{}
	for _, t := range tasks {
		m := map[string]any{"id": t.ID, "command": t.Command, "every": t.Every, "at": t.At, "off": t.Off}
		if st, ok := status[t.ID]; ok {
			m["status"] = st
		}
		out = append(out, m)
	}
	return map[string]any{"tasks": out}
}

// saveTasks stores a site's new task list and has the helper apply it.
func (s *Server) saveTasks(ctx context.Context, site *store.Site, change func([]ols.Task) ([]ols.Task, error)) (*store.Site, error) {
	var updated *store.Site
	err := s.store.Update(func(st *store.State) error {
		x := st.SiteByID(site.ID)
		if x == nil {
			return errNotFound
		}
		tasks, err := change(append([]ols.Task{}, x.Tasks...))
		if err != nil {
			return err
		}
		for _, t := range tasks {
			if err := t.Validate(); err != nil {
				return errf(http.StatusBadRequest, err.Error())
			}
		}
		x.Tasks = tasks
		c := *x
		updated = &c
		return nil
	})
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err = s.call(cctx, nil, "tasks.apply", map[string]any{"site": toOLS(updated)})
	return updated, err
}

type taskArgs struct {
	Command *string `json:"command"`
	Every   *string `json:"every"`
	At      *string `json:"at"`
	Off     *bool   `json:"off"`
}

func (a taskArgs) apply(t *ols.Task) {
	if a.Command != nil {
		t.Command = strings.TrimSpace(*a.Command)
	}
	if a.Every != nil {
		t.Every = *a.Every
	}
	if a.At != nil {
		t.At = strings.TrimSpace(*a.At)
	}
	if t.Every != "daily" && t.Every != "weekly" {
		t.At = ""
	}
	if a.Off != nil {
		t.Off = *a.Off
	}
}

func (s *Server) addTask(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	if err := taskSiteOK(site); err != nil {
		return nil, err
	}
	var a taskArgs
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	t := ols.Task{ID: strings.ToLower(auth.RandomID()[:12])}
	a.apply(&t)
	updated, err := s.saveTasks(r.Context(), site, func(ts []ols.Task) ([]ols.Task, error) {
		if len(ts) >= maxTasks {
			return nil, errf(http.StatusBadRequest, "a site can have up to 20 tasks")
		}
		return append(ts, t), nil
	})
	s.audited(r, p, "task.add", site.Domain+": "+taskWhen(t), err)
	if err != nil {
		return nil, err
	}
	return s.tasksView(r.Context(), updated), nil
}

func (s *Server) updateTask(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a taskArgs
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	id := r.PathValue("task")
	var t ols.Task
	updated, err := s.saveTasks(r.Context(), site, func(ts []ols.Task) ([]ols.Task, error) {
		for i := range ts {
			if ts[i].ID == id {
				a.apply(&ts[i])
				t = ts[i]
				return ts, nil
			}
		}
		return nil, errNotFound
	})
	s.audited(r, p, "task.update", site.Domain+": "+taskWhen(t), err)
	if err != nil {
		return nil, err
	}
	return s.tasksView(r.Context(), updated), nil
}

func (s *Server) deleteTask(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	id := r.PathValue("task")
	var t ols.Task
	updated, err := s.saveTasks(r.Context(), site, func(ts []ols.Task) ([]ols.Task, error) {
		for i := range ts {
			if ts[i].ID == id {
				t = ts[i]
				return append(ts[:i], ts[i+1:]...), nil
			}
		}
		return nil, errNotFound
	})
	s.audited(r, p, "task.delete", site.Domain+": "+taskWhen(t), err)
	if err != nil {
		return nil, err
	}
	return s.tasksView(r.Context(), updated), nil
}

func (s *Server) runTask(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	id := r.PathValue("task")
	found := false
	for _, t := range site.Tasks {
		found = found || t.ID == id
	}
	if !found {
		return nil, errNotFound
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	_, err = s.call(ctx, nil, "tasks.run", map[string]any{"site": toOLS(site), "task": id})
	s.audited(r, p, "task.run", site.Domain, err)
	if err != nil {
		return nil, err
	}
	return map[string]bool{"started": true}, nil
}

// taskWhen is a task's schedule in plain words, for the activity log.
func taskWhen(t ols.Task) string {
	switch t.Every {
	case "minute":
		return "every minute"
	case "5m", "15m", "30m":
		return "every " + strings.TrimSuffix(t.Every, "m") + " minutes"
	case "hourly":
		return "every hour"
	case "daily":
		return "daily at " + t.At
	case "weekly":
		return "Mondays at " + t.At
	}
	return "a task"
}
