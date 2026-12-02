package panel

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/projectownhq/own/internal/helper"
)

func TestUndoneUpdate(t *testing.T) {
	s, _, _, owner := setup(t)
	old := rollbackFile
	rollbackFile = filepath.Join(t.TempDir(), "update-rollback.json")
	defer func() { rollbackFile = old }()
	if r := owner.must("GET", "/api/update", nil, 200); r["undone"] != nil || hasCheck(s.runDoctor(context.Background()), "update-undone") {
		t.Fatal("an undone update shown with none written down")
	}
	write := func(rb helper.Rollback) {
		b, _ := json.Marshal(rb)
		os.WriteFile(rollbackFile, b, 0o640)
	}
	write(helper.Rollback{From: "vtest", To: "v9.9.9", Reason: "the panel isn't running (failed)", Log: "panel: boom", At: time.Now(), Back: true})

	s.noteUndoneUpdate()
	s.noteUndoneUpdate() // once only
	n := 0
	for _, e := range s.audit.Recent(50) {
		if e.Action == "update.undone" && e.Target == "v9.9.9" && !e.OK && strings.Contains(e.Detail, "isn't running") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("update.undone in the activity log %d times, want once", n)
	}
	r := owner.must("GET", "/api/update", nil, 200)
	u, _ := r["undone"].(map[string]any)
	if u == nil || u["to"] != "v9.9.9" || u["log"] != "panel: boom" || u["seen"] != true {
		t.Fatalf("update view = %v", r)
	}
	var c *Check
	for _, ch := range s.runDoctor(context.Background()) {
		if ch.ID == "update-undone" {
			c = &ch
		}
	}
	if c == nil || c.Level != "warn" || !strings.Contains(c.Title, "v9.9.9 was undone") || !alertWorthy(*c, false) {
		t.Fatalf("Doctor's check = %+v (alerted even without warnings: %v)", c, c != nil && alertWorthy(*c, false))
	}

	// going back failed too: a problem
	write(helper.Rollback{From: "vtest", To: "v9.9.9", Reason: "the previous program is gone", At: time.Now()})
	if c := s.undoneCheck(); c == nil || c.Level != "bad" {
		t.Errorf("a failed rollback = %+v, want a problem", c)
	}
	// once the server runs the release that was undone (updated again, and it worked), it's history
	write(helper.Rollback{From: "v0.1.0", To: "vtest", Reason: "x", At: time.Now(), Back: true})
	if s.undoneUpdate() != nil {
		t.Error("an undone update still shown while running that release")
	}

	write(helper.Rollback{From: "vtest", To: "v9.9.9", Reason: "x", At: time.Now(), Back: true})
	r = owner.must("DELETE", "/api/update/undone", nil, 200)
	if r["undone"] != nil {
		t.Errorf("still shown after the owner hid it: %v", r)
	}
	if _, err := os.Stat(rollbackFile); !os.IsNotExist(err) {
		t.Error("the note is still there")
	}
}
