package helper

// Sending the server's logs to a log server (syslog), as offices and
// government IT keep them in one place. Everything writes to the system
// journal (every service, the panel's activity log, SSH sign-ins); journald
// hands each line to rsyslog's syslog socket (ForwardToSyslog, turned on
// here), and rsyslog forwards it over UDP, TCP or TLS, once, with a
// disk-backed queue keeping lines while the log server is away.

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

const (
	syslogConfFile = "/etc/rsyslog.d/90-own-forward.conf"
	// in rsyslog's own folder: on Ubuntu, AppArmor lets rsyslog read files
	// there (and public CAs), not in /etc/own; only *.conf are its settings
	syslogCAFile = "/etc/rsyslog.d/own-syslog-ca.pem"
	journaldConf   = "/etc/systemd/journald.conf.d/90-own-syslog.conf"
	publicCAs      = "/etc/ssl/certs/ca-certificates.crt"
)

// SyslogConfig is where the server's logs go.
type SyslogConfig struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`     // udp, tcp or tls
	What     string `json:"what"`         // all, or security: sign-ins, the activity log, the firewall's bans
	CA       string `json:"ca,omitempty"` // tls: the log server's own CA (PEM), when not a public one
}

func (c *SyslogConfig) Check() error {
	c.Host = strings.TrimSpace(strings.ToLower(c.Host))
	if net.ParseIP(c.Host) == nil && validate.Domain(c.Host) != nil && c.Host != "localhost" {
		return errors.New("that isn't a host name or IP address")
	}
	switch c.Protocol {
	case "udp", "tcp":
		if c.Port == 0 {
			c.Port = 514
		}
	case "tls":
		if c.Port == 0 {
			c.Port = 6514
		}
	default:
		return errors.New("choose UDP, TCP or TLS")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("the port must be from 1 to 65535")
	}
	if c.What == "" {
		c.What = "all"
	}
	if c.What != "all" && c.What != "security" {
		return errors.New("send all the logs, or only security")
	}
	c.CA = strings.TrimSpace(c.CA)
	if c.CA != "" {
		if c.Protocol != "tls" {
			return errors.New("a CA certificate is only for TLS")
		}
		rest, n := []byte(c.CA), 0
		for {
			var b *pem.Block
			b, rest = pem.Decode(rest)
			if b == nil {
				break
			}
			if b.Type != "CERTIFICATE" {
				return errors.New("the CA must be certificates only (BEGIN CERTIFICATE)")
			}
			if _, err := x509.ParseCertificate(b.Bytes); err != nil {
				return fmt.Errorf("that CA certificate can't be read: %v", err)
			}
			n++
		}
		if n == 0 || strings.TrimSpace(string(rest)) != "" {
			return errors.New("paste the CA certificate as it is, from BEGIN CERTIFICATE to END CERTIFICATE")
		}
	}
	return nil
}

// securityFilter picks sign-ins (SSH, the panel's activity log), sudo, and
// fail2ban's bans.
const securityFilter = `$syslogfacility-text == "auth" or $syslogfacility-text == "authpriv" or $programname == "own" or $programname == "sshd" or $programname == "sudo" or $programname startswith "fail2ban"`

// rsyslogConf is rsyslog's settings for c.
func (c SyslogConfig) rsyslogConf() string {
	var b strings.Builder
	b.WriteString("# Written by Project OWN: the server's logs, sent to a log server. Change it from the panel.\n")
	action := fmt.Sprintf(`action(type="omfwd" target="%s" port="%d" protocol="%s" template="RSYSLOG_SyslogProtocol23Format"
      queue.type="LinkedList" queue.filename="own-forward" queue.maxDiskSpace="200m" queue.saveOnShutdown="on"
      action.resumeRetryCount="-1"`, c.Host, c.Port, map[string]string{"udp": "udp", "tcp": "tcp", "tls": "tcp"}[c.Protocol])
	if c.Protocol == "tls" {
		ca := publicCAs
		if c.CA != "" {
			ca = syslogCAFile
		}
		action += fmt.Sprintf(`
      StreamDriver="gtls" StreamDriverMode="1" StreamDriverAuthMode="x509/name" StreamDriverPermittedPeers="%s"
      StreamDriver.CAFile="%s"`, c.Host, ca)
	}
	action += ")"
	body := action
	if c.What == "security" {
		body = "if (" + securityFilter + ") then {\n    " + action + "\n  }"
	}
	b.WriteString(body + "\n")
	return b.String()
}

// journaldForward has journald hand every line to rsyslog's socket.
const journaldForward = "# Written by Project OWN: every line goes to rsyslog too, for the log server.\n[Journal]\nForwardToSyslog=yes\n"

// forwardJournal turns journald's forwarding on or off, and restarts it
// when that changed.
func forwardJournal(ctx context.Context, on bool) {
	cur, _ := os.ReadFile(journaldConf)
	if (string(cur) == journaldForward) == on {
		return
	}
	if on {
		os.MkdirAll(filepath.Dir(journaldConf), 0o755)
		writeFileAtomic(journaldConf, []byte(journaldForward), 0o644)
	} else {
		os.Remove(journaldConf)
	}
	sysx.Run(ctx, time.Minute, nil, "systemctl", "restart", "systemd-journald")
}

func syslogApply(ctx context.Context, c *SyslogConfig, log *logBuf) error {
	if c == nil { // off
		if _, err := os.Stat(syslogConfFile); err != nil {
			return nil
		}
		os.Remove(syslogConfFile)
		os.Remove(syslogCAFile)
		forwardJournal(ctx, false)
		sysx.Run(ctx, time.Minute, nil, "systemctl", "restart", "rsyslog")
		log.Printf("Logs are no longer sent to a log server")
		return nil
	}
	if err := c.Check(); err != nil {
		return err
	}
	need := []string{}
	if _, err := exec.LookPath("rsyslogd"); err != nil {
		need = append(need, "rsyslog")
	}
	if c.Protocol == "tls" && !fileExists("/usr/lib/x86_64-linux-gnu/rsyslog/lmnsd_gtls.so") && !fileExists("/usr/lib/aarch64-linux-gnu/rsyslog/lmnsd_gtls.so") {
		need = append(need, "rsyslog-gnutls")
	}
	if len(need) > 0 {
		log.Printf("Installing %s", strings.Join(need, " and "))
		args := append([]string{"install", "-y", "-q", "--no-install-recommends"}, need...)
		if r, err := aptGet(ctx, 10*time.Minute, log, args...); err != nil {
			return fmt.Errorf("couldn't install rsyslog: %s", sysx.Tail(r.Output, 3))
		}
	}
	if c.CA != "" {
		if err := writeFileAtomic(syslogCAFile, []byte(c.CA+"\n"), 0o644); err != nil {
			return err
		}
	}
	old, oldErr := os.ReadFile(syslogConfFile)
	if err := writeFileAtomic(syslogConfFile, []byte(c.rsyslogConf()), 0o644); err != nil {
		return err
	}
	if r, err := sysx.Run(ctx, time.Minute, nil, "rsyslogd", "-N1"); err != nil {
		if oldErr == nil { // put the working settings back
			writeFileAtomic(syslogConfFile, old, 0o644)
		} else {
			os.Remove(syslogConfFile)
		}
		return fmt.Errorf("rsyslog refused the settings: %s", sysx.Tail(r.Output, 3))
	}
	forwardJournal(ctx, true)
	sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", "rsyslog")
	if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "restart", "rsyslog"); err != nil {
		return fmt.Errorf("rsyslog didn't start: %s", sysx.Tail(r.Output, 3))
	}
	log.Printf("Logs go to %s:%d over %s", c.Host, c.Port, strings.ToUpper(c.Protocol))
	return nil
}

func init() {
	register("syslog.apply", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Config *SyslogConfig `json:"config"` // nil: off
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, syslogApply(ctx, a.Config, log)
	})
	register("syslog.test", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		// a line to look for at the log server, through the journal like the rest
		line := "Project OWN: a test line, sent " + time.Now().UTC().Format(time.RFC3339)
		if r, err := sysx.Run(ctx, 30*time.Second, nil, "logger", "-t", "own", "-p", "authpriv.notice", line); err != nil {
			return nil, fmt.Errorf("couldn't write the test line: %s", sysx.Tail(r.Output, 2))
		}
		r, _ := sysx.Run(ctx, 30*time.Second, nil, "systemctl", "is-active", "rsyslog")
		return map[string]any{"line": line, "running": strings.TrimSpace(r.Output) == "active"}, nil
	})
}
