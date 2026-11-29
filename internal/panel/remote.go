package panel

// Remote access: Tailscale (private access from your own devices) and
// Cloudflare Tunnel (sites online without opening ports, plus temporary
// share links that need no account).

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

type remoteView struct {
	Tailscale     helper.TailscaleStatus `json:"tailscale"`
	AuthQR        string                 `json:"authQr,omitempty"`
	PanelURL      string                 `json:"panelUrl,omitempty"` // the panel over Tailscale
	PanelQR       string                 `json:"panelQr,omitempty"`
	TailscaleOnly bool                   `json:"tailscaleOnly"` // the panel only accepts Tailscale
	ViaTailscale  bool                   `json:"viaTailscale"`  // this request came over Tailscale
	Tunnel        helper.TunnelStatus    `json:"tunnel"`
	Shares        []shareView            `json:"shares"`
	Sites         []string               `json:"sites"` // domains to route through the tunnel
}

type shareView struct {
	SiteID string `json:"siteId"`
	Domain string `json:"domain"`
	URL    string `json:"url"`
	QR     string `json:"qr"`
}

func (s *Server) tailscaleStatus(ctx context.Context) (helper.TailscaleStatus, error) {
	var st helper.TailscaleStatus
	resp, err := s.call(ctx, nil, "tailscale.status", nil)
	if err == nil {
		json.Unmarshal(resp.Result, &st)
	}
	return st, err
}

func (s *Server) tunnelStatus(ctx context.Context) (helper.TunnelStatus, error) {
	var st helper.TunnelStatus
	resp, err := s.call(ctx, nil, "tunnel.status", nil)
	if err == nil {
		json.Unmarshal(resp.Result, &st)
	}
	return st, err
}

func (s *Server) panelPort() int {
	var port int
	s.store.View(func(st *store.State) { port = st.Settings.PanelPort })
	if port == 0 {
		port = panelPortFrom(s.cfg.Listen)
	}
	return port
}

func (s *Server) buildRemoteView(r *http.Request, ts helper.TailscaleStatus, tu helper.TunnelStatus) remoteView {
	v := remoteView{Tailscale: ts, Tunnel: tu, Shares: []shareView{}, Sites: []string{}}
	if ts.AuthURL != "" && ts.State != "Running" {
		v.AuthQR = qrDataURL(ts.AuthURL)
	}
	if ts.State == "Running" {
		for _, ip := range ts.IPs {
			if x := net.ParseIP(ip); x != nil && x.To4() != nil {
				v.PanelURL = fmt.Sprintf("https://%s:%d", ip, s.panelPort())
				v.PanelQR = qrDataURL(v.PanelURL)
				break
			}
		}
	}
	if ip := net.ParseIP(clientIP(r)); ip != nil {
		v.ViaTailscale = isTailscaleIP(ip)
	}
	s.store.View(func(st *store.State) {
		v.TailscaleOnly = len(st.Settings.PanelFrom) == 1 && st.Settings.PanelFrom[0] == "tailscale"
		for _, sh := range tu.Shares {
			if x := st.SiteByID(sh.Site); x != nil && sh.URL != "" {
				v.Shares = append(v.Shares, shareView{SiteID: x.ID, Domain: x.Domain, URL: sh.URL, QR: qrDataURL(sh.URL)})
			}
		}
		for _, x := range st.LiveSites() {
			v.Sites = append(v.Sites, x.Domain)
		}
	})
	return v
}

func (s *Server) getRemote(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ts, err := s.tailscaleStatus(ctx)
	if err != nil {
		return nil, err
	}
	tu, err := s.tunnelStatus(ctx)
	if err != nil {
		return nil, err
	}
	return s.buildRemoteView(r, ts, tu), nil
}

