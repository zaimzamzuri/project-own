package helper

// Remote access: Tailscale for private access to the server and its panel
// from your own devices, and Cloudflare Tunnel for putting sites online from
// a home or office network without opening ports.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/mail"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

const (
	tunnelUnit     = "own-tunnel"
	tunnelUnitFile = "/etc/systemd/system/own-tunnel.service"
	tunnelEnv      = "/etc/own/cloudflared.env"
	tunnelMetrics  = "127.0.0.1:20241"
	shareUnit      = "own-share-" // + site ID
	shareMaxHours  = 24
)

// TailscaleStatus is what the panel shows about Tailscale.
type TailscaleStatus struct {
	Installed bool     `json:"installed"`
	State     string   `json:"state,omitempty"` // NeedsLogin, Running, Stopped, Starting, NeedsMachineAuth
	AuthURL   string   `json:"authUrl,omitempty"`
	IPs       []string `json:"ips,omitempty"`
	Name      string   `json:"name,omitempty"` // this server's name in the tailnet
	Tailnet   string   `json:"tailnet,omitempty"`
	Problems  []string `json:"problems,omitempty"`
}

// TunnelStatus is what the panel shows about Cloudflare Tunnel.
type TunnelStatus struct {
	Installed  bool    `json:"installed"`
	Configured bool    `json:"configured"`
	TunnelID   string  `json:"tunnelId,omitempty"`
	Running    bool    `json:"running"`
	Connected  bool    `json:"connected"`
	Log        string  `json:"log,omitempty"` // the last lines, while it isn't connected
	Shares     []Share `json:"shares"`
}

// Share is a temporary public link to one site.
type Share struct {
	Site string `json:"site"` // site ID
	URL  string `json:"url,omitempty"`
}

