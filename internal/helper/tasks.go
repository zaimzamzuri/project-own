package helper

// A site's scheduled tasks (its cron jobs): each a systemd timer and a
// one-shot service that runs the task's command as the site's own user, in
// the same sandbox as its app and background jobs, in its public folder,
// with its PHP version or runtime on PATH (and an app's own settings). The
// command is in a script file, not the unit, so systemd's own $ and %
// expansions never touch it. Kept in step with the sites on every web
// server change, like the background jobs, so tasks follow a site into the
// bin and back. A run's output goes to the journal, under the task's unit.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
)

const taskScriptDir = "/etc/own/tasks"

func taskUnit(siteID, taskID string) string { return "own-task-" + siteID + "-" + taskID }

func taskScript(siteID, taskID string) string {
	return filepath.Join(taskScriptDir, siteID+"-"+taskID+".sh")
}

// taskFiles are a task's script, service and timer.
func taskFiles(s ols.Site, t ols.Task) (script, service, timer string) {
	script = fmt.Sprintf("#!/bin/sh\n# Written by Project OWN: a scheduled task of %s. Change it from the panel.\n%s\n", s.Domain, strings.TrimSpace(t.Command))
	path, env := sitePath(s), ""
	if s.RunsApp() {
		path = runtimePATH(s)
		env = unitEnv(s) + "EnvironmentFile=-" + envPath(s.ID) + "\n"
	}
	service = fmt.Sprintf(`# Written by Project OWN: a scheduled task of %[1]s. Change it from the panel.
[Unit]
Description=Project OWN: a scheduled task of %[1]s
After=network.target mariadb.service postgresql.service valkey-server.service redis-server.service

[Service]
Type=oneshot
User=%[2]s
Group=%[2]s
%[8]sUMask=0027
WorkingDirectory=%[3]s
Environment=HOME=%[4]s
Environment=LANG=C.UTF-8
Environment=PATH=%[5]s
%[6]sExecStart=/bin/sh %[7]s
Nice=5
TimeoutStartSec=55min
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=yes
ReadWritePaths=%[4]s
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictSUIDSGID=yes
RestrictNamespaces=yes
RestrictRealtime=yes
LockPersonality=yes
CapabilityBoundingSet=
`, s.Domain, s.SysUser, s.DocRoot(), s.Root(), path, env, taskScript(s.ID, t.ID), siteSlice(s))
	timer = fmt.Sprintf(`# Written by Project OWN: when this task of %[1]s runs.
[Unit]
Description=Project OWN: when a scheduled task of %[1]s runs

[Timer]
OnCalendar=%[2]s
AccuracySec=1s

[Install]
WantedBy=timers.target
`, s.Domain, t.Calendar())
	return script, service, timer
}

// wantsTasks says whether a site can have tasks: not a load balancer, nor
// an app from the catalogue (whose containers have their own).
func wantsTasks(s ols.Site) bool { return s.Kind != "balancer" && s.Kind != "proxy" }

// reconcileTasks makes the task timers match the sites given: when only is
// set, that site's alone (others are left as they are).
func reconcileTasks(ctx context.Context, sites []ols.Site, only string, log *logBuf) {
	type want struct {
		s ols.Site
		t ols.Task
	}
	wanted := map[string]want{}
	for _, s := range sites {
		if (only != "" && s.ID != only) || !wantsTasks(s) || s.Validate() != nil {
			continue
		}
		for _, t := range s.Tasks {
			if t.Off {
				continue
			}
			if err := t.Validate(); err != nil {
				log.Printf("A task of %s can't run: %v", s.Domain, err)
				continue
			}
			wanted[taskUnit(s.ID, t.ID)] = want{s, t}
		}
	}
	reload := false
	pattern := "own-task-*.timer"
	if only != "" {
		pattern = "own-task-" + only + "-*.timer"
	}
	have, _ := filepath.Glob(filepath.Join(unitDir, pattern))
	for _, tp := range have {
		unit := strings.TrimSuffix(filepath.Base(tp), ".timer")
		if _, ok := wanted[unit]; ok {
			continue
		}
		sysx.Run(ctx, time.Minute, nil, "systemctl", "disable", "--now", unit+".timer")
		sysx.Run(ctx, time.Minute, nil, "systemctl", "stop", unit+".service")
		os.Remove(tp)
		os.Remove(filepath.Join(unitDir, unit+".service"))
		id := strings.TrimPrefix(unit, "own-task-")
		os.Remove(filepath.Join(taskScriptDir, id+".sh"))
		reload = true
	}
	var start []string
	if len(wanted) > 0 {
		os.MkdirAll(taskScriptDir, 0o755)
	}
	for unit, w := range wanted {
		script, service, timer := taskFiles(w.s, w.t)
		scp, sp, tp := taskScript(w.s.ID, w.t.ID), filepath.Join(unitDir, unit+".service"), filepath.Join(unitDir, unit+".timer")
		curC, _ := os.ReadFile(scp)
		curS, _ := os.ReadFile(sp)
		curT, _ := os.ReadFile(tp)
		if string(curC) == script && string(curS) == service && string(curT) == timer {
			continue
		}
		if writeFileAtomic(scp, []byte(script), 0o644) != nil || writeFileAtomic(sp, []byte(service), 0o644) != nil ||
			writeFileAtomic(tp, []byte(timer), 0o644) != nil {
			log.Printf("Couldn't write a task of %s", w.s.Domain)
			continue
		}
		reload = true
		start = append(start, unit+".timer")
	}
	if !reload {
		return
	}
	sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload")
	for _, t := range start {
		// restart, so a changed schedule takes effect now
		if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", t); err != nil {
			log.Printf("Couldn't turn on %s: %s", t, sysx.Tail(r.Output, 2))
			continue
		}
		sysx.Run(ctx, time.Minute, nil, "systemctl", "restart", t)
	}
}

