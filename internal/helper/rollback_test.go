package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeServer stands in for systemd, the processes and their sockets.
type fakeServer struct {
	now      time.Time
	states   map[string]func(time.Time) unitState // per unit, by the clock
	newExe   bool                                 // the processes run the new program
	panelErr error
	helperOK bool
	calls    []string
}

func (f *fakeServer) env(t *testing.T) watchEnv {
	newBin, _ := os.Stat(ownBinary)
	other := filepath.Join(t.TempDir(), "other")
	os.WriteFile(other, []byte("old"), 0o755)
	oldBin, _ := os.Stat(other)
	return watchEnv{
		unit: func(_ context.Context, name string) unitState { return f.states[name](f.now) },
		exe: func(int) (os.FileInfo, error) {
			if f.newExe {
				return newBin, nil
			}
			return oldBin, nil
		},
		panel: func(context.Context) error { return f.panelErr },
		helper: func(context.Context) error {
			if f.helperOK {
				return nil
			}
			return errors.New("connection refused")
		},
		systemctl: func(_ context.Context, args ...string) error {
			f.calls = append(f.calls, strings.Join(args, " "))
			return nil
		},
		journal: func(context.Context) string { return "own-panel: can't read the settings" },
		save: func(rb Rollback) error {
			f.calls = append(f.calls, "note back="+map[bool]string{true: "yes", false: "no"}[rb.Back])
			return saveRollback(rb)
		},
		sleep: func(d time.Duration) { f.now = f.now.Add(d) },
		now:   func() time.Time { return f.now },
	}
}

func steady(pid int) func(time.Time) unitState {
	return func(time.Time) unitState { return unitState{Active: "active", PID: pid} }
}

func setupBinaries(t *testing.T) {
	dir := t.TempDir()
	old := ownBinary
	ownBinary = filepath.Join(dir, "own")
	t.Cleanup(func() { ownBinary = old })
	os.WriteFile(ownBinary, []byte("new"), 0o755)
	os.WriteFile(ownBinary+".previous", []byte("previous"), 0o755)
	oldPath := rollbackPath
	rollbackPath = filepath.Join(dir, "update-rollback.json")
	t.Cleanup(func() { rollbackPath = oldPath })
}

