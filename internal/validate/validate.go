// Package validate holds the strict checks every value goes through before it
// reaches a config file, a database or a command line. Anything that fails is
// refused; nothing is "cleaned up" and used anyway.
package validate

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	labelRe    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	usernameRe = regexp.MustCompile(`^[a-z][a-z0-9_.-]{1,31}$`)
	dbNameRe   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
	idRe       = regexp.MustCompile(`^[a-z0-9]{6,32}$`)
	phpRe      = regexp.MustCompile(`^8\.[0-9]$`)
	pkgRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9.+-]{0,63}$`)
)

// Domain checks a fully qualified domain name such as shop.example.com.
// Lower case only, no trailing dot, no wildcards, at least two labels.
func Domain(s string) error {
	if s == "" {
		return errors.New("enter a domain, for example shop.example.com")
	}
	if len(s) > 253 {
		return errors.New("that domain is longer than 253 characters")
	}
	if s != strings.ToLower(s) {
		return errors.New("use lower case letters in the domain")
	}
	if net.ParseIP(s) != nil {
		return errors.New("enter a domain name, not an IP address")
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return fmt.Errorf("%q needs at least one dot, for example %s.com", s, s)
	}
	for _, l := range labels {
		if !labelRe.MatchString(l) {
			return fmt.Errorf("%q isn't a valid domain: each part may use only a-z, 0-9 and hyphens, and can't start or end with a hyphen", s)
		}
	}
	if tld := labels[len(labels)-1]; strings.Trim(tld, "0123456789") == "" {
		return fmt.Errorf("%q ends in a number, which isn't a real domain ending", s)
	}
	return nil
}

// LocalOnly says whether a domain only exists on the computer itself:
// browsers send every NAME.localhost to the machine they run on, no DNS.
func LocalOnly(domain string) bool {
	return domain == "localhost" || strings.HasSuffix(domain, ".localhost")
}

// SiteURL is the address a site is opened at, with no slash at the end:
// https, or plain http for a NAME.localhost. Browsers trust that one as it
// is, and it can't have a certificate they'd accept.
func SiteURL(domain string) string { return Scheme(domain) + "://" + domain }

// Scheme is http or https, as in SiteURL.
func Scheme(domain string) string {
	if LocalOnly(domain) {
		return "http"
	}
	return "https"
}

// Username checks a panel login name.
func Username(s string) error {
	if !usernameRe.MatchString(s) {
		return errors.New("a username is 2 to 32 characters: lower case letters, digits, dot, hyphen or underscore, starting with a letter")
	}
	return nil
}

// Password checks a new panel password. Length beats complexity rules.
func Password(s string) error {
	n := utf8.RuneCountInString(s)
	if n < 12 {
		return errors.New("use at least 12 characters; a few words strung together works well")
	}
	if n > 256 {
		return errors.New("that password is longer than 256 characters")
	}
	return nil
}

// DBName checks a database or database-user name. The same rule works for
// MariaDB and PostgreSQL, so names never need quoting tricks.
func DBName(s string) error {
	if !dbNameRe.MatchString(s) {
		return errors.New("a database name is 1 to 48 characters: lower case letters, digits and underscores, starting with a letter")
	}
	return nil
}

// ID checks an internal identifier (sites, users, tokens).
func ID(s string) error {
	if !idRe.MatchString(s) {
		return errors.New("invalid id")
	}
	return nil
}

// PHPVersion checks a PHP version such as 8.3.
func PHPVersion(s string) error {
	if !phpRe.MatchString(s) {
		return errors.New("choose a PHP version such as 8.3")
	}
	return nil
}

// PackageName checks a Debian package name.
func PackageName(s string) error {
	if !pkgRe.MatchString(s) {
		return fmt.Errorf("%q isn't a valid package name", s)
	}
	return nil
}

// Port checks a TCP or UDP port that may be opened in the firewall.
func Port(p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("%d isn't a valid port (1 to 65535)", p)
	}
	return nil
}

// PHPPackageVersion turns "8.3" into the LiteSpeed package suffix "83".
func PHPPackageVersion(v string) string {
	return strings.ReplaceAll(v, ".", "")
}