var (
	quickURLRe    = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)
	tunnelTokenRe = regexp.MustCompile(`^[A-Za-z0-9+/=_-]{60,1000}$`)
	uuidRe        = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	authKeyRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{16,200}$`)
)

func init() {
	register("tailscale.status", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return tailscaleStatus(ctx), nil
	})
	register("tailscale.up", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			AuthKey     string `json:"authKey"`
			LoginServer string `json:"loginServer"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return tailscaleUp(ctx, strings.TrimSpace(a.AuthKey), strings.TrimSpace(a.LoginServer), log)
	})
	register("tailscale.logout", func(ctx context.Context, _ json.RawMessage, log *logBuf) (any, error) {
		if !haveTailscale() {
			return nil, errors.New("Tailscale isn't installed")
		}
		r, err := sysx.Run(ctx, time.Minute, nil, "tailscale", "logout")
		if err != nil {
			return nil, fmt.Errorf("couldn't disconnect from Tailscale: %s", sysx.Tail(r.Output, 2))
		}
		log.Printf("Disconnected from Tailscale")
		return tailscaleStatus(ctx), nil
	})
	register("tunnel.status", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return tunnelStatus(ctx), nil
	})
	register("tunnel.set", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Token string `json:"token"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return tunnelSet(ctx, a.Token, log)
	})
	register("tunnel.remove", func(ctx context.Context, _ json.RawMessage, log *logBuf) (any, error) {
		tunnelRemove(ctx, log)
		return tunnelStatus(ctx), nil
	})
	register("share.start", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site   string `json:"site"`
			Domain string `json:"domain"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return shareStart(ctx, a.Site, a.Domain, log)
	})
	register("share.stop", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site string `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := validate.ID(a.Site); err != nil {
			return nil, err
		}
		sysx.Run(ctx, 30*time.Second, nil, "systemctl", "stop", shareUnit+a.Site)
		sysx.Run(ctx, 30*time.Second, nil, "systemctl", "reset-failed", shareUnit+a.Site)
		log.Printf("Share link stopped")
		return nil, nil
	})
}

// ---- Tailscale

func haveTailscale() bool {
	_, err := exec.LookPath("tailscale")
	return err == nil
}

func tailscaleStatus(ctx context.Context) TailscaleStatus {
	st := TailscaleStatus{Installed: haveTailscale()}
	if !st.Installed {
		return st
	}
	r, _ := sysx.Run(ctx, 15*time.Second, nil, "tailscale", "status", "--json")
	var raw struct {
		BackendState   string
		AuthURL        string
		TailscaleIPs   []string
		Self           *struct{ DNSName string }
		CurrentTailnet *struct {
			Name string
		}
		Health []string
	}
	out := r.Output
	if i, j := strings.Index(out, "{"), strings.LastIndex(out, "}"); i >= 0 && j > i {
		out = out[i : j+1]
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		st.State = "Unavailable"
		st.Problems = []string{"The Tailscale service isn't answering: " + sysx.Tail(r.Output, 1)}
		return st
	}
	st.State, st.AuthURL, st.IPs, st.Problems = raw.BackendState, raw.AuthURL, raw.TailscaleIPs, raw.Health
	if raw.Self != nil {
		st.Name = strings.TrimSuffix(raw.Self.DNSName, ".")
	}
	if raw.CurrentTailnet != nil {
		st.Tailnet = raw.CurrentTailnet.Name
	}
	return st
}

func tailscaleUp(ctx context.Context, authKey, loginServer string, log *logBuf) (TailscaleStatus, error) {
	if !haveTailscale() {
		return TailscaleStatus{}, errors.New("Tailscale isn't installed; install it from Packages first")
	}
	if authKey != "" && !authKeyRe.MatchString(authKey) {
		return TailscaleStatus{}, errors.New("that doesn't look like an auth key (they look like tskey-auth-...)")
	}
	if loginServer != "" {
		u, err := url.Parse(loginServer)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || validate.Domain(u.Hostname()) != nil {
			return TailscaleStatus{}, errors.New("the control server must be an https:// address, such as https://headscale.example.com")
		}
		loginServer = u.String()
	}
	sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", "--now", "tailscaled")
	// --accept-dns=false: a server keeps its own DNS settings.
	wait := 10 * time.Second
	args := []string{"up", "--reset", "--accept-dns=false"}
	if loginServer != "" {
		args = append(args, "--login-server="+loginServer)
	}
	if authKey != "" {
		f, err := os.CreateTemp("/run", ".own-tskey-*")
		if err != nil {
			return TailscaleStatus{}, err
		}
		defer os.Remove(f.Name())
		f.Chmod(0o600)
		f.WriteString(authKey)
		f.Close()
		args = append(args, "--auth-key=file:"+f.Name())
		wait = 45 * time.Second
	}
	args = append(args, "--timeout="+wait.String())
	r, _ := sysx.Run(ctx, wait+30*time.Second, nil, "tailscale", args...)
	st := tailscaleStatus(ctx)
	switch {
	case st.State == "Running":
		log.Printf("Connected to Tailscale as %s", st.Name)
		return st, nil
	case authKey == "" && st.AuthURL != "":
		log.Printf("Waiting for someone to sign in to Tailscale")
		return st, nil
	case authKey == "":
		if m := regexp.MustCompile(`https://\S+`).FindString(r.Output); m != "" {
			st.AuthURL = m
			return st, nil
		}
	}
	return st, fmt.Errorf("Tailscale didn't connect: %s", sysx.Tail(r.Output, 3))
}

// ---- Cloudflare Tunnel

func cloudflaredPath() string {
	for _, p := range []string{"/usr/bin/cloudflared", "/usr/local/bin/cloudflared"} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// parseTunnelToken accepts the token, or the whole install command Cloudflare
// shows (people often paste that), and returns the token and tunnel ID.
func parseTunnelToken(in string) (token, id string, err error) {
	f := strings.Fields(in)
	if len(f) == 0 {
		return "", "", errors.New("paste the tunnel token from Cloudflare")
	}
	token = f[len(f)-1]
	bad := errors.New("that doesn't look like a tunnel token; copy the long code at the end of the install command Cloudflare shows")
	if !tunnelTokenRe.MatchString(token) {
		return "", "", bad
	}
	var b []byte
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err = enc.DecodeString(token); err == nil {
			break
		}
	}
	var t struct {
		A string `json:"a"`
		T string `json:"t"`
		S string `json:"s"`
	}
	if err != nil || json.Unmarshal(b, &t) != nil || t.A == "" || t.S == "" || !uuidRe.MatchString(t.T) {
		return "", "", bad
	}
	return token, t.T, nil
}

