package panel

import (
	"strings"
	"testing"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
)

func TestLimits(t *testing.T) {
	s, fh, ts, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "busy.example.com", "kind": "php", "phpVersion": "8.4"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	base := "/api/sites/" + id + "/limits"

	r := owner.must("GET", base, nil, 200)
	if r["ready"] != true || r["canLimit"] != true || r["use"].(map[string]any)["counted"] != true {
		t.Fatalf("limits = %v", r)
	}
	// set: kept with the site, and the web server gets them
	owner.must("PUT", base, map[string]any{"cpu": 50, "memoryMb": 256, "processes": 128, "phpWorkers": 4}, 200)
	if a := mustJSON(fh.lastArgs(t, "ols.apply")); !strings.Contains(a, `"cpu":50`) || !strings.Contains(a, `"memoryMb":256`) || !strings.Contains(a, `"phpWorkers":4`) {
		t.Errorf("ols.apply = %v", a)
	}
	if l := s.liveSite(id).Limits; l != (ols.Limits{CPU: 50, MemoryMB: 256, Processes: 128, PHPWorkers: 4}) {
		t.Errorf("stored %+v", l)
	}
	// refused: too little, more than the server has, PHP requests on a static site
	for _, bad := range []map[string]any{{"cpu": 5}, {"memoryMb": 10}, {"processes": 3}, {"phpWorkers": 500}, {"cpu": 100000}} {
		owner.must("PUT", base, bad, 400)
	}
	st := owner.must("POST", "/api/sites", map[string]any{"domain": "plain.example.com", "kind": "static"}, 200)
	waitJob(t, owner, st["job"].(string))
	owner.must("PUT", "/api/sites/"+st["siteId"].(string)+"/limits", map[string]any{"phpWorkers": 4}, 400)
	owner.must("PUT", "/api/sites/"+st["siteId"].(string)+"/limits", map[string]any{"memoryMb": 128}, 200)

	// only admins set limits; a site's manager may look
	owner.must("POST", "/api/users", map[string]any{"username": "keeper", "password": "keeper password 123", "role": "member",
		"sites": map[string]string{id: "manage"}}, 200)
	mem := newClient(t, ts.URL)
	o := mem.must("POST", "/api/login", map[string]string{"username": "keeper", "password": "keeper password 123"}, 200)
	mem.csrf = o["csrf"].(string)
	mem.must("GET", base, nil, 200)
	mem.must("PUT", base, map[string]any{"cpu": 400}, 403)
	mem.must("GET", "/api/usage", nil, 403)

	// every site's use, and Doctor's word when a site goes over its memory
	s.usage.last = time.Time{}
	s.sampleUsage(t.Context())
	u := owner.must("GET", "/api/usage", nil, 200)
	if len(u["sites"].([]any)) != 2 {
		t.Errorf("usage = %v", u)
	}
	found := false
	for _, c := range s.limitChecks(s.liveSites()) {
		if c.ID == "limit-mem-"+id {
			found = true
		}
	}
	if !found {
		t.Errorf("no memory check: %v", s.limitChecks(s.liveSites()))
	}
	// no limits: no web server change of PHP requests, nothing kept
	owner.must("PUT", base, map[string]any{"phpWorkers": ols.DefaultPHPWorkers}, 200)
	if l := s.liveSite(id).Limits; l != (ols.Limits{}) {
		t.Errorf("default PHP requests kept: %+v", l)
	}
}

func TestUseView(t *testing.T) {
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	sample := func(min int, cpu, held uint64, oom int) usageSample {
		return usageSample{at.Add(time.Duration(min) * time.Minute), helper.SiteUse{Counted: true, CPUUsec: cpu, HeldUsec: held, OOMKills: oom, MemoryBytes: uint64(min) << 20}}
	}
	v := useView("x", []usageSample{
		sample(0, 0, 0, 0),
		sample(1, 30e6, 0, 0),     // half a core
		sample(2, 150e6, 20e6, 2), // two cores, held back, two stopped
		sample(3, 6e6, 0, 0),      // the slice started again: 6 s is new
	})
	if v.CPU != 10 || v.CPUHour != 200 || v.OOMHour != 2 || v.MemoryHour != 3<<20 {
		t.Errorf("%+v", v)
	}
	if v.HeldShare < 0.33 || v.HeldShare > 0.34 {
		t.Errorf("held %v", v.HeldShare)
	}
	if v := useView("y", nil); v.Counted {
		t.Errorf("%+v", v)
	}
}
