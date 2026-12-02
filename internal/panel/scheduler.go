package panel

import (
	"context"
	"log"
	"time"

	"github.com/projectownhq/own/internal/store"
)

// scheduler runs timed backups and empties the bin after 7 days.
func (s *Server) scheduler(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	var lastRenew, lastSecurity time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.runDueBackups(ctx)
			s.runDueAppBackups(ctx)
			s.watchBalancers(ctx)
			s.sampleUsage(ctx)
			s.watchAlerts(ctx)
			s.emptyBin(ctx)
			s.dailyUpdateCheck(ctx)
			s.noteUndoneUpdate()
			s.weeklySecurity(ctx, time.Now())
			if time.Since(lastSecurity) > time.Hour {
				lastSecurity = time.Now()
				s.refreshSecurity(ctx, nil) // picks up new sites' logs
			}
			if time.Since(lastRenew) > 12*time.Hour {
				lastRenew = time.Now()
				s.renewCerts(ctx)
			}
		}
	}
}

func interval(schedule string) time.Duration {
	switch schedule {
	case "hourly":
		return time.Hour
	case "daily":
		return 24 * time.Hour
	case "weekly":
		return 7 * 24 * time.Hour
	}
	return 0
}

// due reports whether a plan should run now.
func due(pl *store.BackupPlan, now time.Time) bool {
	iv := interval(pl.Schedule)
	if iv == 0 {
		return false
	}
	return pl.LastRun == nil || now.Sub(*pl.LastRun) >= iv
}

func (s *Server) runDueBackups(ctx context.Context) {
	now := time.Now()
	var todo []*store.Site
	s.store.View(func(st *store.State) {
		for _, x := range st.LiveSites() {
			if pl := st.PlanFor(x.ID); pl != nil && due(pl, now) {
				c := *x
				todo = append(todo, &c)
			}
		}
	})
	for _, site := range todo {
		s.jobs.busy.Lock()
		// Check again: a backup someone started by hand may have just run
		// while this one waited its turn, and the site may have been deleted.
		still := false
		s.store.View(func(st *store.State) {
			x, pl := st.SiteByID(site.ID), st.PlanFor(site.ID)
			still = x != nil && x.DeletedAt == nil && pl != nil && due(pl, time.Now())
		})
		if !still {
			s.jobs.busy.Unlock()
			continue
		}
		_, err := s.backupNow(ctx, nil, site, "scheduled")
		s.jobs.busy.Unlock()
		s.audit.Add(store.Entry{Actor: "system", Via: "schedule", Action: "backup.run", Target: site.Domain, OK: err == nil, Detail: errText(err)})
		if err != nil {
			log.Printf("scheduled backup of %s failed: %v", site.Domain, err)
		}
	}
}

func (s *Server) emptyBin(ctx context.Context) {
	var old []*store.Site
	s.store.View(func(st *store.State) {
		for _, x := range st.Sites {
			if x.DeletedAt != nil && time.Since(*x.DeletedAt) > 7*24*time.Hour {
				c := *x
				old = append(old, &c)
			}
		}
	})
	for _, site := range old {
		err := s.purge(ctx, site)
		s.audit.Add(store.Entry{Actor: "system", Via: "schedule", Action: "site.purge", Target: site.Domain, OK: err == nil, Detail: errText(err)})
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
