// Package balancer is a load balancer site's backends: the servers it sends
// visitors to, checked before they're used, and what to tell the owner
// when one doesn't answer as it should.
//
// OpenLiteSpeed does the balancing: each request goes to the least busy
// backend, one that stops answering is skipped and tried again a little
// later. It has no sticky sessions, so an app that keeps logins or
// uploads on each server's own disk won't work behind it; Probe notices the
// usual session cookies so the builder can say so.
package balancer

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/projectownhq/own/internal/validate"
)

// MaxBackends is how many backends one balancer may have.
const MaxBackends = 16

// Backend is one server visitors are sent to: host:port for plain HTTP,
// https://host:port for HTTPS.
type Backend struct {
	Address string `json:"address"`
}

// Parse splits a backend's address. A bare host:port is plain HTTP.
func (b Backend) Parse() (scheme, host string, port int, err error) {
	addr := strings.TrimSpace(b.Address)
	scheme = "http"
	if i := strings.Index(addr, "://"); i >= 0 {
		scheme, addr = strings.ToLower(addr[:i]), addr[i+3:]
	}
	if scheme != "http" && scheme != "https" {
		return "", "", 0, fmt.Errorf("%s: a backend is http:// or https://", b.Address)
	}
	addr = strings.TrimSuffix(addr, "/")
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", 0, fmt.Errorf("%s: give the port too, such as 10.0.0.5:80", b.Address)
	}
	port, err = strconv.Atoi(p)
	if err != nil || port < 1 || port > 65535 {
		return "", "", 0, fmt.Errorf("%s: the port must be a number from 1 to 65535", b.Address)
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.IsUnspecified() || ip.IsMulticast() {
			return "", "", 0, fmt.Errorf("%s isn't an address a server can have", h)
		}
		if ip.IsLoopback() && port < 1024 {
			return "", "", 0, fmt.Errorf("%s: on this server, a backend's port must be 1024 or above", b.Address)
		}
	} else if err := validate.Domain(h); err != nil && h != "localhost" {
		return "", "", 0, fmt.Errorf("%s: %q isn't an IP address or a host name", b.Address, h)
	}
	return scheme, strings.ToLower(h), port, nil
}

// OLSAddress is the address as OpenLiteSpeed's proxy wants it.
func (b Backend) OLSAddress() string {
	scheme, host, port, _ := b.Parse()
	hp := net.JoinHostPort(host, strconv.Itoa(port))
	if scheme == "https" {
		return "https://" + hp
	}
	return hp
}

// URL is the backend's address for a path, for probing it.
func (b Backend) URL(path string) string {
	scheme, host, port, _ := b.Parse()
	return (&url.URL{Scheme: scheme, Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: path}).String()
}

// Check checks a balancer's backends and health check path.
func Check(backends []Backend, path string, panelPort int) error {
	if len(backends) == 0 {
		return errors.New("add at least one backend")
	}
	if len(backends) > MaxBackends {
		return fmt.Errorf("a balancer can have up to %d backends", MaxBackends)
	}
	seen := map[string]bool{}
	for _, b := range backends {
		_, host, port, err := b.Parse()
		if err != nil {
			return err
		}
		if ip := net.ParseIP(host); (host == "localhost" || ip != nil && ip.IsLoopback()) && port == panelPort {
			return errors.New("a backend can't be this panel")
		}
		if seen[b.OLSAddress()] {
			return fmt.Errorf("%s is there twice", b.Address)
		}
		seen[b.OLSAddress()] = true
	}
	return CheckPath(path)
}

// CheckPath checks a health check path: a plain path from the site's root.
func CheckPath(path string) error {
	if !strings.HasPrefix(path, "/") || len(path) > 200 || strings.ContainsAny(path, " \t\r\n\"'\\<>{}`") || strings.Contains(path, "..") {
		return errors.New("the health check is a path on the site, such as / or /health")
	}
	return nil
}

