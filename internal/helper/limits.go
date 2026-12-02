package helper

// Sites' limits (ols.Limits) and what each site uses, both on the site
// user's systemd slice, user-UID.slice. Everything a site runs runs as its
// own Linux user, and lands in that slice: its PHP (OpenLiteSpeed starts it
// there when the site's cgroups setting is on), its app, background jobs
// and tasks (Slice= in their units), a catalogue app's containers (see
// applimits.go) and its SFTP or SSH logins (logind puts them there). A drop-in on the slice holds the limits, so they last across
// restarts; the slice's cgroup counts the use.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/sysx"
)

const (
	limitsDropIn    = "90-own-limits.conf"
	userSliceCgroup = "/sys/fs/cgroup/user.slice"
	accountingConf  = "/etc/systemd/system/user.slice.d/90-own.conf"
	sliceRuntimeDir = "/run/systemd/system.control"
)

var (
	cgroupsOnce sync.Once
	cgroupsOK   bool
)

// cgroupsReady says whether sites can run in their users' slices: cgroups
// v2 with systemd in charge, and the cpu, memory and pids controllers there
// to use (systemd turns them on for a slice when a limit asks; older ones,
// such as Debian 12's, only then). Not so on cgroups v1, nor in most
// containers (LXC, OpenVZ).
func cgroupsReady() bool {
	cgroupsOnce.Do(func() {
		if _, err := os.Stat("/run/systemd/system"); err != nil {
			return
		}
		b, err := os.ReadFile("/sys/fs/cgroup/cgroup.controllers")
		if err != nil {
			return
		}
		have := strings.Fields(string(b))
		for _, c := range []string{"cpu", "memory", "pids"} {
			if !slices.Contains(have, c) {
				return
			}
		}
		cgroupsOK = true
	})
	return cgroupsOK
}

func userSlice(uid string) string { return "user-" + uid + ".slice" }

// siteSlice is the Slice= line that puts a unit of the site's in its
// user's slice, with everything else the site runs ("" when it can't).
func siteSlice(s ols.Site) string {
	if !cgroupsReady() {
		return ""
	}
	u, err := user.Lookup(s.SysUser)
	if err != nil {
		return ""
	}
	return "Slice=" + userSlice(u.Uid) + "\n"
}

