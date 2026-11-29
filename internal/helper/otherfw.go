package helper

// Other firewalls on the same server. Some cloud images, such as Oracle
// Cloud's Ubuntu, ship iptables rules that end in a catch-all REJECT. An
// incoming packet must pass every firewall on the server, so that rule would
// block web traffic even though Project OWN's own rules allow it. Once Project
// OWN's firewall is in charge (it drops everything not allowed), the catch-all
// is redundant, so it's removed: at once in memory, and on disk only after
// the change is confirmed. An undo puts the previous rules back.
//
// Ports the old rules allowed (other than SSH, which always stays open) are
// reported, so the panel can keep them open on its first setup.

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/sysx"
)

const otherFwSaved = "/etc/own/other-firewall-before" // + ".v4" / ".v6"

// setupRuleTag marks the rule the installer adds to such a firewall so the
// setup link works before Project OWN's own firewall is on.
const setupRuleTag = "--comment own-setup"

var (
	catchAllRe = regexp.MustCompile(`^-A INPUT -j (REJECT|DROP)( --reject-with [a-z0-9-]+)?$`)
	dportRe    = regexp.MustCompile(`--dports? ([0-9,:]+)`)
	protoRe    = regexp.MustCompile(`-p (tcp|udp)\b`)
)

type ipFamily struct {
	ext, tool, save, restore, rulesFile string
}

var ipFamilies = []ipFamily{
	{"v4", "iptables", "iptables-save", "iptables-restore", "/etc/iptables/rules.v4"},
	{"v6", "ip6tables", "ip6tables-save", "ip6tables-restore", "/etc/iptables/rules.v6"},
}

func (f ipFamily) available() bool {
	_, err := exec.LookPath(f.tool)
	return err == nil
}

// inputRules lists the INPUT chain of the other firewall, as iptables -S prints it.
func (f ipFamily) inputRules(ctx context.Context) []string {
	if !f.available() {
		return nil
	}
	r, err := sysx.Run(ctx, 20*time.Second, nil, f.tool, "-S", "INPUT")
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(r.Output), "\n")
}

// OtherFirewall describes firewalls on this server besides Project OWN's.
type OtherFirewall struct {
	CatchAll  bool     `json:"catchAll"`            // a rule rejects everything not allowed
	UFW       bool     `json:"ufw"`                 // UFW is turned on
	OpenPorts []string `json:"openPorts,omitempty"` // ports it allows to everyone, besides SSH
}

func readOtherFirewall(ctx context.Context) OtherFirewall {
	var lines []string
	for _, f := range ipFamilies {
		lines = append(lines, f.inputRules(ctx)...)
	}
	o := parseOtherFirewall(lines, sshPorts())
	if r, err := sysx.Run(ctx, 10*time.Second, nil, "ufw", "status"); err == nil && strings.Contains(r.Output, "Status: active") {
		o.UFW = true
	}
	return o
}

// parseOtherFirewall reads iptables -S INPUT lines (both families).
func parseOtherFirewall(lines []string, sshPortList []int) OtherFirewall {
	var o OtherFirewall
	ssh := map[string]bool{}
	for _, p := range sshPortList {
		ssh[strconv.Itoa(p)+"/tcp"] = true
	}
	seen := map[string]bool{}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if catchAllRe.MatchString(line) {
			o.CatchAll = true
			continue
		}
		if strings.Contains(line, setupRuleTag) {
			continue
		}
		// only rules that open a port to everyone: no source, no interface
		if !strings.HasSuffix(line, "-j ACCEPT") || strings.Contains(line, " -s ") || strings.Contains(line, " -i ") {
			continue
		}
		pm, dm := protoRe.FindStringSubmatch(line), dportRe.FindStringSubmatch(line)
		if pm == nil || dm == nil {
			continue
		}
		for _, port := range strings.Split(dm[1], ",") {
			if strings.Contains(port, ":") { // ranges stay closed; they're rare and broad
				continue
			}
			k := port + "/" + pm[1]
			if !ssh[k] && !seen[k] {
				seen[k] = true
				o.OpenPorts = append(o.OpenPorts, k)
			}
		}
	}
	sort.Strings(o.OpenPorts)
	return o
}

