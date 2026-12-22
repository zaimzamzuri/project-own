package panel

// Updating Project OWN from the panel, and the list of versions of the apps
// and languages it installs. GitHub is only contacted when someone clicks
// "Check for updates", or daily if they turned that on, and, for the list,
// when someone installs or updates an app or a language.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/applist"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

type updateCache struct {
	mu      sync.Mutex
	latest  *helper.Release
	checked time.Time // last successful check
	lastTry time.Time // last daily attempt, so a failing check isn't retried every minute
	listTry time.Time // last time the app list was asked for
	listErr string    // why that didn't work, if it didn't
}

// appListEvery is how often, at most, the newest app list is asked for
// before an install or an update.
const appListEvery = 10 * time.Minute

// fetchAppList has the helper get the newest signed app list.
func (s *Server) fetchAppList(ctx context.Context) error {
	_, err := s.call(ctx, nil, "applist.refresh", nil)
	s.updates.mu.Lock()
	defer s.updates.mu.Unlock()
	s.updates.listTry, s.updates.listErr = time.Now(), ""
	if err != nil {
		s.updates.listErr = err.Error()
	}
	return err
}

// freshAppList gets the newest app list before something is installed or
// updated, so people get today's versions without waiting for a new Project
// OWN. A server that can't reach GitHub goes on with the versions it knows.
func (s *Server) freshAppList(ctx context.Context, j *Job) {
	s.updates.mu.Lock()
	recent := time.Since(s.updates.listTry) < appListEvery
	s.updates.mu.Unlock()
	if recent {
		return
	}
	if err := s.fetchAppList(ctx); err != nil && j != nil {
		j.logf("Going on with the versions this server knows: %v", err)
	}
}

// appListView says which versions this server goes by, for the panel.
func (s *Server) appListView() map[string]any {
	l, from := applist.InUse()
	out := map[string]any{"made": l.Made, "from": from}
	var problems []string
	for _, err := range applist.OwnProblems() {
		problems = append(problems, err.Error())
	}
	if problems != nil {
		out["problems"] = problems
	}
	s.updates.mu.Lock()
	defer s.updates.mu.Unlock()
	if s.updates.listErr != "" {
		out["error"] = s.updates.listErr
	}
	return out
}

// newerVersion reports whether release tag b is newer than version a
// ("0.1.2", "v0.2.0"; anything after a dash is a pre-release, older than
// the same version without one).
func newerVersion(a, b string) bool {
	pa, preA := splitVersion(a)
	pb, preB := splitVersion(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pb[i] > pa[i]
		}
	}
	return preA != "" && preB == "" // 0.2.0-test < 0.2.0
}

func splitVersion(v string) ([3]int, string) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	v, pre, _ := strings.Cut(v, "-")
	for i, part := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(part)
	}
	return out, pre
}

func (s *Server) updateView() map[string]any {
	list := s.appListView()
	s.updates.mu.Lock()
	defer s.updates.mu.Unlock()
	var auto bool
	s.store.View(func(st *store.State) { auto = st.Settings.AutoUpdateCheck })
	out := map[string]any{"current": s.cfg.Version, "autoCheck": auto, "appList": list}
	if rb := s.undoneUpdate(); rb != nil {
		out["undone"] = rb
	}
	if s.updates.latest != nil {
		out["latest"] = s.updates.latest
		out["checkedAt"] = s.updates.checked
		out["newer"] = newerVersion(s.cfg.Version, s.updates.latest.Tag)
	}
	return out
}

func (s *Server) getUpdate(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	return s.updateView(), nil
}

func (s *Server) checkUpdate(ctx context.Context) error {
	s.fetchAppList(ctx) // the view says if it didn't work; the check goes on
	resp, err := s.call(ctx, nil, "self.check", nil)
	if err != nil {
		return err
	}
	var rel helper.Release
	if err := json.Unmarshal(resp.Result, &rel); err != nil {
		return err
	}
	s.updates.mu.Lock()
	s.updates.latest, s.updates.checked = &rel, time.Now()
	s.updates.mu.Unlock()
	return nil
}

