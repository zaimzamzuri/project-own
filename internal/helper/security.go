package helper

// Security tools. fail2ban watches for password guessing (SSH, the panel's
// sign-in, WordPress and webmail logins, mail passwords) and bans the
// address for a while.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/apps"
	"github.com/projectownhq/own/internal/sysx"
)

const (
	f2bJail          = "/etc/fail2ban/jail.d/own.conf"
	f2bPanelFilter   = "/etc/fail2ban/filter.d/own-panel.conf"
	f2bWPFilter      = "/etc/fail2ban/filter.d/own-wordpress.conf"
	f2bMailSend      = "/etc/fail2ban/filter.d/own-mail-send.conf"
	f2bMailRead      = "/etc/fail2ban/filter.d/own-mail-read.conf"
	f2bPlaceholder   = "/var/log/own-web-placeholder.log" // keeps the web jail valid before any site exists
	siteAccessLogDir = "/srv/own/sites"
)

// Jail is one fail2ban watch and the addresses it has banned now.
type Jail struct {
	Name   string   `json:"name"`
	Banned []string `json:"banned"`
	Total  int      `json:"total"` // bans since fail2ban started
}

// SecurityStatus is what the Security page shows.
type SecurityStatus struct {
	Fail2ban bool   `json:"fail2ban"` // installed
	Running  bool   `json:"running"`
	Jails    []Jail `json:"jails"`

	Lynis bool   `json:"lynis"` // installed
	Audit *Audit `json:"audit,omitempty"`

	ClamAV        bool         `json:"clamav"`      // installed
	Definitions   bool         `json:"definitions"` // downloaded
	DefinitionsAt time.Time    `json:"definitionsAt,omitempty"`
	Scan          *MalwareScan `json:"scan,omitempty"`
}

func init() {
	register("security.status", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return securityStatus(ctx), nil
	})
	register("security.configure", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			PanelPort int `json:"panelPort"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, configureFail2ban(ctx, a.PanelPort, log)
	})
	register("security.unban", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			IP string `json:"ip"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		ip := net.ParseIP(strings.TrimSpace(a.IP))
		if ip == nil {
			return nil, errors.New("that isn't an IP address")
		}
		r, err := sysx.Run(ctx, 30*time.Second, nil, "fail2ban-client", "unban", ip.String())
		if err != nil {
			return nil, fmt.Errorf("couldn't unban %s: %s", ip, sysx.Tail(r.Output, 2))
		}
		log.Printf("Unbanned %s", ip)
		return nil, nil
	})
}

func haveFail2ban() bool {
	_, err := exec.LookPath("fail2ban-client")
	return err == nil
}

// F2BJailConf builds fail2ban's settings for Project OWN (exported for tests).
// withMail adds jails for password guessing on email (sending and IMAP).
func F2BJailConf(panelPort int, ssh []int, webLogs []string, withMail bool) string {
	var sshList []string
	for _, p := range ssh {
		sshList = append(sshList, strconv.Itoa(p))
	}
	logs := append([]string{f2bPlaceholder}, webLogs...)
	return `# Written by Project OWN. Don't edit: the panel rewrites this file.
[DEFAULT]
banaction = nftables-multiport
banaction_allports = nftables-allports
# An hour for a first ban, longer each time the same address comes back.
bantime = 1h
bantime.increment = true
bantime.maxtime = 1w
findtime = 10m
maxretry = 5
# The server itself, your own devices on Tailscale and the webmail app
# (wrong passwords typed into it are caught in the web server's log, which
# names the person typing them) are never banned.
ignoreip = 127.0.0.1/8 ::1 100.64.0.0/10 fd7a:115c:a1e0::/48 ` + apps.WebmailNet + `

[sshd]
enabled = true
backend = systemd
port = ` + strings.Join(sshList, ",") + `

[own-panel]
enabled = true
backend = systemd
filter = own-panel
port = ` + strconv.Itoa(panelPort) + `
maxretry = 10

[own-wordpress]
enabled = true
# reads log files; some systems default every jail to the journal
backend = auto
filter = own-wordpress
port = http,https
maxretry = 10
logpath = ` + strings.Join(logs, "\n          ") + `
` + mailJails(withMail)
}

// The mail jails use filters of their own: fail2ban's dovecot filter doesn't
// know Dovecot 2.4's wording ("Login aborted"), and Postfix logs under
// postfix.service on some systems and postfix@-.service on others.
func mailJails(on bool) string {
	if !on {
		return ""
	}
	return `
[own-mail-send]
enabled = true
backend = systemd
filter = own-mail-send
port = smtp,465,submission

[own-mail-read]
enabled = true
backend = systemd
filter = own-mail-read
port = imaps
`
}

// Wrong passwords when sending mail (SMTP AUTH on 465 and 587).
const f2bMailSendFilterConf = `# Written by Project OWN: password guessing on sending mail.
[INCLUDES]
before = common.conf

[Definition]
_daemon = postfix(-\w+)?/[^/\[:\s]+(?:/smtp[ds])?
failregex = ^%(__prefix_line)swarning: [^\[]*\[<HOST>\](?::\d+)?: SASL (?:LOGIN|PLAIN|(?:CRAM|DIGEST)-MD5) authentication failed
journalmatch = _COMM=smtpd
`