func TestWatchUpdate(t *testing.T) {
	setupBinaries(t)
	start := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		f      fakeServer
		reason string // "" when it works
		early  bool   // known before the time runs out
	}{
		{"works", fakeServer{states: map[string]func(time.Time) unitState{"own-helper.service": steady(10), "own-panel.service": steady(20)}, newExe: true, helperOK: true}, "", false},
		{"panel never starts", fakeServer{states: map[string]func(time.Time) unitState{"own-helper.service": steady(10),
			"own-panel.service": func(time.Time) unitState { return unitState{Active: "failed"} }}, newExe: true, helperOK: true}, "the panel stopped, and systemd gave up restarting it", true},
		{"still the old program", fakeServer{states: map[string]func(time.Time) unitState{"own-helper.service": steady(10), "own-panel.service": steady(20)}, helperOK: true},
			"the helper didn't restart on the new program", false},
		{"helper doesn't answer", fakeServer{states: map[string]func(time.Time) unitState{"own-helper.service": steady(10), "own-panel.service": steady(20)}, newExe: true},
			"the helper doesn't answer: connection refused", false},
		{"panel doesn't answer", fakeServer{states: map[string]func(time.Time) unitState{"own-helper.service": steady(10), "own-panel.service": steady(20)}, newExe: true, helperOK: true, panelErr: errors.New("no such file")},
			"the panel doesn't answer: no such file", false},
		{"panel keeps restarting", fakeServer{states: map[string]func(time.Time) unitState{"own-helper.service": steady(10),
			"own-panel.service": func(now time.Time) unitState {
				return unitState{Active: "active", PID: 100 + int(now.Sub(start)/(10*time.Second))}
			}}, newExe: true, helperOK: true},
			"the panel or the helper keeps restarting", false},
		{"systemd gave up", fakeServer{states: map[string]func(time.Time) unitState{"own-helper.service": steady(10),
			"own-panel.service": func(now time.Time) unitState {
				if now.Sub(start) < 10*time.Second {
					return unitState{Active: "activating"}
				}
				return unitState{Active: "failed"}
			}}, newExe: true, helperOK: true}, "the panel stopped, and systemd gave up restarting it", true},
		{"stops as soon as it starts", fakeServer{states: map[string]func(time.Time) unitState{"own-panel.service": steady(20),
			// counted from what it was before: an older count isn't this update's
			"own-helper.service": func(now time.Time) unitState {
				return unitState{Active: "activating", Restarts: 7 + int(now.Sub(start)/(2*time.Second))}
			}}, newExe: true, helperOK: true}, "the helper stops as soon as it starts (systemd restarted it 3 times)", true},
		{"slow to start", fakeServer{states: map[string]func(time.Time) unitState{"own-helper.service": steady(10),
			"own-panel.service": func(time.Time) unitState { return unitState{Active: "activating"} }}, newExe: true, helperOK: true},
			"the panel didn't finish starting", false},
		{"comes up late", fakeServer{states: map[string]func(time.Time) unitState{"own-helper.service": steady(10),
			"own-panel.service": func(now time.Time) unitState {
				if now.Sub(start) < time.Minute {
					return unitState{Active: "activating"}
				}
				return unitState{Active: "active", PID: 20}
			}}, newExe: true, helperOK: true}, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := c.f
			f.now = start
			got := f.env(t).watch(context.Background())
			if got != c.reason {
				t.Fatalf("watch = %q, want %q", got, c.reason)
			}
			if c.reason == "" && f.now.Sub(start) < settleFor {
				t.Errorf("called it working after %v, before it settled", f.now.Sub(start))
			}
			if c.reason != "" && !c.early && f.now.Sub(start) < watchFor {
				t.Errorf("gave up after %v", f.now.Sub(start))
			}
			if c.early && f.now.Sub(start) > 30*time.Second {
				t.Errorf("took %v to see it", f.now.Sub(start))
			}
		})
	}
}

func TestRollBack(t *testing.T) {
	setupBinaries(t)
	f := fakeServer{now: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}
	rb := f.env(t).rollBack(context.Background(), "v0.30.0", "v0.31.0", "the panel isn't running (failed)")
	if !rb.Back || rb.From != "v0.30.0" || rb.To != "v0.31.0" || !strings.Contains(rb.Log, "can't read") {
		t.Fatalf("rollback = %+v", rb)
	}
	if b, _ := os.ReadFile(ownBinary); string(b) != "previous" {
		t.Errorf("own is %q, want the previous program back", b)
	}
	if b, _ := os.ReadFile(ownBinary + ".failed"); string(b) != "new" {
		t.Errorf("own.failed is %q, want the program that didn't work", b)
	}
	want := []string{"stop own-panel.service own-helper.service", "reset-failed own-panel.service own-helper.service", "note back=yes", "start own-helper.service own-panel.service"}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Errorf("systemctl calls = %q", f.calls)
	}
	got, err := ReadRollback()
	if err != nil || got.To != "v0.31.0" || !got.Back || got.Reason != rb.Reason {
		t.Fatalf("read back %+v, %v", got, err)
	}

	// with nothing to go back to, it says so and touches nothing
	os.Remove(ownBinary + ".failed")
	f.calls = nil
	rb = f.env(t).rollBack(context.Background(), "v0.30.0", "v0.31.0", "the panel isn't running (failed)")
	if rb.Back || !strings.Contains(rb.Reason, "previous program is gone") || strings.Join(f.calls, "|") != "note back=no" {
		t.Fatalf("with no previous program: %+v, calls %q", rb, f.calls)
	}
}

func TestWatchUpdateArgs(t *testing.T) {
	for _, args := range [][]string{nil, {"v0.30.0"}, {"v0.30.0", "v1; rm -rf /"}, {"0.30.0", "v0.31.0"}} {
		if err := WatchUpdate(context.Background(), args); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("WatchUpdate(%q) = %v, want a usage error", args, err)
		}
	}
}