func (s *Server) postUpdateCheck(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	if err := s.checkUpdate(ctx); err != nil {
		return nil, err
	}
	return s.updateView(), nil
}

func (s *Server) setUpdateSettings(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	var a struct {
		AutoCheck bool `json:"autoCheck"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	err := s.store.Update(func(st *store.State) error { st.Settings.AutoUpdateCheck = a.AutoCheck; return nil })
	s.audited(r, p, "update.settings", map[bool]string{true: "check daily", false: "check by hand"}[a.AutoCheck], err)
	return s.updateView(), err
}

func (s *Server) postUpdate(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	var a struct {
		Tag string `json:"tag"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	j := s.startJob("Update to "+a.Tag, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		_, err := s.call(ctx, j, "self.update", map[string]string{"tag": a.Tag})
		s.audited(r, p, "update.install", a.Tag, err)
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}

// rollbackFile is where the watcher writes down an update it undid.
var rollbackFile = helper.RollbackFile

// undoneUpdate is the update the watcher last undid, if this server still
// runs the release it went back to.
func (s *Server) undoneUpdate() *helper.Rollback {
	b, err := os.ReadFile(rollbackFile)
	if err != nil {
		return nil
	}
	var rb helper.Rollback
	if json.Unmarshal(b, &rb) != nil || strings.TrimPrefix(rb.To, "v") == strings.TrimPrefix(s.cfg.Version, "v") {
		return nil
	}
	return &rb
}

// noteUndoneUpdate puts an undone update in the activity log, once.
func (s *Server) noteUndoneUpdate() {
	rb := s.undoneUpdate()
	if rb == nil || rb.Seen {
		return
	}
	s.audit.Add(store.Entry{Actor: "system", Via: "update", Action: "update.undone", Target: rb.To, OK: false, Detail: rb.Reason})
	rb.Seen = true
	if b, err := json.MarshalIndent(rb, "", "  "); err == nil {
		tmp := rollbackFile + ".tmp"
		if os.WriteFile(tmp, append(b, '\n'), 0o640) == nil {
			os.Rename(tmp, rollbackFile)
		}
	}
}

// undoneCheck is Doctor's finding about an undone update.
func (s *Server) undoneCheck() *Check {
	rb := s.undoneUpdate()
	if rb == nil {
		return nil
	}
	if !rb.Back {
		return &Check{ID: "update-undone", Level: "bad", Title: "The update to " + rb.To + " didn't work, and going back didn't either",
			Detail: rb.Reason, Fix: "On the server, run `sudo journalctl -t own-update-watch` to see what happened, then `sudo own update` to try again."}
	}
	return &Check{ID: "update-undone", Level: "warn", Title: "The update to " + rb.To + " was undone",
		Detail: "It didn't work: " + rb.Reason + ". Project OWN went back to " + rb.From + " by itself on " + rb.At.Local().Format("2 Jan 2006 15:04") + ".",
		Fix:    "Nothing else needs doing. Try again when a newer release is out; the Dashboard has what the panel and helper last wrote."}
}

func (s *Server) dismissUndone(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	err := os.Remove(rollbackFile)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	s.audited(r, p, "update.undone.dismiss", "", err)
	return s.updateView(), err
}

// dailyUpdateCheck runs from the scheduler when the owner turned it on.
func (s *Server) dailyUpdateCheck(ctx context.Context) {
	var auto bool
	s.store.View(func(st *store.State) { auto = st.Settings.AutoUpdateCheck })
	s.updates.mu.Lock()
	due := auto && time.Since(s.updates.lastTry) > 24*time.Hour
	if due {
		s.updates.lastTry = time.Now()
	}
	s.updates.mu.Unlock()
	if due {
		c, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		s.checkUpdate(c)
	}
}
