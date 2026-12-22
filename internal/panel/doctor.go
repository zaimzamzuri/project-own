package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

// Check is one Doctor finding, in plain words, with the fix.
type Check struct {
	ID     string `json:"id"`
	Level  string `json:"level"` // ok, info (nothing's wrong, but worth knowing), warn, bad
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Fix    string `json:"fix,omitempty"`
}

func (s *Server) doctor(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	return s.runDoctor(ctx), nil
}

func (s *Server) runDoctor(ctx context.Context) []Check {
	var out []Check
	add := func(c Check) { out = append(out, c) }
	resp, err := s.call(ctx, nil, "system.info", nil)
	if err != nil {
		return []Check{{ID: "helper", Level: "bad", Title: "The panel can't reach its helper", Detail: err.Error(),
			Fix: "Run `sudo systemctl restart own-helper` on the server."}}
	}
	var si helper.SystemInfo
	json.Unmarshal(resp.Result, &si)

	if !si.Supported {
		add(Check{ID: "os", Level: "bad", Title: "This system version isn't supported", Detail: si.OS,
			Fix: "Use Debian 12 or 13, or Ubuntu 22.04, 24.04 or 26.04."})
	}
	if si.DiskTotalMB > 0 {
		freePct := 100 * si.DiskFreeMB / si.DiskTotalMB
		switch {
		case freePct < 10:
			add(Check{ID: "disk", Level: "bad", Title: "The disk is almost full", Detail: fmt.Sprintf("%d%% free (%d MB)", freePct, si.DiskFreeMB),
				Fix: "Delete old backups or files, or move to a bigger disk. Sites and databases fail when the disk fills up."})
		case freePct < 20:
			add(Check{ID: "disk", Level: "warn", Title: "The disk is getting full", Detail: fmt.Sprintf("%d%% free (%d MB)", freePct, si.DiskFreeMB),
				Fix: "Clean up soon: old backups, logs or unused sites."})
		default:
			add(Check{ID: "disk", Level: "ok", Title: "Disk space", Detail: fmt.Sprintf("%d%% free", freePct)})
		}
	}
	if si.MemTotalMB > 0 {
		if 100*si.MemAvailMB/si.MemTotalMB < 10 {
			add(Check{ID: "memory", Level: "warn", Title: "Memory is nearly used up", Detail: fmt.Sprintf("%d MB of %d MB free", si.MemAvailMB, si.MemTotalMB),
				Fix: "Remove packages you don't use, or move to a server with more memory."})
		} else {
			add(Check{ID: "memory", Level: "ok", Title: "Memory", Detail: fmt.Sprintf("%d MB of %d MB free", si.MemAvailMB, si.MemTotalMB)})
		}
		if si.SwapTotalMB == 0 && si.MemTotalMB < 2048 {
			add(Check{ID: "swap", Level: "warn", Title: "No swap on a small server",
				Fix: "Swap gives a safety margin when memory runs out. The installer adds it; on WSL or containers it may be unavailable."})
		}
	}
	var running []string
	for svc, state := range si.Services {
		if state != "active" {
			add(Check{ID: "service-" + svc, Level: "bad", Title: svc + " isn't running", Detail: "state: " + state,
				Fix: "Run `sudo systemctl restart " + svc + "`; if it stops again, check `journalctl -u " + svc + "`."})
		} else {
			running = append(running, svc)
		}
	}
	if len(running) > 0 {
		sort.Strings(running)
		add(Check{ID: "services", Level: "ok", Title: "Services running", Detail: strings.Join(running, ", ")})
	}
	if c := s.undoneCheck(); c != nil {
		add(*c)
	}
	if u := s.updateView(); u["newer"] == true {
		rel := u["latest"].(*helper.Release)
		add(Check{ID: "update", Level: "warn", Title: "Project OWN " + rel.Tag + " is out",
			Detail: "This server runs " + s.cfg.Version + ".",
			Fix:    "Open the Dashboard and click Update. Your sites keep running while it updates."})
	}
	if si.RebootNeeded {
		add(Check{ID: "reboot", Level: "warn", Title: "A restart is needed to finish security updates",
			Fix: "Restart the server at a quiet time."})
	}
	for _, c := range s.appChecks(ctx) {
		add(c)
	}
	for _, c := range s.appSiteChecks(ctx) {
		add(c)
	}
	for _, c := range s.phpAppChecks(ctx) {
		add(c)
	}
	for _, c := range s.runtimeChecks(ctx) {
		add(c)
	}
	for _, c := range s.balancerChecks() {
		add(c)
	}
	for _, c := range s.offsiteChecks() {
		add(c)
	}
	if st, err := s.securityStatus(ctx); err == nil {
		for _, c := range securityChecks(st) {
			add(c)
		}
	}
	if si.Packages["cloudflared"] {
		if tu, err := s.tunnelStatus(ctx); err == nil && tu.Configured {
			if tu.Connected {
				add(Check{ID: "tunnel", Level: "ok", Title: "Cloudflare Tunnel connected"})
			} else {
				add(Check{ID: "tunnel", Level: "warn", Title: "The Cloudflare Tunnel isn't connected",
					Detail: "Sites served through it can't be reached.",
					Fix:    "Open Remote access to see why. Check that the tunnel still exists in Cloudflare and the token is right."})
			}
		}
	}
	var setupDone bool
	var sites []*store.Site
	var plans map[string]*store.BackupPlan
	var noTOTP []string
	s.store.View(func(st *store.State) {
		setupDone = st.Settings.SetupDone
		plans = map[string]*store.BackupPlan{}
		for _, x := range st.LiveSites() {
			c := *x
			sites = append(sites, &c)
			if pl := st.PlanFor(x.ID); pl != nil {
				pc := *pl
				plans[x.ID] = &pc
			}
		}
		for _, u := range st.Users {
			if (u.Role == store.RoleOwner || u.Role == store.RoleAdmin) && !u.TOTPEnabled && !u.Disabled {
				noTOTP = append(noTOTP, u.Username)
			}
		}
	})
	if setupDone {
		if fw, err := s.call(ctx, nil, "firewall.status", nil); err == nil {
			var st struct {
				Active bool                 `json:"active"`
				Other  helper.OtherFirewall `json:"other"`
			}
			json.Unmarshal(fw.Result, &st)
			if !st.Active {
				add(Check{ID: "firewall", Level: "bad", Title: "The firewall isn't active",
					Fix: "Open Firewall and save the rules again."})
			} else {
				add(Check{ID: "firewall", Level: "ok", Title: "Firewall is on"})
			}
			if st.Other.UFW {
				add(Check{ID: "ufw", Level: "warn", Title: "UFW is also turned on",
					Detail: "Two firewalls at once can block ports you opened here.",
					Fix:    "Run `sudo ufw disable` on the server. Project OWN's firewall already blocks everything you haven't opened."})
			}
			if st.Other.CatchAll {
				add(Check{ID: "other-firewall", Level: "warn", Title: "Another firewall on this server rejects most traffic",
					Detail: "Your sites may be unreachable even though the ports are open here.",
					Fix:    "Open Firewall and click Save and apply: Project OWN then takes over from that rule (it keeps a backup)."})
			}
		}
	}
	if s.cfg.Desktop {
		noTOTP = nil // only this PC can reach the panel
	}
	for _, u := range noTOTP {
		add(Check{ID: "totp-" + u, Level: "bad", Title: u + " has no two-factor sign-in",
			Fix: "Owners and admins must turn on two-factor sign-in; they're asked to at their next sign-in."})
	}
	// Email: without its MX record a domain gets no mail, and without DKIM
	// its mail tends to land in spam.
	var mailDoms []store.MailDomain
	s.store.View(func(st *store.State) {
		for _, d := range st.MailDomains {
			mailDoms = append(mailDoms, *d)
		}
	})
	for _, d := range mailDoms {
		lctx, lcancel := context.WithTimeout(ctx, 10*time.Second)
		checks := mailDNS(lctx, &d)
		lcancel()
		for _, c := range checks {
			if c.Status == "ok" {
				continue
			}
			switch {
			case c.Type == "MX":
				add(Check{ID: "mail-mx-" + d.Domain, Level: "bad", Title: "Mail for " + d.Domain + " doesn't come here",
					Detail: "Its MX record is missing or points elsewhere.", Fix: "Add the DNS records shown on the Email page."})
			case strings.HasPrefix(c.Value, "v=DKIM1"):
				add(Check{ID: "mail-dkim-" + d.Domain, Level: "warn", Title: "Mail from " + d.Domain + " isn't signed in DNS",
					Detail: "Its DKIM record is missing or old, so other servers may treat its mail as spam.", Fix: "Add the DNS records shown on the Email page."})
			}
		}
	}
	serverIPs := map[string]bool{}
	for _, ip := range si.IPs {
		serverIPs[ip] = true
	}
	resolver := &net.Resolver{}
	var waiting []string // sites whose domain doesn't point anywhere yet
	for _, site := range sites {
		local := isLocalOnly(site.Domain) // NAME.localhost: only on this computer, no DNS
		var addrs []string
		var err error
		if !local {
			lctx, lcancel := context.WithTimeout(ctx, 5*time.Second)
			addrs, err = resolver.LookupHost(lctx, site.Domain)
			lcancel()
		}
		pointsHere := false
		switch {
		case local:
		case err != nil || len(addrs) == 0:
			waiting = append(waiting, site.Domain)
		default:
			for _, a := range addrs {
				if serverIPs[a] {
					pointsHere = true
				}
			}
			if !pointsHere {
				add(Check{ID: "dns-" + site.ID, Level: "warn", Title: site.Domain + " points to another address",
					Detail: "It points to " + addrs[0] + ".",
					Fix:    "If you use a proxy, a tunnel or your router forwards to this server, that's fine. Otherwise update the A record."})
			}
		}
		// A free certificate needs the domain to point here first, so it's
		// only worth mentioning once DNS is right.
		if site.SSL == "selfsigned" && pointsHere {
			add(Check{ID: "ssl-" + site.ID, Level: "warn", Title: site.Domain + " is ready for a free certificate",
				Detail: "Until then, browsers show a warning.",
				Fix:    "Open the site and click Get a free certificate."})
		}
		if pl := plans[site.ID]; pl != nil && pl.Schedule != "off" {
			iv := interval(pl.Schedule)
			switch {
			case pl.LastErr != "":
				add(Check{ID: "backup-" + site.ID, Level: "bad", Title: "The last backup of " + site.Domain + " failed", Detail: pl.LastErr,
					Fix: "Open the site's Backups and run one now to see the error."})
			case pl.LastOK == nil && time.Since(site.CreatedAt) > 2*iv:
				add(Check{ID: "backup-" + site.ID, Level: "bad", Title: site.Domain + " has never been backed up",
					Fix: "Install \"Backups (restic)\" from Packages, then run a backup."})
			case pl.LastOK != nil && time.Since(*pl.LastOK) > 2*iv:
				add(Check{ID: "backup-" + site.ID, Level: "bad", Title: "Backups of " + site.Domain + " stopped running",
					Detail: "Last good backup: " + pl.LastOK.Format("2 Jan 2006 15:04"), Fix: "Open the site's Backups and run one now."})
			}
		}
	}
	for _, c := range s.siteHealthChecks(ctx, sites) {
		add(c)
	}
	for _, c := range s.limitChecks(sites) {
		add(c)
	}
	if c := s.dockerCheck(ctx); c != nil {
		add(*c)
	}
	switch len(waiting) {
	case 0:
	case 1:
		add(Check{ID: "dns-waiting", Level: "warn", Title: waiting[0] + " doesn't point at this server yet",
			Fix: "At your domain's DNS, add an A record for " + waiting[0] + " with this server's public IP address. It can then get a free certificate."})
	default:
		add(Check{ID: "dns-waiting", Level: "warn", Title: fmt.Sprintf("%d sites don't point at this server yet", len(waiting)),
			Detail: strings.Join(waiting, ", "),
			Fix:    "At each domain's DNS, add an A record with this server's public IP address. Each can then get a free certificate."})
	}
	return out
}