// reconcileLimits puts each site's limits on its user's slice, and takes
// them off the slices of sites that no longer have any (or are gone, so a
// new user given the same number never inherits them). A site's app moves
// into its slice (one restart) when it has limits and runs outside it.
func reconcileLimits(ctx context.Context, sites []ols.Site, log *logBuf) {
	if !cgroupsReady() {
		for _, s := range sites {
			if s.Limits.Any() {
				log.Printf("%s's limits can't apply: this server can't group programs (it needs cgroups v2 under systemd, which containers such as LXC and OpenVZ often don't give)", s.Domain)
			}
		}
		return
	}
	type wanted struct {
		l      ols.Limits
		domain string
	}
	want := map[string]wanted{} // by the site user's UID
	var apps []ols.Site
	uids := map[string]string{}
	for _, s := range sites {
		if s.Validate() != nil {
			continue
		}
		u, err := user.Lookup(s.SysUser)
		if err != nil {
			continue
		}
		uids[s.ID] = u.Uid
		if s.Limits.Any() {
			want[u.Uid] = wanted{s.Limits, s.Domain}
			if s.RunsApp() {
				apps = append(apps, s)
			}
		}
	}
	changed := false
	touched := map[string]ols.Limits{} // slices whose limits changed: their limits now
	have, _ := filepath.Glob(filepath.Join(unitDir, "user-*.slice.d", limitsDropIn))
	for _, p := range have {
		uid := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(filepath.Dir(p)), "user-"), ".slice.d")
		if _, ok := want[uid]; !ok {
			os.Remove(p)
			os.Remove(filepath.Dir(p)) // only when empty
			touched[uid] = ols.Limits{}
		}
	}
	for uid, w := range want {
		dir := filepath.Join(unitDir, userSlice(uid)+".d")
		p, body := filepath.Join(dir, limitsDropIn), w.l.SliceDropIn(w.domain)
		if cur, _ := os.ReadFile(p); string(cur) == body {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			log.Printf("couldn't set %s's limits: %v", w.domain, err)
			continue
		}
		if err := writeFileAtomic(p, []byte(body), 0o644); err != nil {
			log.Printf("couldn't set %s's limits: %v", w.domain, err)
			continue
		}
		touched[uid] = w.l
	}
	// count every user slice's CPU, memory and processes
	acct := "# Written by Project OWN: count what each site uses.\n[Slice]\nCPUAccounting=yes\nMemoryAccounting=yes\nTasksAccounting=yes\n"
	if cur, _ := os.ReadFile(accountingConf); string(cur) != acct && len(uids) > 0 {
		os.MkdirAll(filepath.Dir(accountingConf), 0o755)
		if writeFileAtomic(accountingConf, []byte(acct), 0o644) == nil {
			changed = true
		}
	}
	for uid := range touched {
		os.RemoveAll(filepath.Join(sliceRuntimeDir, userSlice(uid)+".d")) // the last values set at runtime
	}
	if changed || len(touched) > 0 {
		sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload")
	}
	for uid, l := range touched {
		if _, err := user.LookupId(uid); err == nil {
			applySlice(ctx, uid, l)
		}
	}
	// OpenLiteSpeed starts a site's PHP in its slice from then on, but PHP
	// that's running keeps going where it started (even across a web
	// server restart): end it once, and the next visit starts it again
	if activeWeb() == pkgs.OpenLiteSpeed {
		for _, s := range sites {
			if s.Kind == "php" && s.Limits.Any() && uids[s.ID] != "" {
				if n := endPHPOutside(uids[s.ID]); n > 0 {
					log.Printf("Restarted %s's PHP so its limits apply to it", s.Domain)
				}
			}
		}
	}
	placeLimitedApps(ctx, sites, log)
	for _, s := range apps {
		unit := "own-app-" + s.ID + ".service"
		up := filepath.Join(unitDir, unit)
		if _, err := os.Stat(up); err != nil {
			continue
		}
		r, _ := sysx.Run(ctx, 30*time.Second, nil, "systemctl", "show", unit, "-p", "ActiveState", "-p", "ControlGroup")
		inSlice := strings.Contains(r.Output, "/"+userSlice(uids[s.ID])+"/")
		if inSlice {
			continue
		}
		if cur, _ := os.ReadFile(up); string(cur) != appUnit(s) {
			if writeFileAtomic(up, []byte(appUnit(s)), 0o644) != nil {
				continue
			}
			sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload")
		}
		if strings.Contains(r.Output, "ActiveState=active") {
			if _, err := sysx.Run(ctx, 2*time.Minute, nil, "systemctl", "restart", unit); err == nil {
				log.Printf("Restarted %s's app so its limits apply to it", s.Domain)
			}
		}
	}
}

// applySlice brings a slice's cgroup in line with its limits now. systemd
// reads a changed drop-in only when a slice starts (a reload or a revert
// leaves a running one as it was), so every value is also set at runtime:
// a limit taken off goes back to the default (for processes, what systemd
// gives user slices, read once the drop-in is gone).
func applySlice(ctx context.Context, uid string, l ols.Limits) {
	unit := userSlice(uid)
	cpu, high, mem, swap, tasks := "CPUQuota=", "infinity", "infinity", "infinity", "infinity"
	if l.CPU > 0 {
		cpu = fmt.Sprintf("CPUQuota=%d%%", l.CPU)
	}
	if l.MemoryMB > 0 {
		high, mem, swap = fmt.Sprintf("%dM", l.MemoryMB*9/10), fmt.Sprintf("%dM", l.MemoryMB), "0"
	}
	if l.Processes > 0 {
		tasks = strconv.Itoa(l.Processes)
	} else if r, err := sysx.Run(ctx, 30*time.Second, nil, "systemctl", "show", unit, "-p", "TasksMax", "--value"); err == nil && strings.TrimSpace(r.Output) != "" {
		tasks = strings.TrimSpace(r.Output)
	}
	sysx.Run(ctx, time.Minute, nil, "systemctl", "set-property", "--runtime", unit, cpu, "MemoryHigh="+high, "MemoryMax="+mem, "MemorySwapMax="+swap, "TasksMax="+tasks)
}

