package helper

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/sysx"
)

// SystemInfo describes the server for the dashboard and the resource meter.
type SystemInfo struct {
	Hostname     string            `json:"hostname"`
	OS           string            `json:"os"`
	Codename     string            `json:"codename"`
	Supported    bool              `json:"supported"`
	WebServer    string            `json:"webServer"`            // openlitespeed, nginx or apache
	WebBlocked   string            `json:"webBlocked,omitempty"` // why Nginx and Apache can't be chosen here
	Arch         string            `json:"arch"`
	CPUs         int               `json:"cpus"`
	MemTotalMB   int               `json:"memTotalMb"`
	MemAvailMB   int               `json:"memAvailMb"`
	SwapTotalMB  int               `json:"swapTotalMb"`
	DiskTotalMB  int               `json:"diskTotalMb"`
	DiskFreeMB   int               `json:"diskFreeMb"`
	UptimeSec    int               `json:"uptimeSec"`
	Load1        float64           `json:"load1"`
	IPs          []string          `json:"ips"`
	Packages     map[string]bool   `json:"packages"`
	Partial      map[string]bool   `json:"partial,omitempty"`  // main part there, the rest missing
	UsingAlt     map[string]string `json:"usingAlt,omitempty"` // package -> the stand-in installed, e.g. valkey -> Redis
	Services     map[string]string `json:"services"`
	Virt         string            `json:"virt"`
	RebootNeeded bool              `json:"rebootNeeded"`
}

func init() {
	register("system.info", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return ReadSystemInfo(ctx), nil
	})
	register("pkg.status", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		out := map[string]bool{}
		for _, p := range pkgs.All() {
			out[p.Name] = packageInstalled(ctx, p)
		}
		return out, nil
	})
	register("pkg.install", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Names []string `json:"names"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if len(a.Names) == 0 {
			return nil, fmt.Errorf("pick at least one package")
		}
		return nil, installPackages(ctx, a.Names, log)
	})
	register("pkg.remove", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Name string `json:"name"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, removePackage(ctx, a.Name, log)
	})
}

// ReadSystemInfo gathers the facts the panel shows; it never fails, it just
// leaves out what it can't read.
func ReadSystemInfo(ctx context.Context) SystemInfo {
	osr := OSRelease()
	si := SystemInfo{
		OS: osr["PRETTY_NAME"], Codename: osr["VERSION_CODENAME"], Arch: runtime.GOARCH, CPUs: runtime.NumCPU(),
		Packages: map[string]bool{}, Services: map[string]string{},
	}
	_, si.Supported = SupportedCodenames[si.Codename]
	si.WebServer = activeWeb()
	si.WebBlocked = webChoiceBlocked()
	si.Hostname, _ = os.Hostname()
	mem := meminfo()
	si.MemTotalMB, si.MemAvailMB, si.SwapTotalMB = mem["MemTotal"]/1024, mem["MemAvailable"]/1024, mem["SwapTotal"]/1024
	var fs syscall.Statfs_t
	if syscall.Statfs("/", &fs) == nil {
		si.DiskTotalMB = int(fs.Blocks * uint64(fs.Bsize) / (1 << 20))
		si.DiskFreeMB = int(fs.Bavail * uint64(fs.Bsize) / (1 << 20))
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			v, _ := strconv.ParseFloat(f[0], 64)
			si.UptimeSec = int(v)
		}
	}
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			si.Load1, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	if ifs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range ifs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLoopback() && !ipn.IP.IsLinkLocalUnicast() {
				si.IPs = append(si.IPs, ipn.IP.String())
			}
		}
	}
	for _, p := range pkgs.All() {
		si.Packages[p.Name] = packageInstalled(ctx, p)
		// For example OpenLiteSpeed brings a basic PHP without curl or intl.
		if !si.Packages[p.Name] && len(p.Apt) > 1 && installed(ctx, p.Apt[0]) {
			if si.Partial == nil {
				si.Partial = map[string]bool{}
			}
			si.Partial[p.Name] = true
		}
		services := p.Services
		if len(p.Alt) > 0 && !allInstalled(ctx, p.Apt) && allInstalled(ctx, p.Alt) {
			services = p.AltServices
			if si.UsingAlt == nil {
				si.UsingAlt = map[string]string{}
			}
			si.UsingAlt[p.Name] = p.AltTitle
		}
		// A web server that's installed but not in use (switched away from)
		// isn't expected to run.
		if si.Packages[p.Name] && !(pkgs.IsWebServer(p.Name) && p.Name != si.WebServer) {
			for _, s := range services {
				if s == "lsws" {
					s = olsUnit() // lshttpd on Ubuntu, where lsws is only an alias
				}
				r, _ := sysx.Run(ctx, 10*time.Second, nil, "systemctl", "is-active", s)
				si.Services[s] = strings.TrimSpace(r.Output)
			}
		}
	}
	if r, err := sysx.Run(ctx, 10*time.Second, nil, "systemd-detect-virt"); err == nil || r.Output != "" {
		si.Virt = strings.TrimSpace(r.Output)
	}
	_, err := os.Stat("/run/reboot-required")
	si.RebootNeeded = err == nil
	return si
}

func meminfo() map[string]int {
	out := map[string]int{}
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(v)
		if len(fields) > 0 {
			n, _ := strconv.Atoi(fields[0])
			out[k] = n
		}
	}
	return out
}