// siteHealthChecks asks each site for its home page, as a visitor would
// (through the web server, on this server), and looks at its certificate:
// a site that doesn't answer or answers with a server error, and a free
// certificate close to running out (its renewal is failing), are problems.
func (s *Server) siteHealthChecks(ctx context.Context, sites []*store.Site) []Check {
	var mu sync.Mutex
	var out []Check
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, site := range sites {
		if site.SSL == "letsencrypt" && site.CertUntil != nil && time.Until(*site.CertUntil) < 14*24*time.Hour {
			days := int(time.Until(*site.CertUntil).Hours() / 24)
			c := Check{ID: "cert-" + site.ID, Level: "bad", Title: fmt.Sprintf("%s's certificate runs out in %d days", site.Domain, max(days, 0)),
				Detail: site.CertErr, Fix: "It renews by itself 30 days ahead, so renewing is failing: open the site and click Renew to see why (usually its DNS no longer points here)."}
			if days < 0 {
				c.Title = site.Domain + "'s certificate has run out"
			}
			out = append(out, c)
		}
		// a worker has no website, and a balancer has its own checks
		if site.Worker || site.Kind == "balancer" {
			continue
		}
		wg.Add(1)
		go func(site *store.Site) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			status, err := probeSite(ctx, site.Domain)
			if err == nil && status < 500 {
				s.siteUp.Store(site.ID, true)
				return
			}
			// only a site that has answered since the panel started is down: a
			// new one, or an app not deployed yet, hasn't been up to go down
			if _, ok := s.siteUp.Load(site.ID); !ok {
				return
			}
			var c *Check
			switch {
			case err != nil:
				c = &Check{ID: "down-" + site.ID, Level: "bad", Title: site.Domain + " doesn't answer", Detail: err.Error(),
					Fix: "Open Doctor's services and the site's logs: the web server, or the site's app, may have stopped."}
			case status >= 500:
				c = &Check{ID: "down-" + site.ID, Level: "bad", Title: fmt.Sprintf("%s answers with an error (%d)", site.Domain, status),
					Fix: "Open the site's logs: PHP errors and the app's own output say why."}
			}
			if c != nil {
				mu.Lock()
				out = append(out, *c)
				mu.Unlock()
			}
		}(site)
	}
	wg.Wait()
	return out
}

// probeSite asks a site on this server for its home page, as a visitor
// would, and returns the status (redirects aren't followed: they answer).
func probeSite(ctx context.Context, domain string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1/", nil)
	if err != nil {
		return 0, err
	}
	req.Host = domain
	req.Header.Set("User-Agent", "Project-OWN-Doctor")
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("no answer from the web server in 20 seconds")
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	return resp.StatusCode, nil
}