// relaxOtherFirewall removes catch-all rules from the other firewall's INPUT
// chain, saving its rules first so an undo can bring them back. It returns
// whether it changed anything.
func relaxOtherFirewall(ctx context.Context, log *logBuf) bool {
	changed := false
	for _, f := range ipFamilies {
		var catchAll []string
		for _, line := range f.inputRules(ctx) {
			if catchAllRe.MatchString(line) || strings.Contains(line, setupRuleTag) {
				catchAll = append(catchAll, line)
			}
		}
		if len(catchAll) == 0 {
			continue
		}
		saved := otherFwSaved + "." + f.ext
		if _, err := os.Stat(saved); err != nil {
			if r, err := sysx.Run(ctx, 20*time.Second, nil, f.save); err == nil {
				writeFileAtomic(saved, []byte(r.Output), 0o600)
			} else {
				log.Printf("Couldn't save the other firewall's rules, so they were left alone")
				continue
			}
		}
		for _, line := range catchAll {
			args := append([]string{"-D", "INPUT"}, strings.Fields(strings.TrimPrefix(line, "-A INPUT "))...)
			if _, err := sysx.Run(ctx, 20*time.Second, nil, f.tool, args...); err == nil {
				changed = true
			}
		}
	}
	if changed {
		log.Printf("This server also had firewall rules (%s) that rejected everything except SSH. Project OWN's firewall does that job now, so that last rule was removed; your sites can be reached.", "iptables")
	}
	return changed
}

// keepOtherFirewallChange writes the relaxed rules to disk, so they last
// after a restart, and forgets the saved copy. Called once a change is
// confirmed, or straight away when there's no undo timer.
func keepOtherFirewallChange(log *logBuf) {
	for _, f := range ipFamilies {
		saved := otherFwSaved + "." + f.ext
		if _, err := os.Stat(saved); err != nil {
			continue
		}
		os.Remove(saved)
		b, err := os.ReadFile(f.rulesFile)
		if err != nil {
			continue
		}
		var out []string
		dropped := 0
		for _, line := range strings.Split(string(b), "\n") {
			if catchAllRe.MatchString(strings.TrimSpace(line)) {
				dropped++
				continue
			}
			out = append(out, line)
		}
		if dropped == 0 {
			continue
		}
		backup := f.rulesFile + ".own-backup"
		if _, err := os.Stat(backup); err != nil {
			writeFileAtomic(backup, b, 0o600)
		}
		mode := os.FileMode(0o640)
		if fi, err := os.Stat(f.rulesFile); err == nil {
			mode = fi.Mode().Perm() // keep the file's own permissions
		}
		if err := writeFileAtomic(f.rulesFile, []byte(strings.Join(out, "\n")), mode); err == nil {
			log.Printf("Saved: %s no longer rejects everything (the original is kept as %s)", f.rulesFile, backup)
		}
	}
}

// restoreOtherFirewallCmd is the shell snippet the undo timer runs to put
// the other firewall's rules back. The paths are constants.
func restoreOtherFirewallCmd() string {
	var parts []string
	for _, f := range ipFamilies {
		saved := otherFwSaved + "." + f.ext
		parts = append(parts, "if [ -f "+saved+" ]; then "+f.restore+" < "+saved+"; rm -f "+saved+"; fi")
	}
	return strings.Join(parts, "; ")
}

// Cloud says which cloud provider runs this server, if it has a firewall of
// its own that also needs the ports opened, and where to find it.
type Cloud struct {
	Name     string `json:"name"`
	Firewall string `json:"firewall"`
}

func detectCloud() *Cloud {
	read := func(f string) string {
		b, _ := os.ReadFile("/sys/class/dmi/id/" + f)
		return strings.TrimSpace(string(b))
	}
	vendor, product, tag := read("sys_vendor"), read("product_name"), read("chassis_asset_tag")
	switch {
	case tag == "OracleCloud.com":
		return &Cloud{"Oracle Cloud", "the Security List of the server's subnet (Networking, Virtual cloud networks)"}
	case vendor == "Amazon EC2" || strings.HasPrefix(product, "Amazon EC2"):
		return &Cloud{"AWS", "the instance's Security Group"}
	case vendor == "Google":
		return &Cloud{"Google Cloud", "the VPC firewall rules"}
	case tag == "7783-7084-3265-9085-8269-3286-77": // Azure's fixed asset tag
		return &Cloud{"Azure", "the Network Security Group"}
	}
	return nil
}