// endPHPOutside ends a user's PHP processes that run outside its slice,
// and says how many there were.
func endPHPOutside(uid string) int {
	want, err := strconv.Atoi(uid)
	if err != nil {
		return 0
	}
	entries, _ := os.ReadDir("/proc")
	n := 0
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		comm, _ := os.ReadFile(filepath.Join(dir, "comm"))
		if !strings.HasPrefix(string(comm), "lsphp") {
			continue
		}
		var st syscall.Stat_t
		if syscall.Stat(dir, &st) != nil || int(st.Uid) != want {
			continue
		}
		cg, _ := os.ReadFile(filepath.Join(dir, "cgroup"))
		if strings.Contains(string(cg), "/"+userSlice(uid)+"/") {
			continue
		}
		if syscall.Kill(pid, syscall.SIGTERM) == nil {
			n++
		}
	}
	return n
}

// SiteUse is what a site uses, from its user's slice. Its counters start
// again when the slice does (after every one of the site's programs has
// stopped, or a restart of the server).
type SiteUse struct {
	ID          string `json:"id"`
	Counted     bool   `json:"counted"`       // the slice is there: something of the site's has run
	CPUUsec     uint64 `json:"cpuUsec"`       // CPU time used, in microseconds
	MemoryBytes uint64 `json:"memoryBytes"`   // memory in use now
	MemoryPeak  uint64 `json:"memoryPeak"`    // the most it has used (0: the kernel doesn't say)
	Processes   int    `json:"processes"`     // processes and threads now
	OOMKills    int    `json:"oomKills"`      // processes ended for going over the memory limit
	HeldUsec    uint64 `json:"throttledUsec"` // time held back by the CPU limit
	MemoryHigh  int    `json:"memoryHigh"`    // times held back near the memory limit
}

func init() {
	register("limits.usage", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Sites []struct {
				ID      string `json:"id"`
				SysUser string `json:"sysUser"`
			} `json:"sites"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		out := map[string]any{"ready": cgroupsReady(), "phpCounted": cgroupsReady() && activeWeb() == pkgs.OpenLiteSpeed}
		var use []SiteUse
		for _, s := range a.Sites {
			if !strings.HasPrefix(s.SysUser, "own_") {
				continue
			}
			u := SiteUse{ID: s.ID}
			if acc, err := user.Lookup(s.SysUser); err == nil && cgroupsReady() {
				readSliceUse(filepath.Join(userSliceCgroup, userSlice(acc.Uid)), &u)
			}
			use = append(use, u)
		}
		out["sites"] = use
		return out, nil
	})
}

// readSliceUse reads a slice's counters from its cgroup folder.
func readSliceUse(dir string, u *SiteUse) {
	if _, err := os.Stat(dir); err != nil {
		return
	}
	u.Counted = true
	keyed := func(name string, each func(k string, v uint64)) {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			k, v, ok := strings.Cut(sc.Text(), " ")
			if !ok {
				continue
			}
			if n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil {
				each(k, n)
			}
		}
	}
	one := func(name string) uint64 {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return 0
		}
		n, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
		return n
	}
	keyed("cpu.stat", func(k string, v uint64) {
		switch k {
		case "usage_usec":
			u.CPUUsec = v
		case "throttled_usec":
			u.HeldUsec = v
		}
	})
	keyed("memory.events", func(k string, v uint64) {
		switch k {
		case "oom_kill":
			u.OOMKills = int(v)
		case "high":
			u.MemoryHigh = int(v)
		}
	})
	u.MemoryBytes = one("memory.current")
	u.MemoryPeak = one("memory.peak")
	u.Processes = int(one("pids.current"))
}