// Probe is what asking a backend for a page found.
type Probe struct {
	Address string `json:"address"`
	OK      bool   `json:"ok"`
	Status  int    `json:"status,omitempty"`
	Millis  int    `json:"millis,omitempty"`
	// Hash is the page's SHA-256, to see whether the backends serve the same thing.
	Hash string `json:"hash,omitempty"`
	// Sessions are the session cookies it set, by name.
	Sessions []string `json:"sessions,omitempty"`
	Problem  string   `json:"problem,omitempty"` // what went wrong, plainly
	Advice   string   `json:"advice,omitempty"`  // what to do about it
}

// sessionNames are cookies that mean an app keeps logins on the server that
// answered: PHP, Laravel, WordPress, Express, Java, Django, Rails, CodeIgniter.
var sessionNames = []string{"phpsessid", "laravel_session", "wordpress_logged_in", "connect.sid", "jsessionid", "sessionid", "_session", "ci_session", "session"}

// SessionCookies picks the session cookies out of cookie names.
func SessionCookies(names []string) []string {
	var out []string
	for _, n := range names {
		l := strings.ToLower(n)
		for _, s := range sessionNames {
			if l == s || strings.HasPrefix(l, s) || strings.HasSuffix(l, s) {
				out = append(out, n)
				break
			}
		}
	}
	return out
}

// Explain turns a failed request to a backend into a problem and advice.
func Explain(b Backend, err error, serverIP string) (problem, advice string) {
	scheme, host, port, _ := b.Parse()
	msg := strings.ToLower(err.Error())
	where := "this server"
	if serverIP != "" {
		where = "this server (" + serverIP + ")"
	}
	switch {
	case strings.Contains(msg, "no such host"), strings.Contains(msg, "server misbehaving"):
		return fmt.Sprintf("%s isn't a name this server can look up", host),
			"Check the spelling, or use the backend's IP address instead."
	case strings.Contains(msg, "connection refused"):
		return fmt.Sprintf("Nothing is listening on port %d at %s", port, host),
			fmt.Sprintf("Make sure the app or web server is running there, and listening on all addresses (0.0.0.0) or on %s's network address, not only on 127.0.0.1.", host)
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "deadline exceeded"), strings.Contains(msg, "no route to host"), strings.Contains(msg, "network is unreachable"):
		return fmt.Sprintf("%s didn't answer within 5 seconds", b.Address),
			fmt.Sprintf("A firewall is probably dropping the connection: on that server, and at its cloud provider if it has one, allow port %d from %s. If it's on a private network this server isn't on, connect them first (Tailscale works well).", port, where)
	case scheme == "https" && (strings.Contains(msg, "tls") || strings.Contains(msg, "first record does not look like")):
		return fmt.Sprintf("Port %d at %s doesn't speak HTTPS", port, host),
			"Use the address without https:// (plain HTTP), or the port where it serves HTTPS (usually 443)."
	case scheme == "http" && strings.Contains(msg, "malformed http response"):
		return fmt.Sprintf("Port %d at %s expects HTTPS", port, host),
			"Put https:// in front of the address."
	case strings.Contains(msg, "connection reset"), strings.Contains(msg, "eof"):
		return fmt.Sprintf("%s closed the connection without answering", b.Address),
			"Something there accepts connections but isn't a web server, or a firewall cut it off. Check what runs on that port."
	}
	return fmt.Sprintf("%s couldn't be reached: %v", b.Address, err), "Check the address, and that the backend is running."
}

// ExplainStatus says what an HTTP status from a backend means for a balancer.
func ExplainStatus(status int, path string) (problem, advice string) {
	switch {
	case status >= 200 && status < 400:
		return "", ""
	case status == 401 || status == 403:
		return fmt.Sprintf("It answered %d: it won't show %s to this server", status, path),
			"If it only lets certain addresses in, add this server's address, or pick a health check page anyone can see."
	case status == 404:
		return fmt.Sprintf("It answered, but has no page at %s (404)", path),
			"Pick a health check path the app really serves, such as /, or check it's the right app on that port."
	case status == 421:
		return "It doesn't serve this site's domain (421)", "Add the balancer's domain to the backend's own site settings."
	case status >= 500:
		return fmt.Sprintf("It answered with an error (%d)", status),
			"The app on that backend has a problem: look at its logs there."
	}
	return fmt.Sprintf("It answered %d", status), "A healthy backend answers 200 (or a redirect) for the health check page."
}