func tunnelStatus(ctx context.Context) TunnelStatus {
	st := TunnelStatus{Installed: cloudflaredPath() != "", Shares: []Share{}}
	if b, err := os.ReadFile(tunnelEnv); err == nil {
		tok := strings.TrimPrefix(strings.TrimSpace(string(b)), "TUNNEL_TOKEN=")
		if _, id, err := parseTunnelToken(tok); err == nil {
			st.Configured, st.TunnelID = true, id
		}
	}
	if st.Configured {
		r, _ := sysx.Run(ctx, 10*time.Second, nil, "systemctl", "is-active", tunnelUnit)
		st.Running = strings.TrimSpace(r.Output) == "active"
		st.Connected = st.Running && tunnelReady(ctx)
		if !st.Connected {
			r, _ := sysx.Run(ctx, 10*time.Second, nil, "journalctl", "-u", tunnelUnit, "-o", "cat", "--no-pager", "-n", "5")
			st.Log = strings.TrimSpace(r.Output)
		}
	}
	r, _ := sysx.Run(ctx, 10*time.Second, nil, "systemctl", "list-units", "--plain", "--no-legend", "--type=service", "--state=active", shareUnit+"*")
	for _, line := range strings.Split(r.Output, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || !strings.HasPrefix(f[0], shareUnit) {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(f[0], shareUnit), ".service")
		if validate.ID(id) != nil {
			continue
		}
		st.Shares = append(st.Shares, Share{Site: id, URL: shareURL(ctx, shareUnit+id)})
	}
	return st
}

func tunnelReady(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+tunnelMetrics+"/ready", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func tunnelSet(ctx context.Context, input string, log *logBuf) (TunnelStatus, error) {
	bin := cloudflaredPath()
	if bin == "" {
		return TunnelStatus{}, errors.New("Cloudflare Tunnel isn't installed; install it from Packages first")
	}
	token, id, err := parseTunnelToken(input)
	if err != nil {
		return TunnelStatus{}, err
	}
	if err := os.MkdirAll("/etc/own", 0o755); err != nil {
		return TunnelStatus{}, err
	}
	// The token is a secret: it lives in a root-only file, not in the unit
	// or on a command line where any user could read it.
	if err := writeFileAtomic(tunnelEnv, []byte("TUNNEL_TOKEN="+token+"\n"), 0o600); err != nil {
		return TunnelStatus{}, err
	}
	unit := `[Unit]
Description=Project OWN: Cloudflare Tunnel
After=network-online.target
Wants=network-online.target

[Service]
EnvironmentFile=` + tunnelEnv + `
ExecStart=` + bin + ` --no-autoupdate tunnel --metrics ` + tunnelMetrics + ` run
Restart=on-failure
RestartSec=5
DynamicUser=yes
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
CapabilityBoundingSet=

[Install]
WantedBy=multi-user.target
`
	if err := writeFileAtomic(tunnelUnitFile, []byte(unit), 0o644); err != nil {
		return TunnelStatus{}, err
	}
	sysx.Run(ctx, 30*time.Second, nil, "systemctl", "daemon-reload")
	sysx.Run(ctx, 30*time.Second, nil, "systemctl", "enable", tunnelUnit)
	if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "restart", tunnelUnit); err != nil {
		return TunnelStatus{}, fmt.Errorf("the tunnel didn't start: %s", sysx.Tail(r.Output, 3))
	}
	log.Printf("Tunnel %s set up; connecting to Cloudflare", id)
	for i := 0; i < 20; i++ {
		if tunnelReady(ctx) {
			log.Printf("Connected to Cloudflare")
			break
		}
		time.Sleep(time.Second)
	}
	return tunnelStatus(ctx), nil
}

func tunnelRemove(ctx context.Context, log *logBuf) {
	sysx.Run(ctx, time.Minute, nil, "systemctl", "disable", "--now", tunnelUnit)
	os.Remove(tunnelUnitFile)
	os.Remove(tunnelEnv)
	sysx.Run(ctx, 30*time.Second, nil, "systemctl", "daemon-reload")
	sysx.Run(ctx, 30*time.Second, nil, "systemctl", "reset-failed", tunnelUnit)
	log.Printf("Cloudflare Tunnel turned off")
}

