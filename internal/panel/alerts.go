package panel

// Alerts: Doctor's check-up, every five minutes, and a message when it
// finds a problem (seen twice in a row, so a blip doesn't wake anyone) and
// again when the problem is gone. One message per check-up, to every
// channel: email (through an SMTP server, or this server's own email), or a
// Discord, Slack, Telegram, ntfy or plain JSON webhook. Webhooks go only to
// public HTTPS addresses, never inside the server or its network.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/store"
)

const (
	alertEvery   = 5 * time.Minute
	alertAfter   = 2 // check-ups in a row that see a problem before it's sent
	alertLogKeep = 50
)

var (
	telegramTokenRe = regexp.MustCompile(`^[0-9]{5,15}:[A-Za-z0-9_-]{30,64}$`)
	telegramChatRe  = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{5,32})$`)
	alertKinds      = map[string]string{"email": "Email", "discord": "Discord", "slack": "Slack", "telegram": "Telegram", "ntfy": "ntfy", "webhook": "Webhook"}
)

// alertWatch remembers when alerts last looked, and keeps two check-ups
// from running at once.
type alertWatch struct {
	mu   sync.Mutex
	last time.Time
	// allowPrivate lets webhooks reach private addresses: tests only.
	allowPrivate bool
}

// watchAlerts runs from the scheduler every minute and checks every five.
func (s *Server) watchAlerts(ctx context.Context) {
	s.alerts.mu.Lock()
	if time.Since(s.alerts.last) < alertEvery {
		s.alerts.mu.Unlock()
		return
	}
	s.alerts.last = time.Now()
	s.alerts.mu.Unlock()
	on := false
	s.store.View(func(st *store.State) { on = st.Alerts != nil && len(st.Alerts.Channels) > 0 })
	if on {
		s.checkAlerts(ctx)
	}
}

// alertWorthy says whether a Doctor finding is worth an alert: problems
// always, and an update undone; other warnings when asked for (but not an
// update being out, of Project OWN or an app, or sites waiting for their
// DNS, which aren't something going wrong).
func alertWorthy(c Check, warnings bool) bool {
	switch {
	case c.Level == "bad", c.ID == "update-undone":
		return true
	case c.Level == "warn" && warnings:
		return c.ID != "update" && c.ID != "apps-update" && !strings.HasPrefix(c.ID, "phpapp-") && c.ID != "dns-waiting" && !strings.HasPrefix(c.ID, "ssl-") && !strings.HasPrefix(c.ID, "dns-")
	}
	return false
}

// checkAlerts runs Doctor and sends what's new: problems seen alertAfter
// times in a row, and problems gone for as long.
func (s *Server) checkAlerts(ctx context.Context) (problems, fixed []store.AlertState, err error) {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	checks := s.runDoctor(cctx)
	cancel()
	now := time.Now().UTC()
	warnings := false
	s.store.View(func(st *store.State) {
		if st.Alerts != nil {
			warnings = st.Alerts.Warnings
		}
	})
	seen := map[string]Check{}
	for _, c := range checks {
		if alertWorthy(c, warnings) {
			seen[c.ID] = c
		}
	}
	var newIDs, goneIDs []string
	s.store.Update(func(st *store.State) error {
		if st.Alerts == nil {
			return nil
		}
		if st.Alerts.State == nil {
			st.Alerts.State = map[string]*store.AlertState{}
		}
		for id, c := range seen {
			a := st.Alerts.State[id]
			if a == nil {
				a = &store.AlertState{Since: now}
				st.Alerts.State[id] = a
			}
			a.Title, a.Detail, a.Fix, a.Level = c.Title, c.Detail, c.Fix, c.Level
			a.Bad++
			a.Good = 0
			if !a.Notified && a.Bad >= alertAfter {
				newIDs = append(newIDs, id)
				problems = append(problems, *a)
			}
		}
		for id, a := range st.Alerts.State {
			if _, ok := seen[id]; ok {
				continue
			}
			a.Good++
			if a.Good >= alertAfter || !a.Notified {
				if a.Notified {
					goneIDs = append(goneIDs, id)
					fixed = append(fixed, *a)
				} else {
					delete(st.Alerts.State, id) // a blip, never sent
				}
			}
		}
		return nil
	})
	if len(problems) == 0 && len(fixed) == 0 {
		return nil, nil, nil
	}
	sort.Slice(problems, func(i, j int) bool { return problems[i].Title < problems[j].Title })
	sort.Slice(fixed, func(i, j int) bool { return fixed[i].Title < fixed[j].Title })
	sent, failed := s.sendAlerts(ctx, problems, fixed, false)
	s.store.Update(func(st *store.State) error {
		if st.Alerts == nil {
			return nil
		}
		// sent somewhere: done; sent nowhere: tried again at the next check-up
		if sent > 0 {
			for _, id := range newIDs {
				if a := st.Alerts.State[id]; a != nil {
					a.Notified = true
				}
			}
			for _, id := range goneIDs {
				delete(st.Alerts.State, id)
			}
		}
		return nil
	})
	if sent == 0 && failed > 0 {
		err = errors.New("no channel took the alert")
	}
	return problems, fixed, err
}

// sendAlerts sends one message to every channel and logs it.
func (s *Server) sendAlerts(ctx context.Context, problems, fixed []store.AlertState, test bool) (sent, failed int) {
	var chans []store.AlertChannel
	var smtpCfg *store.AlertSMTP
	server := ""
	s.store.View(func(st *store.State) {
		server = st.Settings.ServerName
		if st.Alerts != nil {
			for _, c := range st.Alerts.Channels {
				chans = append(chans, *c)
			}
			if st.Alerts.SMTP != nil {
				c := *st.Alerts.SMTP
				smtpCfg = &c
			}
		}
	})
	if server == "" {
		server = "this server"
	}
	subject, text := alertMessage(server, s.panelURL(), problems, fixed, test)
	results := map[string]error{}
	for _, ch := range chans {
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := s.sendAlert(sctx, ch, smtpCfg, subject, text, problems, fixed, test)
		cancel()
		results[ch.ID] = err
		if err != nil {
			failed++
		} else {
			sent++
		}
	}
	ev := store.AlertEvent{At: time.Now().UTC(), Test: test, Sent: sent, Failed: failed}
	for _, p := range problems {
		ev.Problems = append(ev.Problems, p.Title)
	}
	for _, f := range fixed {
		ev.Fixed = append(ev.Fixed, f.Title)
	}
	s.store.Update(func(st *store.State) error {
		if st.Alerts == nil {
			return nil
		}
		now := time.Now().UTC()
		for _, c := range st.Alerts.Channels {
			if err, ok := results[c.ID]; ok {
				if err != nil {
					c.LastErr = err.Error()
				} else {
					c.LastOK, c.LastErr = &now, ""
				}
			}
		}
		st.Alerts.Log = append([]store.AlertEvent{ev}, st.Alerts.Log...)
		if len(st.Alerts.Log) > alertLogKeep {
			st.Alerts.Log = st.Alerts.Log[:alertLogKeep]
		}
		return nil
	})
	if !test {
		detail := strings.Join(append(append([]string{}, ev.Problems...), ev.Fixed...), "; ")
		s.audit.Add(store.Entry{Actor: "system", Via: "alerts", Action: "alerts.sent", Target: fmt.Sprintf("%d problems, %d fixed", len(problems), len(fixed)),
			OK: sent > 0, Detail: detail})
	}
	return sent, failed
}

// alertMessage is the alert in plain words: a subject, and the text.
func alertMessage(server, panel string, problems, fixed []store.AlertState, test bool) (string, string) {
	var b strings.Builder
	var subject string
	switch {
	case test:
		subject = "Project OWN on " + server + ": a test alert"
		b.WriteString("This is a test from Project OWN (Open Web Node) on " + server + ". Alerts reach you here.\n")
	case len(problems) > 0:
		subject = fmt.Sprintf("Project OWN on %s: %s", server, plural(len(problems), "problem", "problems"))
		if len(problems) == 1 {
			subject = "Project OWN on " + server + ": " + problems[0].Title
		}
	default:
		subject = fmt.Sprintf("Project OWN on %s: %s fixed", server, plural(len(fixed), "problem", "problems"))
		if len(fixed) == 1 {
			subject = "Project OWN on " + server + ", fixed: " + fixed[0].Title
		}
	}
	for _, p := range problems {
		b.WriteString("\nProblem: " + p.Title + "\n")
		if p.Detail != "" {
			b.WriteString("  " + p.Detail + "\n")
		}
		if p.Fix != "" {
			b.WriteString("  What to do: " + p.Fix + "\n")
		}
		b.WriteString("  Since " + p.Since.Format("2 Jan 15:04 MST") + "\n")
	}
	for _, f := range fixed {
		b.WriteString("\nFixed: " + f.Title + "\n")
	}
	if panel != "" {
		b.WriteString("\nDoctor: " + panel + "/#/doctor\n")
	}
	return subject, b.String()
}

// panelURL is the panel's address as people reach it, when the server has
// a name; "" when it hasn't.
func (s *Server) panelURL() string {
	name := ""
	s.store.View(func(st *store.State) { name = st.Settings.ServerName })
	if name == "" || s.cfg.Desktop {
		return ""
	}
	return "https://" + name + ":" + strconv.Itoa(s.panelPort())
}

// sendAlert sends one message to one channel.
func (s *Server) sendAlert(ctx context.Context, ch store.AlertChannel, smtpCfg *store.AlertSMTP, subject, text string, problems, fixed []store.AlertState, test bool) error {
	switch ch.Kind {
	case "email":
		return s.sendAlertEmail(ctx, smtpCfg, ch.Target, subject, text)
	case "discord":
		msg := subject + "\n" + text
		if len(msg) > 1900 {
			msg = msg[:1900] + "…"
		}
		return s.postJSON(ctx, ch.Target, map[string]any{"content": msg, "allowed_mentions": map[string]any{"parse": []string{}}}, nil)
	case "slack":
		return s.postJSON(ctx, ch.Target, map[string]string{"text": "*" + subject + "*\n" + text}, nil)
	case "telegram":
		msg := subject + "\n" + text
		if len(msg) > 4000 {
			msg = msg[:4000] + "…"
		}
		return s.postJSON(ctx, "https://api.telegram.org/bot"+ch.Target+"/sendMessage",
			map[string]any{"chat_id": ch.ChatID, "text": msg, "disable_web_page_preview": true}, nil)
	case "ntfy":
		tags, prio := "white_check_mark", "default"
		if len(problems) > 0 {
			tags, prio = "warning", "high"
		}
		return s.post(ctx, ch.Target, "text/plain; charset=utf-8", []byte(text),
			map[string]string{"Title": subject, "Tags": tags, "Priority": prio})
	case "webhook":
		body := map[string]any{"subject": subject, "text": text, "test": test, "problems": problems, "fixed": fixed}
		return s.postJSON(ctx, ch.Target, body, nil)
	}
	return fmt.Errorf("unknown kind of channel %q", ch.Kind)
}

func (s *Server) postJSON(ctx context.Context, u string, body any, hdr map[string]string) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return s.post(ctx, u, "application/json", b, hdr)
}

// post sends a request to a webhook, over HTTPS to a public address only.
func (s *Server) post(ctx context.Context, u, ctype string, body []byte, hdr map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("User-Agent", "Project-OWN-alerts")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := s.alertClient().Do(req)
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %v", hostOf(u), cleanNetErr(err))
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s answered %s", hostOf(u), resp.Status)
	}
	return nil
}

// alertClient goes to public addresses only: a webhook address can't be
// used to reach the panel, the server's other services or its network.
// Each connection is checked as it's made. Behind an HTTP proxy (the
// installer's --proxy), the connection is to the proxy, which may well be
// on the private network, so the destination's own addresses are checked
// instead, before the request goes to the proxy.
func (s *Server) alertClient() *http.Client {
	allowPrivate := s.alerts.allowPrivate
	proxy := alertProxy
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil || (!allowPrivate && !publicIP(ip) && !isProxyAddress(proxy, host)) {
			return errors.New("that address is inside the server or a private network")
		}
		return nil
	}}
	return &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second,
			ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			Proxy: func(req *http.Request) (*url.URL, error) {
				p, err := proxy(req)
				if err != nil || p == nil {
					return p, err
				}
				if !allowPrivate {
					ips, err := net.DefaultResolver.LookupIPAddr(req.Context(), req.URL.Hostname())
					if err != nil {
						return nil, err
					}
					for _, a := range ips {
						if !publicIP(a.IP) {
							return nil, errors.New("that address is inside the server or a private network")
						}
					}
				}
				return p, nil
			}},
		// a redirect could lead anywhere: not followed
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// alertProxy is the HTTP proxy alerts go through, from the environment
// (HTTPS_PROXY, set by the installer's --proxy); a variable, for tests.
var alertProxy = http.ProxyFromEnvironment

// isProxyAddress says whether host (an IP address being connected to) is
// the proxy's own.
func isProxyAddress(proxy func(*http.Request) (*url.URL, error), host string) bool {
	req, _ := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	p, err := proxy(req)
	if err != nil || p == nil {
		return false
	}
	if p.Hostname() == host {
		return true
	}
	ips, _ := net.LookupIP(p.Hostname())
	for _, ip := range ips {
		if ip.String() == host {
			return true
		}
	}
	return false
}

func publicIP(ip net.IP) bool {
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() ||
		// carrier-grade NAT (Tailscale's addresses among them)
		(ip.To4() != nil && ip.To4()[0] == 100 && ip.To4()[1]&0xc0 == 64))
}

func hostOf(u string) string {
	if x, err := url.Parse(u); err == nil && x.Host != "" {
		return x.Host
	}
	return "the webhook"
}

func cleanNetErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}

// sendAlertEmail sends an alert by email: through the SMTP server given,
// or this server's own email (Postfix, on this server, for its own name).
func (s *Server) sendAlertEmail(ctx context.Context, cfg *store.AlertSMTP, to, subject, text string) error {
	host, port, user, pass, from := "127.0.0.1", 25, "", "", ""
	if cfg != nil {
		host, port, user, pass, from = cfg.Host, cfg.Port, cfg.Username, cfg.Password, cfg.From
	} else {
		if !s.sysInfo(ctx).Packages["mail"] {
			return errors.New("this server has no email of its own: install Email, or give an SMTP server for alerts")
		}
		name := ""
		s.store.View(func(st *store.State) {
			name = st.Settings.MailHost
			if name == "" {
				name = st.Settings.ServerName
			}
		})
		if name == "" {
			name = "localhost"
		}
		from = "Project OWN <alerts@" + name + ">"
	}
	fromAddr, err := mail.ParseAddress(from)
	if err != nil {
		return fmt.Errorf("the sender address isn't right: %v", err)
	}
	msg := "From: " + from + "\r\nTo: " + to + "\r\nSubject: " + mimeHeader(subject) + "\r\nDate: " + time.Now().Format(time.RFC1123Z) +
		"\r\nMessage-ID: <" + auth.RandomID() + "." + fromAddr.Address + ">\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\nAuto-Submitted: auto-generated\r\n\r\n" +
		strings.ReplaceAll(text, "\n", "\r\n")
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	d := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	tlsConf := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if cfg == nil {
		tlsConf.InsecureSkipVerify = true // this server itself, by its loopback address
	}
	if port == 465 {
		conn, err = tls.DialWithDialer(d, "tcp", addr, tlsConf)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("couldn't reach the mail server %s: %v", addr, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("the mail server %s didn't answer as one: %v", addr, err)
	}
	defer c.Close()
	if port != 465 {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsConf); err != nil {
				return fmt.Errorf("the mail server's TLS didn't work: %v", err)
			}
		} else if user != "" {
			return errors.New("the mail server doesn't offer TLS, so its password isn't sent")
		}
	}
	if user != "" {
		if err := c.Auth(smtp.PlainAuth("", user, pass, host)); err != nil {
			return fmt.Errorf("the mail server didn't accept the sign-in: %v", err)
		}
	}
	if err := c.Mail(fromAddr.Address); err != nil {
		return fmt.Errorf("the mail server refused the sender: %v", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("the mail server refused %s: %v", to, err)
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("the mail server didn't take the message: %v", err)
	}
	return c.Quit()
}

// mimeHeader encodes a header that isn't plain ASCII.
func mimeHeader(v string) string {
	for _, r := range v {
		if r > 126 {
			return "=?utf-8?b?" + base64.StdEncoding.EncodeToString([]byte(v)) + "?="
		}
	}
	return v
}

// ---- the API

// alertsView is alerts as the panel shows them: secrets kept back.
func alertsView(a *store.Alerts) map[string]any {
	out := map[string]any{"channels": []map[string]any{}, "warnings": false, "log": []store.AlertEvent{}, "open": []map[string]any{}}
	if a == nil {
		return out
	}
	var chans []map[string]any
	for _, c := range a.Channels {
		chans = append(chans, map[string]any{"id": c.ID, "kind": c.Kind, "title": alertKinds[c.Kind], "target": maskTarget(c), "lastOk": c.LastOK, "lastErr": c.LastErr})
	}
	if chans != nil {
		out["channels"] = chans
	}
	out["warnings"] = a.Warnings
	if a.SMTP != nil {
		out["smtp"] = map[string]any{"host": a.SMTP.Host, "port": a.SMTP.Port, "username": a.SMTP.Username, "from": a.SMTP.From, "password": a.SMTP.Password != ""}
	}
	if a.Log != nil {
		out["log"] = a.Log
	}
	var open []map[string]any
	for _, st := range a.State {
		if st.Notified {
			open = append(open, map[string]any{"title": st.Title, "since": st.Since, "level": st.Level})
		}
	}
	sort.Slice(open, func(i, j int) bool { return open[i]["title"].(string) < open[j]["title"].(string) })
	if open != nil {
		out["open"] = open
	}
	return out
}

// maskTarget shows enough of a channel to recognize it, and none of its
// secret: a webhook's address is its password.
func maskTarget(c *store.AlertChannel) string {
	switch c.Kind {
	case "email":
		return c.Target
	case "telegram":
		return "chat " + c.ChatID
	}
	u, err := url.Parse(c.Target)
	if err != nil {
		return "…"
	}
	return u.Host + "/…"
}

func (s *Server) getAlerts(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var out map[string]any
	s.store.View(func(st *store.State) { out = alertsView(st.Alerts) })
	return out, nil
}

// checkChannel checks a channel as it's added.
func checkChannel(c *store.AlertChannel) error {
	c.Kind, c.Target, c.ChatID = strings.TrimSpace(c.Kind), strings.TrimSpace(c.Target), strings.TrimSpace(c.ChatID)
	if _, ok := alertKinds[c.Kind]; !ok {
		return errf(http.StatusBadRequest, "alerts can go by email, or to Discord, Slack, Telegram, ntfy or a webhook")
	}
	switch c.Kind {
	case "email":
		a, err := mail.ParseAddress(c.Target)
		if err != nil || a.Name != "" || strings.ContainsAny(c.Target, "\r\n<>,") {
			return errf(http.StatusBadRequest, "give one email address, such as you@example.com")
		}
		c.Target = a.Address
		return nil
	case "telegram":
		if !telegramTokenRe.MatchString(c.Target) {
			return errf(http.StatusBadRequest, "that isn't a Telegram bot token (from @BotFather, such as 123456789:AA…)")
		}
		if !telegramChatRe.MatchString(c.ChatID) {
			return errf(http.StatusBadRequest, "give the chat to send to: its number (such as -1001234567890) or @channelname")
		}
		return nil
	}
	u, err := url.Parse(c.Target)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsAny(c.Target, " \r\n") {
		return errf(http.StatusBadRequest, "give the webhook's full https:// address")
	}
	switch c.Kind {
	case "discord":
		if (u.Hostname() != "discord.com" && u.Hostname() != "discordapp.com" && !strings.HasSuffix(u.Hostname(), ".discord.com")) || !strings.HasPrefix(u.Path, "/api/webhooks/") {
			return errf(http.StatusBadRequest, "that isn't a Discord webhook (https://discord.com/api/webhooks/…): copy it from the channel's Integrations, Webhooks")
		}
	case "slack":
		if u.Hostname() != "hooks.slack.com" {
			return errf(http.StatusBadRequest, "that isn't a Slack webhook (https://hooks.slack.com/services/…)")
		}
	case "ntfy":
		if len(strings.Trim(u.Path, "/")) < 3 {
			return errf(http.StatusBadRequest, "give the ntfy topic's address, such as https://ntfy.sh/a-long-random-topic")
		}
	}
	return nil
}

func (s *Server) addAlertChannel(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var c store.AlertChannel
	var a struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
		ChatID string `json:"chatId"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	c.Kind, c.Target, c.ChatID = a.Kind, a.Target, a.ChatID
	if err := checkChannel(&c); err != nil {
		return nil, err
	}
	c.ID = auth.RandomID()
	var out map[string]any
	err := s.store.Update(func(st *store.State) error {
		if st.Alerts == nil {
			st.Alerts = &store.Alerts{}
		}
		if len(st.Alerts.Channels) >= 10 {
			return errf(http.StatusBadRequest, "that's ten channels already: remove one first")
		}
		st.Alerts.Channels = append(st.Alerts.Channels, &c)
		out = alertsView(st.Alerts)
		return nil
	})
	s.audited(r, p, "alerts.channel.add", alertKinds[c.Kind], err) // the address is a secret: never logged
	return out, err
}

