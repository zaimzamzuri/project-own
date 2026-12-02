package helper

// Undoing an update that didn't work. After installing a release, the helper
// starts a watcher in a unit of its own: the program the update replaced,
// which is known to work. If the panel and the helper aren't both running
// the new program, answering, and staying up within a few minutes, it puts
// the previous program back, starts them again and writes down why, for the
// panel to show (and alert about).

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/sysx"
)

// RollbackFile is where the watcher writes down an update it undid.
const RollbackFile = "/var/lib/own/update-rollback.json"

// Rollback is an update that was undone.
type Rollback struct {
	From   string    `json:"from"` // the release running again
	To     string    `json:"to"`   // the release that didn't work
	Reason string    `json:"reason"`
	Log    string    `json:"log,omitempty"` // what the panel and helper last wrote
	At     time.Time `json:"at"`
	Back   bool      `json:"back"`           // the previous release started again
	Seen   bool      `json:"seen,omitempty"` // the panel put it in the activity log
}

// Where and how long the watcher looks; tests change them.
var (
	rollbackPath = RollbackFile
	panelSocket  = "/run/own/panel.sock"
	watchFor     = 3 * time.Minute
	settleFor    = 20 * time.Second
	watchEvery   = 3 * time.Second
)

const watchUnits = "own-update-watch-*"

// unitState is a service's state, its main process, and how many times
// systemd restarted it after it stopped.
type unitState struct {
	Active   string
	PID      int
	Restarts int
}

// crashLoop is how many restarts by systemd, after the update's own, show
// a program that stops as soon as it starts (2 seconds apart, so about 6).
const crashLoop = 3

// watchEnv is what the watcher looks at and does; tests fake it.
type watchEnv struct {
	unit      func(ctx context.Context, name string) unitState
	exe       func(pid int) (os.FileInfo, error) // the program a process runs
	panel     func(ctx context.Context) error    // the panel answers
	helper    func(ctx context.Context) error    // the helper answers
	systemctl func(ctx context.Context, args ...string) error
	journal   func(ctx context.Context) string
	save      func(Rollback) error
	sleep     func(time.Duration)
	now       func() time.Time
}

func systemWatch() watchEnv {
	return watchEnv{
		unit: func(ctx context.Context, name string) unitState {
			r, _ := sysx.Run(ctx, 15*time.Second, nil, "systemctl", "show", "-p", "ActiveState", "-p", "MainPID", "-p", "NRestarts", name)
			var st unitState
			for _, line := range strings.Split(r.Output, "\n") {
				k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
				switch k {
				case "ActiveState":
					st.Active = v
				case "MainPID":
					st.PID, _ = strconv.Atoi(v)
				case "NRestarts":
					st.Restarts, _ = strconv.Atoi(v)
				}
			}
			return st
		},
		exe: func(pid int) (os.FileInfo, error) { return os.Stat(fmt.Sprintf("/proc/%d/exe", pid)) },
		panel: func(ctx context.Context) error {
			c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(ctx, "unix", panelSocket)
				},
			}}
			resp, err := c.Get("http://own/api/health")
			if err != nil {
				return err
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("it answered %s", resp.Status)
			}
			return nil
		},
		helper: func(ctx context.Context) error {
			c, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			// any answer will do: an older release says it doesn't know the action
			if resp, err := Call(c, "self.version", nil); err != nil && resp.Error == "" {
				return err
			}
			return nil
		},
		systemctl: func(ctx context.Context, args ...string) error {
			r, err := sysx.Run(ctx, 2*time.Minute, nil, "systemctl", args...)
			if err != nil {
				return fmt.Errorf("%s", sysx.Tail(r.Output, 2))
			}
			return nil
		},
		journal: func(ctx context.Context) string {
			// what the programs themselves wrote last (not systemd's lines
			// about them, which fill the tail when they restart over and over);
			// no --since: older journalctl then gives the first lines, not the last
			r, _ := sysx.Run(ctx, 15*time.Second, nil, "journalctl", "_SYSTEMD_UNIT=own-panel.service", "+", "_SYSTEMD_UNIT=own-helper.service",
				"-n", "12", "--no-pager", "-o", "short-iso", "-q")
			if out := strings.TrimSpace(r.Output); out != "" && !strings.HasPrefix(out, "-- No entries") {
				return out
			}
			r, _ = sysx.Run(ctx, 15*time.Second, nil, "journalctl", "-u", "own-panel", "-u", "own-helper",
				"-n", "15", "--no-pager", "-o", "short-iso", "-q")
			return strings.TrimSpace(r.Output)
		},
		save:  saveRollback,
		sleep: time.Sleep,
		now:   time.Now,
	}
}