func shareStart(ctx context.Context, site, domain string, log *logBuf) (Share, error) {
	if err := validate.ID(site); err != nil {
		return Share{}, err
	}
	if err := validate.Domain(domain); err != nil {
		return Share{}, err
	}
	bin := cloudflaredPath()
	if bin == "" {
		return Share{}, errors.New("Cloudflare Tunnel isn't installed; an admin can install it from Packages")
	}
	unit := shareUnit + site
	sysx.Run(ctx, 30*time.Second, nil, "systemctl", "stop", unit)
	sysx.Run(ctx, 30*time.Second, nil, "systemctl", "reset-failed", unit)
	// A quick tunnel needs no account. It runs as a throwaway user with no
	// access to the system, and stops by itself after a day.
	r, err := sysx.Run(ctx, time.Minute, nil, "systemd-run", "--unit="+unit,
		"--description=Project OWN: share link for "+domain,
		"--property=DynamicUser=yes", "--property=NoNewPrivileges=yes", "--property=ProtectSystem=strict",
		"--property=ProtectHome=yes", "--property=PrivateTmp=yes", "--property=PrivateDevices=yes",
		fmt.Sprintf("--property=RuntimeMaxSec=%d", shareMaxHours*3600),
		bin, "--no-autoupdate", "tunnel", "--url", "http://127.0.0.1:80", "--http-host-header", domain)
	if err != nil {
		return Share{}, fmt.Errorf("couldn't start the share link: %s", sysx.Tail(r.Output, 3))
	}
	for i := 0; i < 60; i++ {
		if u := shareURL(ctx, unit); u != "" {
			log.Printf("Share link for %s: %s", domain, u)
			return Share{Site: site, URL: u}, nil
		}
		if i > 4 {
			if r, _ := sysx.Run(ctx, 10*time.Second, nil, "systemctl", "is-active", unit); strings.TrimSpace(r.Output) != "active" && strings.TrimSpace(r.Output) != "activating" {
				break
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	r, _ = sysx.Run(ctx, 10*time.Second, nil, "journalctl", "-u", unit, "-o", "cat", "--no-pager", "-n", "5")
	sysx.Run(ctx, 30*time.Second, nil, "systemctl", "stop", unit)
	return Share{}, fmt.Errorf("Cloudflare didn't give a share link (it may be busy; try again in a minute): %s", sysx.Tail(r.Output, 2))
}

// shareURL finds the link the current run of a share unit printed.
func shareURL(ctx context.Context, unit string) string {
	r, err := sysx.Run(ctx, 10*time.Second, nil, "systemctl", "show", "-p", "InvocationID", "--value", unit)
	inv := strings.TrimSpace(r.Output)
	if err != nil || inv == "" {
		return ""
	}
	r, _ = sysx.Run(ctx, 10*time.Second, nil, "journalctl", "_SYSTEMD_INVOCATION_ID="+inv, "-o", "cat", "--no-pager")
	for _, m := range quickURLRe.FindAllString(r.Output, -1) {
		if m != "https://api.trycloudflare.com" {
			return m
		}
	}
	return ""
}

// beforeRemove tidies up before a package is removed.
func beforeRemove(ctx context.Context, name string, log *logBuf) error {
	switch name {
	case "cloudflared":
		for _, s := range tunnelStatus(ctx).Shares {
			sysx.Run(ctx, 30*time.Second, nil, "systemctl", "stop", shareUnit+s.Site)
		}
		tunnelRemove(ctx, log)
	case "tailscale":
		if haveTailscale() {
			sysx.Run(ctx, time.Minute, nil, "tailscale", "logout")
		}
	case "mail":
		// People's mail lives there: turn email off for each domain first.
		if entries, _ := os.ReadDir(mail.VmailRoot); len(entries) > 0 {
			return errors.New("there's still mail on this server; turn email off for each domain first")
		}
	case "spam":
		removeSpamStore(ctx, log)
	}
	return nil
}