func (s *Server) removeAlertChannel(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	id := r.PathValue("id")
	var out map[string]any
	kind := ""
	err := s.store.Update(func(st *store.State) error {
		if st.Alerts == nil {
			return errNotFound
		}
		keep := st.Alerts.Channels[:0]
		for _, c := range st.Alerts.Channels {
			if c.ID == id {
				kind = c.Kind
				continue
			}
			keep = append(keep, c)
		}
		if kind == "" {
			return errNotFound
		}
		st.Alerts.Channels = keep
		out = alertsView(st.Alerts)
		return nil
	})
	s.audited(r, p, "alerts.channel.remove", alertKinds[kind], err)
	return out, err
}

// setAlertSettings: warnings too or not, and the SMTP server for email
// (none: this server's own email).
func (s *Server) setAlertSettings(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Warnings *bool `json:"warnings"`
		SMTP     *struct {
			Own      bool   `json:"own"`
			Host     string `json:"host"`
			Port     int    `json:"port"`
			Username string `json:"username"`
			Password string `json:"password"`
			From     string `json:"from"`
		} `json:"smtp"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	var cfg *store.AlertSMTP
	if a.SMTP != nil && !a.SMTP.Own {
		x := a.SMTP
		x.Host = strings.TrimSpace(strings.ToLower(x.Host))
		if x.Host == "" || strings.ContainsAny(x.Host, " /:@") {
			return nil, errf(http.StatusBadRequest, "give the mail server's name, such as smtp.example.com")
		}
		if x.Port == 0 {
			x.Port = 587
		}
		if x.Port != 25 && x.Port != 465 && x.Port != 587 && x.Port != 2525 {
			return nil, errf(http.StatusBadRequest, "the mail server's port is usually 587 (or 465, 25 or 2525)")
		}
		if _, err := mail.ParseAddress(x.From); err != nil || strings.ContainsAny(x.From, "\r\n") {
			return nil, errf(http.StatusBadRequest, "give the address alerts come from, such as Server <alerts@example.com>")
		}
		cfg = &store.AlertSMTP{Host: x.Host, Port: x.Port, Username: strings.TrimSpace(x.Username), Password: x.Password, From: x.From}
	}
	var out map[string]any
	err := s.store.Update(func(st *store.State) error {
		if st.Alerts == nil {
			st.Alerts = &store.Alerts{}
		}
		if a.Warnings != nil {
			st.Alerts.Warnings = *a.Warnings
		}
		if a.SMTP != nil {
			// a password left empty keeps the one saved for the same server and user
			if cfg != nil && cfg.Password == "" && st.Alerts.SMTP != nil && st.Alerts.SMTP.Host == cfg.Host && st.Alerts.SMTP.Username == cfg.Username {
				cfg.Password = st.Alerts.SMTP.Password
			}
			st.Alerts.SMTP = cfg
		}
		out = alertsView(st.Alerts)
		return nil
	})
	s.audited(r, p, "alerts.settings", "", err)
	return out, err
}

// testAlerts sends a test message to every channel, and says how each went.
func (s *Server) testAlerts(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	sent, failed := s.sendAlerts(ctx, nil, nil, true)
	s.audited(r, p, "alerts.test", fmt.Sprintf("%d sent, %d failed", sent, failed), nil)
	var out map[string]any
	s.store.View(func(st *store.State) { out = alertsView(st.Alerts) })
	out["sent"], out["failed"] = sent, failed
	return out, nil
}

// checkAlertsNow runs the check-up now, as the five-minute one does.
func (s *Server) checkAlertsNow(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	s.alerts.mu.Lock()
	s.alerts.last = time.Now()
	s.alerts.mu.Unlock()
	problems, fixed, err := s.checkAlerts(r.Context())
	var out map[string]any
	s.store.View(func(st *store.State) { out = alertsView(st.Alerts) })
	out["problems"], out["fixed"] = len(problems), len(fixed)
	if err != nil {
		out["error"] = err.Error()
	}
	return out, nil
}
