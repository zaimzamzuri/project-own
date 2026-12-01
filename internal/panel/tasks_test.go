package panel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/projectownhq/own/internal/ols"
)

func TestTasks(t *testing.T) {
	s, fh, _, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "tasks.example.com", "kind": "php", "phpVersion": "8.4"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	base := "/api/sites/" + id + "/tasks"

	// a task: kept with the site, sent to the helper
	r := owner.must("POST", base, map[string]any{"command": "php ../artisan schedule:run --secret-token=abc", "every": "minute"}, 200)
	tasks := r["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("tasks = %v", r)
	}
	tid := tasks[0].(map[string]any)["id"].(string)
	if a := fh.lastArgs(t, "tasks.apply"); !strings.Contains(mustJSON(a["site"]), "schedule:run") {
		t.Errorf("tasks.apply = %v", a)
	}
	// refused: two lines, an unknown schedule, daily without a time
	for _, bad := range []map[string]any{
		{"command": "echo a\nrm -rf /", "every": "hourly"},
		{"command": "echo a", "every": "yearly"},
		{"command": "echo a", "every": "daily"},
		{"command": "echo a", "every": "daily", "at": "25:00"},
		{"command": "   ", "every": "hourly"},
	} {
		owner.must("POST", base, bad, 400)
	}
	owner.must("POST", base, map[string]any{"command": "./backup.sh", "every": "weekly", "at": "03:30"}, 200)

	// turned off, changed, run now, deleted
	r = owner.must("PUT", base+"/"+tid, map[string]any{"off": true}, 200)
	if !r["tasks"].([]any)[0].(map[string]any)["off"].(bool) {
		t.Errorf("not off: %v", r)
	}
	owner.must("PUT", base+"/"+tid, map[string]any{"every": "daily", "at": "02:00"}, 200)
	owner.must("POST", base+"/"+tid+"/run", map[string]any{}, 200)
	if a := fh.lastArgs(t, "tasks.run"); a["task"] != tid {
		t.Errorf("tasks.run = %v", a)
	}
	owner.must("PUT", base+"/nosuchtask00", map[string]any{"off": true}, 404)
	owner.must("DELETE", base+"/"+tid, nil, 200)
	if r := owner.must("GET", base, nil, 200); len(r["tasks"].([]any)) != 1 {
		t.Errorf("after delete: %v", r)
	}
	// a command can hold a secret: only the schedule goes in the log
	b, _ := os.ReadFile(filepath.Join(s.cfg.DataDir, "audit.log"))
	if !strings.Contains(string(b), "task.add") || strings.Contains(string(b), "secret-token") {
		t.Errorf("audit log:\n%s", b)
	}
}

func TestTaskCalendar(t *testing.T) {
	for every, want := range map[string]string{"minute": "*:*:00", "5m": "*:0/5:00", "30m": "*:0/30:00", "hourly": "*:00:00"} {
		if got := (ols.Task{Every: every}).Calendar(); got != want {
			t.Errorf("%s: %s", every, got)
		}
	}
	if got := (ols.Task{Every: "weekly", At: "03:30"}).Calendar(); got != "Mon *-*-* 03:30:00" {
		t.Errorf("weekly: %s", got)
	}
}
