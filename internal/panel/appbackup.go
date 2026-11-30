package panel

// Backups of apps and game servers, on the same footing as a site's: a
// plan, a keep rule, offsite copies and the recovery kit.

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/projectownhq/own/internal/apps"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

// defaultAppPlan is how a newly installed app is backed up. Backups are kept
// on the same disk first, so for apps that can hold a lot (a photo library)
// the owner turns them on; a game's world is small and worth keeping.
//
// The first scheduled backup comes a day after the install: a new world has
// nothing to keep yet, and a backup stops a game for a moment, which would
// cut into its first start (LinuxGSM's games are still settling then).
func defaultAppPlan(app *apps.App, id string) *store.BackupPlan {
	if app.Game != nil {
		now := time.Now().UTC()
		return &store.BackupPlan{SiteID: id, Schedule: "daily", KeepLast: 7, LastRun: &now}
	}
	return &store.BackupPlan{SiteID: id, Schedule: "off", KeepLast: 7}
}

func appArgsOf(rec *store.App) map[string]any {
	return map[string]any{"id": rec.ID, "name": rec.Name, "port": rec.Port}
}

func (s *Server) listAppBackups(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	rec, err := s.appFor(r)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "appbackup.list", appArgsOf(rec))
	if err != nil {
		return nil, err
	}
	var snaps []helper.Snapshot
	json.Unmarshal(resp.Result, &snaps)
	var plan *store.BackupPlan
	s.store.View(func(st *store.State) {
		if pl := st.PlanFor(rec.ID); pl != nil {
			c := *pl
			plan = &c
		}
	})
	var note string
	if a, err := appOf(rec.Name, rec.Custom); err == nil {
		note = a.Backup.Note
	}
	return map[string]any{"backups": snaps, "plan": plan, "note": note}, nil
}

// backupAppNow backs an app up, applies its keep rule and copies it offsite.
func (s *Server) backupAppNow(ctx context.Context, j *Job, rec *store.App, kind string) (string, error) {
	args := appArgsOf(rec)
	args["kind"] = kind
	resp, err := s.call(ctx, j, "appbackup.run", args)
	now := time.Now().UTC()
	keep := 7
	s.store.Update(func(st *store.State) error {
		pl := st.PlanFor(rec.ID)
		if pl == nil {
			pl = &store.BackupPlan{SiteID: rec.ID, Schedule: "off", KeepLast: 7}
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
	fa := appArgsOf(rec)
	fa["keepLast"] = keep
	if _, err := s.call(ctx, j, "appbackup.forget", fa); err != nil && j != nil {
		j.logf("Old backups couldn't be cleaned up: %v", err)
	}
	if kind != "safety" && s.offsiteOn() {
		s.copyOffsiteID(ctx, j, rec.ID, rec.Name)
	}
	var res struct {
		Snapshot string `json:"snapshot"`
	}
	json.Unmarshal(resp.Result, &res)
	return res.Snapshot, nil
}

func (s *Server) runAppBackup(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	rec, err := s.appFor(r)
	if err != nil {
		return nil, err
	}
	j := s.startJob("Back up "+rec.Name, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		id, err := s.backupAppNow(ctx, j, rec, "manual")
		s.audited(r, p, "app.backup", rec.Name, err)
		return map[string]string{"snapshot": id}, err
	})
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) restoreAppBackup(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	rec, err := s.appFor(r)
	if err != nil {
		return nil, err
	}
	var a struct {
		Snapshot string `json:"snapshot"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	j := s.startJob("Restore "+rec.Name, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		args := appArgsOf(rec)
		args["snapshot"] = a.Snapshot
		resp, err := s.call(ctx, j, "appbackup.restore", args)
		s.audited(r, p, "app.restore", rec.Name, err)
		var res map[string]string
		json.Unmarshal(resp.Result, &res)
		return res, err
	})
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) setAppBackupPlan(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	rec, err := s.appFor(r)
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
		pl := st.PlanFor(rec.ID)
		if pl == nil {
			pl = &store.BackupPlan{SiteID: rec.ID}
			st.Plans = append(st.Plans, pl)
		}
		pl.Schedule, pl.KeepLast = a.Schedule, a.KeepLast
		return nil
	})
	s.audited(r, p, "app.backup-plan", rec.Name+": "+a.Schedule, err)
	return nil, err
}

// runDueAppBackups is the scheduler's turn for apps.
func (s *Server) runDueAppBackups(ctx context.Context) {
	now := time.Now()
	var todo []store.App
	s.store.View(func(st *store.State) {
		for _, a := range st.Apps {
			if pl := st.PlanFor(a.ID); pl != nil && due(pl, now) {
				todo = append(todo, *a)
			}
		}
	})
	for _, rec := range todo {
		s.jobs.busy.Lock()
		// Check again: it may have been backed up by hand, or removed, meanwhile.
		still := false
		s.store.View(func(st *store.State) {
			if pl := st.PlanFor(rec.ID); pl == nil || !due(pl, time.Now()) {
				return
			}
			for _, a := range st.Apps {
				if a.ID == rec.ID {
					still = true
				}
			}
		})
		if !still {
			s.jobs.busy.Unlock()
			continue
		}
		_, err := s.backupAppNow(ctx, nil, &rec, "scheduled")
		s.jobs.busy.Unlock()
		s.audit.Add(store.Entry{Actor: "system", Via: "schedule", Action: "app.backup", Target: rec.Name, OK: err == nil, Detail: errText(err)})
		if err != nil {
			log.Printf("scheduled backup of %s (%s) failed: %v", rec.Name, rec.ID, err)
		}
	}
}
