package panel

// Sites' limits (ols.Limits: CPU, memory, processes and PHP requests at
// once, on everything a site runs) and what each site uses. The helper
// puts the limits on the site user's systemd slice and reads its counters;
// the panel takes a sample every minute and keeps an hour of them, so it
// can say what a site used over the last minute and the last hour, and
// Doctor can say when a site keeps running into its limits.
//
// Only admins set limits: they're the server's to give, not the site's.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/store"
)

const usageKeep = 61 // samples: an hour of minutes

type usageSample struct {
	t time.Time
	helper.SiteUse
}

type usageWatch struct {
	mu         sync.Mutex
	last       time.Time
	ready      bool
	phpCounted bool
	samples    map[string][]usageSample // site ID: oldest first
}

// SiteUseView is what a site used lately, as the panel shows it.
type SiteUseView struct {
	ID         string  `json:"id"`
	Domain     string  `json:"domain,omitempty"`
	Counted    bool    `json:"counted"`
	CPU        float64 `json:"cpu"`        // percent of one core over the last minute
	CPUHour    float64 `json:"cpuHour"`    // the busiest minute in the last hour
	Memory     uint64  `json:"memory"`     // bytes in use now
	MemoryHour uint64  `json:"memoryHour"` // the most seen in the last hour
	Processes  int     `json:"processes"`
	OOMHour    int     `json:"oomHour"`  // processes stopped for going over the memory limit in the last hour
	HeldShare  float64 `json:"heldHour"` // share of the last hour's minutes the CPU limit held it back
}

// sampleUsage reads every live site's counters once a minute.
func (s *Server) sampleUsage(ctx context.Context) {
	s.usage.mu.Lock()
	if time.Since(s.usage.last) < 50*time.Second {
		s.usage.mu.Unlock()
		return
	}
	s.usage.last = time.Now()
	s.usage.mu.Unlock()
	s.readUsage(ctx)
}

// readUsage takes a sample now.
func (s *Server) readUsage(ctx context.Context) {
	var list []map[string]string
	for _, x := range s.liveSites() {
		list = append(list, map[string]string{"id": x.ID, "sysUser": x.SysUser})
	}
	if len(list) == 0 {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := s.call(cctx, nil, "limits.usage", map[string]any{"sites": list})
	if err != nil {
		return
	}
	var r struct {
		Ready      bool             `json:"ready"`
		PHPCounted bool             `json:"phpCounted"`
		Sites      []helper.SiteUse `json:"sites"`
	}
	if json.Unmarshal(resp.Result, &r) != nil {
		return
	}
	now := time.Now()
	s.usage.mu.Lock()
	defer s.usage.mu.Unlock()
	s.usage.ready, s.usage.phpCounted = r.Ready, r.PHPCounted
	if s.usage.samples == nil {
		s.usage.samples = map[string][]usageSample{}
	}
	seen := map[string]bool{}
	for _, u := range r.Sites {
		seen[u.ID] = true
		l := append(s.usage.samples[u.ID], usageSample{now, u})
		if len(l) > usageKeep {
			l = l[len(l)-usageKeep:]
		}
		s.usage.samples[u.ID] = l
	}
	for id := range s.usage.samples {
		if !seen[id] {
			delete(s.usage.samples, id)
		}
	}
}

// since is how much a counter grew from a to b: a counter that went down
// started again (its slice did), so all of b is new.
func since(a, b uint64) uint64 {
	if b >= a {
		return b - a
	}
	return b
}

// useView sums up a site's samples.
func useView(id string, l []usageSample) SiteUseView {
	v := SiteUseView{ID: id}
	if len(l) == 0 {
		return v
	}
	cur := l[len(l)-1]
	v.Counted, v.Memory, v.Processes = cur.Counted, cur.MemoryBytes, cur.Processes
	v.MemoryHour = cur.MemoryBytes
	held := 0
	for i := 1; i < len(l); i++ {
		a, b := l[i-1], l[i]
		wall := b.t.Sub(a.t).Microseconds()
		if wall <= 0 {
			continue
		}
		pct := float64(since(a.CPUUsec, b.CPUUsec)) / float64(wall) * 100
		if i == len(l)-1 {
			v.CPU = pct
		}
		v.CPUHour = max(v.CPUHour, pct)
		v.MemoryHour = max(v.MemoryHour, b.MemoryBytes)
		v.OOMHour += int(since(uint64(a.OOMKills), uint64(b.OOMKills)))
		if since(a.HeldUsec, b.HeldUsec) > uint64(wall)/10 {
			held++
		}
	}
	if len(l) > 1 {
		v.HeldShare = float64(held) / float64(len(l)-1)
	}
	return v
}

func (s *Server) siteUse(id string) (SiteUseView, bool, bool) {
	s.usage.mu.Lock()
	defer s.usage.mu.Unlock()
	return useView(id, s.usage.samples[id]), s.usage.ready, s.usage.phpCounted
}

// serverSize is the server's CPU cores and memory, for the limits offered.
func serverSize() (cpus int, memMB int) {
	cpus = runtime.NumCPU()
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return cpus, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "MemTotal:"); ok {
			kb, _ := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")))
			return cpus, kb / 1024
		}
	}
	return cpus, 0
}

