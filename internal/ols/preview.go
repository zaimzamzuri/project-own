package ols

import (
	"net"
	"regexp"
	"strings"
)

// Names are every name the site answers to: its domain, its aliases and
// its preview address.
func (s Site) Names() []string {
	out := append([]string{s.Domain}, s.Aliases...)
	if s.Preview != "" {
		out = append(out, s.Preview)
	}
	return out
}

var (
	sslipRe   = regexp.MustCompile(`^([0-9]{1,3})-([0-9]{1,3})-([0-9]{1,3})-([0-9]{1,3})\.sslip\.io$`)
	previewRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
)

// PreviewHost is a site's preview address: under the owner's own wildcard
// domain (base), or at sslip.io for the server's public IPv4 address.
func PreviewHost(siteID, base, ip string) string {
	if base != "" {
		return siteID + "." + base
	}
	if v4 := net.ParseIP(ip).To4(); v4 != nil {
		return siteID + "." + strings.ReplaceAll(v4.String(), ".", "-") + ".sslip.io"
	}
	return ""
}

// PreviewOK says whether host is a preview address for the site.
func PreviewOK(siteID, host string) bool {
	rest, ok := strings.CutPrefix(host, siteID+".")
	if !ok || len(host) > 253 || !previewRe.MatchString(host) {
		return false
	}
	if rest == "sslip.io" || strings.HasSuffix(rest, ".sslip.io") {
		m := sslipRe.FindStringSubmatch(rest)
		return m != nil && net.ParseIP(m[1]+"."+m[2]+"."+m[3]+"."+m[4]) != nil
	}
	return strings.Count(rest, ".") >= 1 // the owner's wildcard domain, such as preview.example.com
}