// Wrong passwords when reading mail (IMAP), in Dovecot 2.3's words
// ("Disconnected (auth failed ...") and 2.4's ("Login aborted: ...").
const f2bMailReadFilterConf = `# Written by Project OWN: password guessing on reading mail.
[INCLUDES]
before = common.conf

[Definition]
_daemon = dovecot
failregex = ^%(__prefix_line)s\w+-login: .*\bauth failed\b.*\brip=<HOST>,
journalmatch = _SYSTEMD_UNIT=dovecot.service
`

// fail2ban turns journal entries into syslog-style lines ("host own[123]:
// message"), so the pattern starts with its standard prefix.
const f2bPanelFilterConf = `# Written by Project OWN: failed sign-ins to the panel.
[INCLUDES]
before = common.conf

[Definition]
_daemon = own
failregex = ^%(__prefix_line)sfailed sign-in from <HOST> for user
journalmatch = _SYSTEMD_UNIT=own-panel.service
`

// fail2ban cuts the date out of each line before matching, so the pattern
// skips over that part with ".*".
// Roundcube answers a failed sign-in, and only that, with 401.
const f2bWPFilterConf = `# Written by Project OWN: password guessing on WordPress sites and webmail.
[Definition]
failregex = ^<HOST> -.*"POST /(?:wp-login\.php|xmlrpc\.php)
            ^<HOST> -.*"POST /[^"]*[?&]_task=login[^"]*" 401\s
`

func siteAccessLogs() []string {
	logs, _ := filepath.Glob(filepath.Join(siteAccessLogDir, "*", "logs", "access.log"))
	sort.Strings(logs)
	return logs
}

func configureFail2ban(ctx context.Context, panelPort int, log *logBuf) error {
	if !haveFail2ban() {
		return nil // not installed: nothing to do
	}
	if panelPort < 1 || panelPort > 65535 {
		return errors.New("bad panel port")
	}
	if _, err := os.Stat(f2bPlaceholder); err != nil {
		os.WriteFile(f2bPlaceholder, nil, 0o640)
	}
	files := map[string]string{
		f2bPanelFilter: f2bPanelFilterConf,
		f2bWPFilter:    f2bWPFilterConf,
		f2bMailSend:    f2bMailSendFilterConf,
		f2bMailRead:    f2bMailReadFilterConf,
		f2bJail:        F2BJailConf(panelPort, sshPorts(), siteAccessLogs(), haveMail()),
	}
	changed := false
	for path, text := range files {
		if b, err := os.ReadFile(path); err == nil && string(b) == text {
			continue
		}
		if err := writeFileAtomic(path, []byte(text), 0o644); err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	if r, err := sysx.Run(ctx, 30*time.Second, nil, "fail2ban-client", "-t"); err != nil {
		return fmt.Errorf("fail2ban refused the settings: %s", sysx.Tail(r.Output, 3))
	}
	sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", "fail2ban")
	if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "restart", "fail2ban"); err != nil {
		return fmt.Errorf("fail2ban didn't restart: %s", sysx.Tail(r.Output, 3))
	}
	log.Printf("fail2ban is watching SSH, the panel's sign-in and %s", count(len(siteAccessLogs()), "site", "sites"))
	return nil
}

func securityStatus(ctx context.Context) SecurityStatus {
	st := SecurityStatus{Fail2ban: haveFail2ban(), Jails: []Jail{}, Lynis: haveLynis(), ClamAV: haveClamAV()}
	if st.Lynis {
		st.Audit = lastAudit()
	}
	if st.ClamAV {
		st.Scan = lastMalwareScan()
		st.Definitions = haveDefinitions()
		if t := definitionsUpdated(); !t.IsZero() {
			st.DefinitionsAt = t.UTC()
		}
	}
	if !st.Fail2ban {
		return st
	}
	r, _ := sysx.Run(ctx, 10*time.Second, nil, "systemctl", "is-active", "fail2ban")
	st.Running = strings.TrimSpace(r.Output) == "active"
	if !st.Running {
		return st
	}
	for _, name := range []string{"sshd", "own-panel", "own-wordpress", "own-mail-send", "own-mail-read"} {
		r, err := sysx.Run(ctx, 10*time.Second, nil, "fail2ban-client", "status", name)
		if err != nil {
			continue
		}
		st.Jails = append(st.Jails, parseJailStatus(name, r.Output))
	}
	return st
}

// parseJailStatus reads `fail2ban-client status JAIL`.
func parseJailStatus(name, out string) Jail {
	j := Jail{Name: name, Banned: []string{}}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.Trim(k, " |`-\t")
		v = strings.TrimSpace(v)
		switch k {
		case "Total banned":
			j.Total, _ = strconv.Atoi(v)
		case "Banned IP list":
			for _, ip := range strings.Fields(v) {
				if net.ParseIP(ip) != nil {
					j.Banned = append(j.Banned, ip)
				}
			}
		}
	}
	return j
}
