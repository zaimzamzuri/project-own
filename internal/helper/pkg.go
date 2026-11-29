package helper

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

// LiteSpeed's apt keys, fetched over HTTPS and accepted only if their primary
// key fingerprints match these (checked 2026-11-29).
var liteSpeedKeys = map[string]string{
	"https://rpms.litespeedtech.com/debian/lst_debian_repo.gpg": "42259994257E19EB6A91CA853F6F627083084D0E",
	"https://rpms.litespeedtech.com/debian/lst_repo.gpg":        "3E892522DB44E1B063D366C5011AA62DEDA1F085",
}

const (
	lsKeyring = "/etc/apt/keyrings/own-litespeed.gpg"
	lsSources = "/etc/apt/sources.list.d/own-litespeed.list"
)

// SupportedCodenames are the systems Project OWN installs on.
var SupportedCodenames = map[string]string{
	"trixie":   "Debian 13",
	"bookworm": "Debian 12",
	"noble":    "Ubuntu 24.04",
	"jammy":    "Ubuntu 22.04",
}

// OSRelease reads /etc/os-release into a map.
func OSRelease() map[string]string {
	out := map[string]string{}
	f, err := os.Open("/etc/os-release")
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok {
			out[k] = strings.Trim(v, `"`)
		}
	}
	return out
}

func ensureLiteSpeedRepo(ctx context.Context, log *logBuf) error {
	codename := OSRelease()["VERSION_CODENAME"]
	if _, ok := SupportedCodenames[codename]; !ok {
		return fmt.Errorf("this system (%q) isn't supported; use Debian 12/13 or Ubuntu 22.04/24.04", codename)
	}
	if b, err := os.ReadFile(lsSources); err == nil && strings.Contains(string(b), " "+codename+" ") {
		if _, err := os.Stat(lsKeyring); err == nil {
			return nil
		}
	}
	log.Printf("Adding LiteSpeed's package repository for %s", SupportedCodenames[codename])
	var keyring bytes.Buffer
	client := &http.Client{Timeout: 30 * time.Second}
	for url, want := range liteSpeedKeys {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("couldn't download LiteSpeed's signing key: %w", err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			return fmt.Errorf("couldn't download LiteSpeed's signing key (HTTP %d)", resp.StatusCode)
		}
		got, err := primaryFingerprint(body)
		if err != nil {
			return fmt.Errorf("LiteSpeed's signing key couldn't be read: %w", err)
		}
		if got != want {
			return fmt.Errorf("LiteSpeed's signing key has an unexpected fingerprint (%s); refusing to trust it", got)
		}
		keyring.Write(body)
	}
	if err := os.MkdirAll("/etc/apt/keyrings", 0o755); err != nil {
		return err
	}
	if err := writeFileAtomic(lsKeyring, keyring.Bytes(), 0o644); err != nil {
		return err
	}
	line := fmt.Sprintf("deb [signed-by=%s] https://rpms.litespeedtech.com/debian/ %s main\n", lsKeyring, codename)
	if err := writeFileAtomic(lsSources, []byte("# Added by Project OWN\n"+line), 0o644); err != nil {
		return err
	}
	return aptUpdate(ctx, log)
}

func aptUpdate(ctx context.Context, log *logBuf) error {
	log.Printf("Refreshing the package lists")
	r, err := sysx.Run(ctx, 5*time.Minute, nil, "apt-get", "update", "-q")
	log.Raw(r.Output)
	return err
}

func aptAvailable(ctx context.Context, name string) bool {
	r, err := sysx.Run(ctx, time.Minute, nil, "apt-cache", "show", "--no-all-versions", name)
	return err == nil && strings.Contains(r.Output, "Package: "+name)
}

// installed reports whether a Debian package is installed.
func installed(ctx context.Context, name string) bool {
	r, err := sysx.Run(ctx, 30*time.Second, nil, "dpkg-query", "-W", "-f=${Status}", name)
	return err == nil && strings.Contains(r.Output, "install ok installed")
}

// installPackages installs catalogue packages (and what they need).
func installPackages(ctx context.Context, names []string, log *logBuf) error {
	all, err := pkgs.WithRequirements(names)
	if err != nil {
		return err
	}
	needRepo := false
	var apt []string
	var services []string
	for _, n := range all {
		p, _ := pkgs.Get(n)
		if p.Repo == "litespeed" {
			needRepo = true
		}
		services = append(services, p.Services...)
	}
	if needRepo {
		if err := ensureLiteSpeedRepo(ctx, log); err != nil {
			return err
		}
	} else if err := aptUpdate(ctx, log); err != nil {
		return err
	}
	for _, n := range all {
		p, _ := pkgs.Get(n)
		apt = append(apt, p.Apt...)
		for _, o := range p.Optional {
			if aptAvailable(ctx, o) {
				apt = append(apt, o)
			} else {
				log.Printf("%s isn't available for this system; skipping it", o)
			}
		}
	}
	for _, a := range apt {
		if err := validate.PackageName(a); err != nil {
			return err
		}
	}
	log.Printf("Installing %s", strings.Join(all, ", "))
	args := append([]string{"install", "-y", "-q", "--no-install-recommends", "-o", "Dpkg::Options::=--force-confold"}, apt...)
	r, err := sysx.Run(ctx, 20*time.Minute, nil, "apt-get", args...)
	log.Raw(r.Output)
	if err != nil {
		return err
	}
	for _, s := range services {
		if _, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", "--now", s); err != nil {
			log.Printf("Couldn't start %s: %v", s, err)
		}
	}
	for _, n := range all {
		if err := afterInstall(ctx, n, log); err != nil {
			return err
		}
	}
	log.Printf("Done: %s installed", strings.Join(all, ", "))
	return nil
}

func removePackage(ctx context.Context, name string, log *logBuf) error {
	p, err := pkgs.Get(name)
	if err != nil {
		return err
	}
	for _, other := range pkgs.All() {
		for _, r := range other.Requires {
			if r == name && packageInstalled(ctx, other) {
				return fmt.Errorf("%s is still needed by %s; remove that first", p.Title, other.Title)
			}
		}
	}
	log.Printf("Removing %s", p.Title)
	args := append([]string{"remove", "-y", "-q"}, p.Apt...)
	r, err := sysx.Run(ctx, 10*time.Minute, nil, "apt-get", args...)
	log.Raw(r.Output)
	return err
}

func packageInstalled(ctx context.Context, p *pkgs.Package) bool {
	for _, a := range p.Apt {
		if !installed(ctx, a) {
			return false
		}
	}
	return len(p.Apt) > 0
}

// afterInstall makes freshly installed software match Project OWN's defaults.
func afterInstall(ctx context.Context, name string, log *logBuf) error {
	switch name {
	case "openlitespeed":
		return olsTakeOver(ctx, log)
	case "mariadb":
		return mariadbHarden(ctx, log)
	}
	return nil
}