// TaskStatus is how a task's last run went, and when it runs next.
type TaskStatus struct {
	ID       string    `json:"id"`
	Running  bool      `json:"running"`
	LastRun  time.Time `json:"lastRun,omitempty"`
	LastExit *int      `json:"lastExit,omitempty"`
	Result   string    `json:"result,omitempty"` // systemd's: success, exit-code, timeout...
	Next     time.Time `json:"next,omitempty"`
	Output   string    `json:"output,omitempty"` // the end of its last run's output
}

func init() {
	register("tasks.apply", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		for _, t := range a.Site.Tasks {
			if err := t.Validate(); err != nil {
				return nil, err
			}
		}
		reconcileTasks(ctx, []ols.Site{a.Site}, a.Site.ID, log)
		return nil, nil
	})
	register("tasks.status", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		out := []TaskStatus{}
		for _, t := range a.Site.Tasks {
			if t.Validate() != nil {
				continue
			}
			out = append(out, taskStatus(ctx, a.Site.ID, t.ID))
		}
		return out, nil
	})
	register("tasks.run", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
			Task string   `json:"task"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		for _, t := range a.Site.Tasks {
			if t.ID == a.Task && t.Validate() == nil {
				// its units are made first if it's off (so it can be tried before it's turned on)
				if t.Off || !fileExists(filepath.Join(unitDir, taskUnit(a.Site.ID, t.ID)+".service")) {
					script, service, _ := taskFiles(a.Site, t)
					os.MkdirAll(taskScriptDir, 0o755)
					writeFileAtomic(taskScript(a.Site.ID, t.ID), []byte(script), 0o644)
					writeFileAtomic(filepath.Join(unitDir, taskUnit(a.Site.ID, t.ID)+".service"), []byte(service), 0o644)
					sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload")
				}
				r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "start", "--no-block", taskUnit(a.Site.ID, t.ID)+".service")
				if err != nil {
					return nil, fmt.Errorf("it didn't start: %s", sysx.Tail(r.Output, 2))
				}
				log.Printf("Started")
				return nil, nil
			}
		}
		return nil, fmt.Errorf("no such task")
	})
}

func taskStatus(ctx context.Context, siteID, taskID string) TaskStatus {
	unit := taskUnit(siteID, taskID)
	st := TaskStatus{ID: taskID}
	// times in UTC, as every systemd prints them (--timestamp=unix needs 251;
	// Ubuntu 22.04 has 249)
	utc := []string{"TZ=UTC"}
	r, _ := sysx.Run(ctx, 30*time.Second, utc, "systemctl", "show", unit+".service",
		"-p", "ActiveState", "-p", "Result", "-p", "ExecMainStartTimestamp", "-p", "ExecMainStatus")
	props := map[string]string{}
	for _, l := range strings.Split(r.Output, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			props[k] = v
		}
	}
	st.Running = props["ActiveState"] == "activating" || props["ActiveState"] == "active"
	if t := systemdTime(props["ExecMainStartTimestamp"]); !t.IsZero() {
		st.LastRun = t
		if !st.Running {
			if code, err := strconv.Atoi(props["ExecMainStatus"]); err == nil {
				st.LastExit = &code
			}
			st.Result = props["Result"]
		}
	}
	r, _ = sysx.Run(ctx, 30*time.Second, utc, "systemctl", "show", unit+".timer", "-p", "NextElapseUSecRealtime")
	if _, v, ok := strings.Cut(strings.TrimSpace(r.Output), "="); ok {
		st.Next = systemdTime(v)
	}
	if !st.LastRun.IsZero() {
		r, _ = sysx.Run(ctx, 30*time.Second, nil, "journalctl", "-u", unit+".service", "-n", "20", "--no-pager", "-o", "cat",
			"--since", "@"+strconv.FormatInt(st.LastRun.Unix()-1, 10))
		out := strings.TrimSpace(r.Output)
		if len(out) > 4000 {
			out = out[len(out)-4000:]
		}
		st.Output = out
	}
	return st
}

// systemdTime reads a time as systemctl show prints it with TZ=UTC
// ("Tue 2026-12-01 18:05:40 UTC"), or as @seconds; zero when it's unset.
func systemdTime(v string) time.Time {
	v = strings.TrimSpace(v)
	if v == "" || v == "n/a" || v == "0" {
		return time.Time{}
	}
	if strings.HasPrefix(v, "@") {
		if sec, err := strconv.ParseInt(v[1:], 10, 64); err == nil && sec > 0 {
			return time.Unix(sec, 0).UTC()
		}
		return time.Time{}
	}
	for _, layout := range []string{"Mon 2006-01-02 15:04:05 MST", "2006-01-02 15:04:05 MST"} {
		if t, err := time.Parse(layout, v); err == nil && t.Location().String() == "UTC" {
			return t.UTC()
		}
	}
	return time.Time{}
}
