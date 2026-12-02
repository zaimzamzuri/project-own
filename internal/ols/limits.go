package ols

import (
	"errors"
	"fmt"
	"strings"
)

// Limits are a site's share of the server: the most CPU, memory and
// processes that everything the site runs may use together (its PHP, its
// app, its background jobs and tasks, and its SFTP sessions, which all run
// as the site's own Linux user), and how many PHP requests it serves at
// once. Zero is no limit (for PHP requests: the default, 10).
//
// They're applied to the site user's systemd slice, user-UID.slice: a site
// runs as its own user, so its PHP (OpenLiteSpeed starts it there when the
// site's cgroups setting is on), its app and its tasks (Slice= in their
// units) and its logins all land in it.
type Limits struct {
	CPU        int `json:"cpu,omitempty"`        // percent of one CPU core: 50 is half a core, 200 is two cores
	MemoryMB   int `json:"memoryMb,omitempty"`   // memory in use; past it, nothing goes to swap either
	Processes  int `json:"processes,omitempty"`  // processes and threads at once
	PHPWorkers int `json:"phpWorkers,omitempty"` // PHP requests served at once
}

// DefaultPHPWorkers is how many PHP requests a site serves at once when its
// limits don't say.
const DefaultPHPWorkers = 10

// Workers is how many PHP requests the site serves at once.
func (l Limits) Workers() int {
	if l.PHPWorkers > 0 {
		return l.PHPWorkers
	}
	return DefaultPHPWorkers
}

// Any says whether the site has a CPU, memory or process limit.
func (l Limits) Any() bool { return l.CPU > 0 || l.MemoryMB > 0 || l.Processes > 0 }

func (l Limits) Validate() error {
	switch {
	case l.CPU < 0 || (l.CPU > 0 && l.CPU < 10) || l.CPU > 12800:
		return errors.New("the CPU limit must be from 10% of one core to 128 cores")
	case l.MemoryMB < 0 || (l.MemoryMB > 0 && l.MemoryMB < 64) || l.MemoryMB > 4<<20:
		return errors.New("the memory limit must be 64 MB or more")
	case l.Processes < 0 || (l.Processes > 0 && l.Processes < 16) || l.Processes > 100000:
		return errors.New("the process limit must be 16 or more")
	case l.PHPWorkers < 0 || l.PHPWorkers > 200:
		return errors.New("PHP requests at once must be from 1 to 200")
	}
	return nil
}

// SliceDropIn is the systemd drop-in that puts the limits on the site
// user's slice. Memory is held back (reclaimed, then slowed) from 90% and
// stopped at the limit, with no swap to spill into (or the site would just
// swap, slowing the disk for every site): past it, the kernel ends one of
// the site's processes, never another site's.
func (l Limits) SliceDropIn(domain string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Written by Project OWN: the limits of %s. Change them from the panel.\n[Slice]\n", domain)
	if l.CPU > 0 {
		fmt.Fprintf(&b, "CPUQuota=%d%%\n", l.CPU)
	}
	if l.MemoryMB > 0 {
		fmt.Fprintf(&b, "MemoryHigh=%dM\nMemoryMax=%dM\nMemorySwapMax=0\n", l.MemoryMB*9/10, l.MemoryMB)
	}
	if l.Processes > 0 {
		fmt.Fprintf(&b, "TasksMax=%d\n", l.Processes)
	}
	return b.String()
}