func (s *Server) tailscaleConnect(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		AuthKey     string `json:"authKey"`
		LoginServer string `json:"loginServer"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	_, err := s.call(ctx, nil, "tailscale.up", a)
	detail := "sign-in link"
	if a.AuthKey != "" {
		detail = "auth key"
	}
	s.audited(r, p, "remote.tailscale.connect", detail, err)
	if err != nil {
		return nil, err
	}
	return s.getRemote(r, p)
}

func (s *Server) tailscaleLogout(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	if why := s.tailscaleNeeded(r); why != "" {
		return nil, errf(http.StatusConflict, why)
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	_, err := s.call(ctx, nil, "tailscale.logout", nil)
	s.audited(r, p, "remote.tailscale.disconnect", "", err)
	if err != nil {
		return nil, err
	}
	return s.getRemote(r, p)
}

// tailscaleNeeded says why Tailscale can't be turned off right now, or "".
func (s *Server) tailscaleNeeded(r *http.Request) string {
	var only bool
	s.store.View(func(st *store.State) {
		only = len(st.Settings.PanelFrom) == 1 && st.Settings.PanelFrom[0] == "tailscale"
	})
	if only {
		return "the panel only accepts connections through Tailscale; allow it from anywhere first, or you'd be locked out"
	}
	if ip := net.ParseIP(clientIP(r)); ip != nil && isTailscaleIP(ip) {
		return "you're connected to the panel through Tailscale, so this would cut you off; open the panel another way first"
	}
	return ""
}

// setPanelAccess limits the panel to Tailscale, or opens it to anyone again.
func (s *Server) setPanelAccess(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		TailscaleOnly bool `json:"tailscaleOnly"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	from := []string{}
	if a.TailscaleOnly {
		ip := net.ParseIP(clientIP(r))
		if p.via != "cli" && (ip == nil || !isTailscaleIP(ip)) {
			return nil, errf(http.StatusConflict, "open the panel through its Tailscale address first; otherwise you'd lock yourself out")
		}
		from = []string{"tailscale"}
	}
	var old []string
	s.store.Update(func(st *store.State) error {
		old, st.Settings.PanelFrom = st.Settings.PanelFrom, from
		return nil
	})
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	if _, err := s.call(ctx, nil, "firewall.apply", s.firewallRules(ctx, true)); err != nil {
		s.store.Update(func(st *store.State) error { st.Settings.PanelFrom = old; return nil })
		return nil, err
	}
	what := "anywhere"
	if a.TailscaleOnly {
		what = "tailscale only"
	}
	s.audited(r, p, "firewall.panel", what, nil)
	return map[string]int{"confirmWithin": 90}, nil
}

func (s *Server) setTunnel(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Token string `json:"token"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "tunnel.set", map[string]string{"token": strings.TrimSpace(a.Token)})
	var tu helper.TunnelStatus
	if err == nil {
		json.Unmarshal(resp.Result, &tu)
	}
	s.audited(r, p, "remote.tunnel.set", tu.TunnelID, err) // never the token itself
	if err != nil {
		return nil, err
	}
	return s.getRemote(r, p)
}

func (s *Server) removeTunnel(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	_, err := s.call(ctx, nil, "tunnel.remove", nil)
	s.audited(r, p, "remote.tunnel.remove", "", err)
	if err != nil {
		return nil, err
	}
	return s.getRemote(r, p)
}

// ---- share links for one site

func (s *Server) getShare(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelView)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	tu, err := s.tunnelStatus(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"available": tu.Installed}
	for _, sh := range tu.Shares {
		if sh.Site == site.ID && sh.URL != "" {
			out["url"], out["qr"] = sh.URL, qrDataURL(sh.URL)
		}
	}
	return out, nil
}

func (s *Server) startShare(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "share.start", map[string]string{"site": site.ID, "domain": site.Domain})
	var sh helper.Share
	if err == nil {
		json.Unmarshal(resp.Result, &sh)
	}
	s.audited(r, p, "site.share.start", site.Domain, err)
	if err != nil {
		return nil, err
	}
	return map[string]any{"available": true, "url": sh.URL, "qr": qrDataURL(sh.URL)}, nil
}

func (s *Server) stopShare(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	_, err = s.call(ctx, nil, "share.stop", map[string]string{"site": site.ID})
	s.audited(r, p, "site.share.stop", site.Domain, err)
	if err != nil {
		return nil, err
	}
	return map[string]any{"available": true}, nil
}