func limitsSiteOK(site *store.Site) error {
	if site.Kind == "balancer" || (site.Kind == "proxy" && site.AppID == "") {
		return errf(http.StatusBadRequest, "this kind of site runs nothing of its own to limit")
	}
	return nil
}

func (s *Server) getLimits(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelView)
	if err != nil {
		return nil, err
	}
	s.usage.mu.Lock()
	n := len(s.usage.samples[site.ID])
	s.usage.mu.Unlock()
	if n == 0 {
		// no sample yet (a new site, or the panel just started)
		s.readUsage(r.Context())
	}
	use, ready, php := s.siteUse(site.ID)
	cpus, mem := serverSize()
	return map[string]any{"limits": site.Limits, "use": use, "ready": ready, "phpCounted": php,
		"server": map[string]int{"cpus": cpus, "memoryMb": mem}, "canLimit": limitsSiteOK(site) == nil,
		"phpWorkers": ols.DefaultPHPWorkers}, nil
}

func (s *Server) setLimits(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errf(http.StatusForbidden, "only the server's admins can set a site's limits")
	}
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	if err := limitsSiteOK(site); err != nil {
		return nil, err
	}
	var l ols.Limits
	if err := decodeBody(r, &l); err != nil {
		return nil, err
	}
	if err := l.Validate(); err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	if l.PHPWorkers != 0 && site.Kind != "php" {
		return nil, errf(http.StatusBadRequest, "only a PHP site serves PHP requests")
	}
	if l.PHPWorkers == ols.DefaultPHPWorkers {
		l.PHPWorkers = 0
	}
	if cpus, mem := serverSize(); l.CPU > cpus*100 {
		return nil, errf(http.StatusBadRequest, fmt.Sprintf("this server has %d CPU cores, so the most is %d%%", cpus, cpus*100))
	} else if mem > 0 && l.MemoryMB > mem {
		return nil, errf(http.StatusBadRequest, fmt.Sprintf("this server has %d MB of memory", mem))
	}
	var old ols.Limits
	set := func(v ols.Limits) {
		s.store.Update(func(st *store.State) error {
			if x := st.SiteByID(site.ID); x != nil {
				old, x.Limits = x.Limits, v
			}
			return nil
		})
	}
	set(l)
	_, err = s.call(r.Context(), nil, "ols.apply", s.olsConfig(s.liveSites()))
	if err != nil {
		set(old)
	}
	s.audited(r, p, "site.limits", site.Domain, err)
	if err != nil {
		return nil, err
	}
	return map[string]any{"limits": l}, nil
}

// usageList is every live site's use, busiest first.
func (s *Server) usageList(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	sites := s.liveSites()
	s.usage.mu.Lock()
	have := len(s.usage.samples) > 0
	s.usage.mu.Unlock()
	if !have {
		s.readUsage(r.Context())
	}
	var out []SiteUseView
	limits := map[string]ols.Limits{}
	ready, php := false, false
	for _, x := range sites {
		v, rd, ph := s.siteUse(x.ID)
		ready, php = rd, ph
		v.Domain = x.Domain
		limits[x.ID] = x.Limits
		out = append(out, v)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CPU != out[j].CPU {
			return out[i].CPU > out[j].CPU
		}
		return out[i].Memory > out[j].Memory
	})
	cpus, mem := serverSize()
	return map[string]any{"sites": out, "limits": limits, "ready": ready, "phpCounted": php,
		"server": map[string]int{"cpus": cpus, "memoryMb": mem}}, nil
}

// limitChecks are Doctor's findings about limits: a site whose processes
// were stopped for going over its memory limit, or that its CPU limit held
// back most of the last quarter hour.
func (s *Server) limitChecks(sites []*store.Site) []Check {
	var out []Check
	for _, site := range sites {
		if !site.Limits.Any() {
			continue
		}
		s.usage.mu.Lock()
		l := s.usage.samples[site.ID]
		if len(l) > 16 {
			l = l[len(l)-16:]
		}
		v := useView(site.ID, l)
		s.usage.mu.Unlock()
		if v.OOMHour > 0 && site.Limits.MemoryMB > 0 {
			out = append(out, Check{ID: "limit-mem-" + site.ID, Level: "warn",
				Title:  fmt.Sprintf("%s went over its memory limit (%d MB)", site.Domain, site.Limits.MemoryMB),
				Detail: fmt.Sprintf("%s stopped in the last 15 minutes, so some visits may have failed.", plural(v.OOMHour, "One of its processes was", strconv.Itoa(v.OOMHour)+" of its processes were")),
				Fix:    "Raise its memory limit (the site's Limits), or have it use less: fewer PHP requests at once, or a lower PHP memory limit in Optimize."})
		}
		if v.HeldShare > 0.5 && site.Limits.CPU > 0 {
			out = append(out, Check{ID: "limit-cpu-" + site.ID, Level: "warn",
				Title: fmt.Sprintf("%s is held back by its CPU limit (%d%%)", site.Domain, site.Limits.CPU),
				Fix:   "It wanted more CPU most of the last 15 minutes, so its pages may be slow. Raise its CPU limit if the server has room, or look at what it's doing in its logs."})
		}
	}
	return out
}
