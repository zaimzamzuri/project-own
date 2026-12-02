package panel

// Doctor's word on Docker ports the firewall can't hold: published on an
// address the internet reaches, on a port the firewall doesn't open (Docker
// forwards them before the firewall looks; see helper/dockerports.go).

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/projectownhq/own/internal/helper"
)

// pastFirewall picks the published ports reachable from outside that the
// firewall doesn't open, one line each ("name: 0.0.0.0:8080 -> 80/tcp").
func pastFirewall(pub []helper.Published, open []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range pub {
		if ip := net.ParseIP(p.HostIP); ip != nil && ip.IsLoopback() {
			continue
		}
		if slices.Contains(open, fmt.Sprintf("%d/%s", p.Port, p.Proto)) {
			continue // public on purpose: the firewall opens it too
		}
		key := fmt.Sprintf("%s %d/%s", p.Container, p.Port, p.Proto)
		if seen[key] {
			continue // the same port on IPv4 and IPv6
		}
		seen[key] = true
		out = append(out, fmt.Sprintf("%s: port %d/%s (to its %s)", p.Container, p.Port, p.Proto, p.Inside))
	}
	return out
}

// dockerCheck is Doctor's check of Docker's published ports (nil without
// Docker or anything published).
func (s *Server) dockerCheck(ctx context.Context) *Check {
	resp, err := s.call(ctx, nil, "docker.published", nil)
	if err != nil {
		return nil
	}
	var pub []helper.Published
	if json.Unmarshal(resp.Result, &pub) != nil || len(pub) == 0 {
		return nil
	}
	lines := pastFirewall(pub, s.firewallRules(ctx, false).Ports)
	if len(lines) == 0 {
		return &Check{ID: "docker-ports", Level: "ok", Title: "Docker's published ports are inside the server or opened in the firewall"}
	}
	return &Check{ID: "docker-ports", Level: "warn",
		Title:  plural(len(lines), "Docker port is", "Docker ports are") + " open to the internet, past the firewall",
		Detail: strings.Join(lines, "; ") + ". Docker opens published ports itself, before the firewall looks, so the firewall doesn't hold them.",
		Fix:    "Publish it on 127.0.0.1 only (for example -p 127.0.0.1:8080:80 instead of -p 8080:80) and add a site in front of it (Add a site, Kind: an app on this server). Or, if it's meant to be public, open the port in Firewall so it's on purpose."}
}