// healthy says what's wrong now ("" when nothing), and which processes run
// the panel and the helper. final means it won't come right by itself: a
// service systemd gave up on, or one that stops as soon as it starts.
// restarts holds each service's restart count when first seen.
func (e watchEnv) healthy(ctx context.Context, restarts map[string]int) (why, pids string, final bool) {
	bin, err := os.Stat(ownBinary)
	if err != nil {
		return "the new program is missing", "", true
	}
	var ids []string
	for _, u := range []struct{ unit, name string }{{"own-helper.service", "helper"}, {"own-panel.service", "panel"}} {
		st := e.unit(ctx, u.unit)
		first, seen := restarts[u.unit]
		if !seen {
			restarts[u.unit], first = st.Restarts, st.Restarts
		}
		if n := st.Restarts - first; n >= crashLoop {
			return fmt.Sprintf("the %s stops as soon as it starts (systemd restarted it %d times)", u.name, n), "", true
		}
		switch {
		case st.Active == "failed":
			return fmt.Sprintf("the %s stopped, and systemd gave up restarting it", u.name), "", true
		case st.Active == "activating" || st.Active == "reloading":
			return fmt.Sprintf("the %s didn't finish starting", u.name), "", false
		case st.Active != "active" || st.PID == 0:
			return fmt.Sprintf("the %s isn't running", u.name), "", false
		}
		if fi, err := e.exe(st.PID); err != nil || !os.SameFile(fi, bin) {
			return fmt.Sprintf("the %s didn't restart on the new program", u.name), "", false
		}
		ids = append(ids, strconv.Itoa(st.PID))
	}
	if err := e.helper(ctx); err != nil {
		return "the helper doesn't answer: " + err.Error(), "", false
	}
	if err := e.panel(ctx); err != nil {
		return "the panel doesn't answer: " + err.Error(), "", false
	}
	return "", strings.Join(ids, "/"), false
}

// watch waits for the update to settle: both running the new program,
// answering, and still the same processes settleFor later (not restarting
// over and over). It returns "" once it has, or what was wrong when the
// time ran out (or at once, when systemd gave up on one).
func (e watchEnv) watch(ctx context.Context) string {
	end := e.now().Add(watchFor)
	var since time.Time
	last, problem := "", "the panel and the helper didn't come back on the new program"
	restarts := map[string]int{}
	for {
		why, pids, final := e.healthy(ctx, restarts)
		switch {
		case final:
			return why
		case why != "":
			problem, last = why, ""
		case pids != last:
			if last != "" {
				problem = "the panel or the helper keeps restarting"
			}
			last, since = pids, e.now()
		case e.now().Sub(since) >= settleFor:
			return ""
		}
		if ctx.Err() != nil || e.now().After(end) {
			return problem
		}
		e.sleep(watchEvery)
	}
}

// rollBack puts the previous program back and starts the panel and the
// helper on it again; the program that didn't work is kept as own.failed.
// The note is written before they start, for the panel to find.
func (e watchEnv) rollBack(ctx context.Context, from, to, problem string) Rollback {
	rb := Rollback{From: from, To: to, Reason: problem, At: e.now().UTC(), Log: e.journal(ctx)}
	note := func() {
		if err := e.save(rb); err != nil {
			fmt.Println("Couldn't write down why:", err)
		}
	}
	prev, failed := ownBinary+".previous", ownBinary+".failed"
	if _, err := os.Stat(prev); err != nil {
		rb.Reason += "; the previous program is gone, so it couldn't be put back"
		note()
		return rb
	}
	e.systemctl(ctx, "stop", "own-panel.service", "own-helper.service")
	os.Remove(failed)
	os.Rename(ownBinary, failed)
	restored := true
	if err := os.Rename(prev, ownBinary); err != nil {
		os.Rename(failed, ownBinary)
		rb.Reason += "; couldn't put the previous program back: " + err.Error()
		restored = false
	}
	e.systemctl(ctx, "reset-failed", "own-panel.service", "own-helper.service")
	rb.Back = restored
	note() // once only when it works: the panel marks it seen
	if err := e.systemctl(ctx, "start", "own-helper.service", "own-panel.service"); err != nil {
		rb.Back = false
		rb.Reason += "; and they didn't start again: " + err.Error()
		note()
	}
	return rb
}

