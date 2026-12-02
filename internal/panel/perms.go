package panel

import (
	"net"

	"github.com/projectownhq/own/internal/store"
)

// principal is whoever is making a request: a signed-in person, an API token
// (never stronger than the person who made it), or root on the server's CLI.
type principal struct {
	user  store.User
	token *store.Token
	via   string // panel, token:NAME, cli
	csrf  string
	mcp   bool // asked by an AI assistant through the MCP server
}

// isAdmin: owners and admins, except through a token limited to some sites.
func (p *principal) isAdmin() bool {
	if p.user.Role != store.RoleOwner && p.user.Role != store.RoleAdmin {
		return false
	}
	return p.token == nil || p.token.Sites == nil
}

func (p *principal) isOwner() bool {
	return p.user.Role == store.RoleOwner && (p.token == nil || p.token.Sites == nil)
}

// level is what this principal may do on one site.
func (p *principal) level(siteID string) store.Level {
	var lvl store.Level
	switch p.user.Role {
	case store.RoleOwner, store.RoleAdmin:
		lvl = store.LevelManage
	default:
		lvl = p.user.Sites[siteID]
	}
	if p.token != nil && p.token.Sites != nil {
		tl := p.token.Sites[siteID]
		if tl.Rank() < lvl.Rank() {
			lvl = tl
		}
	}
	return lvl
}

// can reports whether the principal has at least need on the site.
func (p *principal) can(siteID string, need store.Level) bool {
	return p.level(siteID).Rank() >= need.Rank() && need.Valid()
}

// panelReachable says whether the panel answers someone at this address:
// anyone when the panel isn't limited; else the addresses chosen (and
// Tailscale devices, which the firewall always lets through), and this
// server itself, where an SSH tunnel arrives.
func panelReachable(ip string, from []string) bool {
	if len(from) == 0 {
		return true
	}
	addr := net.ParseIP(ip)
	if addr == nil {
		return false
	}
	return addr.IsLoopback() || isTailscaleIP(addr) || ipAllowed(ip, from)
}

func ipAllowed(ip string, allow []string) bool {
	addr := net.ParseIP(ip)
	if addr == nil {
		return false
	}
	for _, a := range allow {
		if a == "tailscale" && isTailscaleIP(addr) {
			return true
		}
		if x := net.ParseIP(a); x != nil && x.Equal(addr) {
			return true
		}
		if _, n, err := net.ParseCIDR(a); err == nil && n.Contains(addr) {
			return true
		}
	}
	return false
}

// Tailscale gives devices addresses in these ranges.
var tailscaleNets = func() []*net.IPNet {
	var out []*net.IPNet
	for _, c := range []string{"100.64.0.0/10", "fd7a:115c:a1e0::/48"} {
		_, n, _ := net.ParseCIDR(c)
		out = append(out, n)
	}
	return out
}()

func isTailscaleIP(ip net.IP) bool {
	for _, n := range tailscaleNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