// saveRollback writes rb down where the panel (its group) can read it.
func saveRollback(rb Rollback) error {
	b, _ := json.MarshalIndent(rb, "", "  ")
	if err := os.MkdirAll(filepath.Dir(rollbackPath), 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(rollbackPath, append(b, '\n'), 0o640); err != nil {
		return err
	}
	if g, err := user.LookupGroup(panelGroup()); err == nil {
		gid, _ := strconv.Atoi(g.Gid)
		os.Chown(rollbackPath, 0, gid)
	}
	return nil
}

// ReadRollback is the update the watcher last undid, if any.
func ReadRollback() (*Rollback, error) {
	b, err := os.ReadFile(rollbackPath)
	if err != nil {
		return nil, err
	}
	var rb Rollback
	if err := json.Unmarshal(b, &rb); err != nil {
		return nil, err
	}
	return &rb, nil
}

// WatchUpdate is the watcher (own update-watch FROM TO), run by the program
// an update replaced: it returns once the update to TO works, or after
// putting FROM back.
func WatchUpdate(ctx context.Context, args []string) error {
	if len(args) != 2 || !tagRe.MatchString(args[0]) || !tagRe.MatchString(args[1]) {
		return fmt.Errorf("usage: own update-watch FROM TO (run by Project OWN after an update)")
	}
	from, to := args[0], args[1]
	e := systemWatch()
	// the restart comes a few seconds after the update
	e.sleep(5 * time.Second)
	problem := e.watch(ctx)
	if problem == "" {
		os.Remove(rollbackPath) // an update undone before is history now
		fmt.Printf("Project OWN %s is working: the panel and the helper run it, answer and stay up\n", to)
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("stopped before the update to %s was checked", to)
	}
	fmt.Printf("The update to %s didn't work (%s), so %s goes back\n", to, problem, from)
	rb := e.rollBack(ctx, from, to, problem)
	if !rb.Back {
		return fmt.Errorf("couldn't go back to %s: %s", from, rb.Reason)
	}
	fmt.Printf("Project OWN %s is running again; the program that didn't work is kept as %s.failed\n", from, ownBinary)
	return nil
}

// startWatch starts the watcher for an update from the running release to
// tag, from the program it replaced.
func startWatch(ctx context.Context, tag string, log *logBuf) {
	from := "v" + strings.TrimPrefix(RunningVersion, "v")
	if !tagRe.MatchString(from) {
		log.Printf("This build (%s) isn't a release, so the update isn't checked afterwards", RunningVersion)
		return
	}
	r, err := sysx.Run(ctx, 30*time.Second, nil, "systemd-run",
		"--unit=own-update-watch-"+strconv.FormatInt(time.Now().Unix(), 10), "--collect",
		"--description=Project OWN: check the update to "+tag, "--property=SyslogIdentifier=own-update-watch",
		ownBinary+".previous", "update-watch", from, tag)
	if err != nil {
		log.Printf("Couldn't start the check after the update, so it won't go back by itself if it doesn't work: %s", sysx.Tail(r.Output, 2))
		return
	}
	log.Printf("After the restart, %s checks that the panel and the helper work on %s, and goes back by itself if they don't", from, tag)
}

// watching says whether the last update is still being checked.
func watching(ctx context.Context) bool {
	r, _ := sysx.Run(ctx, 15*time.Second, nil, "systemctl", "list-units", "--no-legend", "--plain", "--state=active,activating", watchUnits)
	return strings.TrimSpace(r.Output) != ""
}

func init() {
	register("self.version", func(context.Context, json.RawMessage, *logBuf) (any, error) {
		return map[string]string{"version": RunningVersion}, nil
	})
}
