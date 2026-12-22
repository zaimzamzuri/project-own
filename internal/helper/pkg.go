package helper

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

// aptRepo is an outside package repository. Its signing keys are fetched
// over HTTPS and trusted only if their primary key fingerprints match.
type aptRepo struct {
	Title   string
	Keys    map[string]string // key URL -> fingerprint; {distro} and {codename} are filled in
	Source  string            // the rest of the "deb [signed-by=...]" line
	Keyring string
	List    string
}

// Fingerprints checked 2026-11-29.
var aptRepos = map[string]aptRepo{
	"litespeed": {
		Title: "LiteSpeed",
		Keys: map[string]string{
			"https://rpms.litespeedtech.com/debian/lst_debian_repo.gpg": "42259994257E19EB6A91CA853F6F627083084D0E",
			"https://rpms.litespeedtech.com/debian/lst_repo.gpg":        "3E892522DB44E1B063D366C5011AA62DEDA1F085",
		},
		Source:  "https://rpms.litespeedtech.com/debian/ {codename} main",
		Keyring: "/etc/apt/keyrings/own-litespeed.gpg",
		List:    "/etc/apt/sources.list.d/own-litespeed.list",
	},
	"tailscale": {
		Title:   "Tailscale",
		Keys:    map[string]string{"https://pkgs.tailscale.com/stable/{distro}/{codename}.noarmor.gpg": "2596A99EAAB33821893C0A79458CA832957F5868"},
		Source:  "https://pkgs.tailscale.com/stable/{distro} {codename} main",
		Keyring: "/etc/apt/keyrings/own-tailscale.gpg",
		List:    "/etc/apt/sources.list.d/own-tailscale.list",
	},
	"docker": {
		Title:   "Docker",
		Keys:    map[string]string{"https://download.docker.com/linux/{distro}/gpg": "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"},
		Source:  "https://download.docker.com/linux/{distro} {codename} stable",
		Keyring: "/etc/apt/keyrings/own-docker.gpg",
		List:    "/etc/apt/sources.list.d/own-docker.list",
	},
	// Node.js 22 (LTS). The systems' own Node.js is too old on some of them
	// (Ubuntu 22.04 has Node 12).
	"nodesource": {
		Title:   "NodeSource",
		Keys:    map[string]string{"https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key": "6F71F525282841EEDAF851B42F59B5F99B1BE0B4"},
		Source:  "https://deb.nodesource.com/node_22.x nodistro main",
		Keyring: "/etc/apt/keyrings/own-nodesource.gpg",
		List:    "/etc/apt/sources.list.d/own-nodesource.list",
	},
	// PHP-FPM, for Nginx and Apache: several PHP versions side by side, from
	// Ondřej Surý (who also maintains PHP in Debian).
	"phpfpm-debian": {
		Title:   "PHP (packages.sury.org)",
		Keys:    map[string]string{"https://packages.sury.org/php/apt.gpg": "15058500A0235D97F5D10063B188E2B695BD4743"},
		Source:  "https://packages.sury.org/php/ {codename} main",
		Keyring: "/etc/apt/keyrings/own-php.gpg",
		List:    "/etc/apt/sources.list.d/own-php.list",
	},
	"phpfpm-ubuntu": {
		Title:   "PHP (Ondřej Surý's PPA)",
		Keys:    map[string]string{"https://keyserver.ubuntu.com/pks/lookup?op=get&search=0x14AA40EC0831756756D7F66C4F4EA0AAE5267A6C": "14AA40EC0831756756D7F66C4F4EA0AAE5267A6C"},
		Source:  "https://ppa.launchpadcontent.net/ondrej/php/ubuntu {codename} main",
		Keyring: "/etc/apt/keyrings/own-php.gpg",
		List:    "/etc/apt/sources.list.d/own-php.list",
	},
	"cloudflare": {
		Title:   "Cloudflare",
		Keys:    map[string]string{"https://pkg.cloudflare.com/cloudflare-public-v2.gpg": "CC94B39C77AE7342A68B89628A682D308D4E5E73"},
		Source:  "https://pkg.cloudflare.com/cloudflared any main",
		Keyring: "/etc/apt/keyrings/own-cloudflare.gpg",
		List:    "/etc/apt/sources.list.d/own-cloudflare.list",
	},
}

// SupportedCodenames are the systems Project OWN installs on.
var SupportedCodenames = map[string]string{
	"trixie":   "Debian 13",
	"bookworm": "Debian 12",
	"resolute": "Ubuntu 26.04",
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

// ensureRepo adds an outside repository if it isn't there yet. It reports
// whether anything changed (so the package lists need refreshing).
func ensureRepo(ctx context.Context, name string, log *logBuf) (bool, error) {
	if name == "phpfpm" { // PHP-FPM: Ondřej Surý's repository for Debian, his PPA for Ubuntu
		name = "phpfpm-" + OSRelease()["ID"]
	}
	repo, ok := aptRepos[name]
	if !ok {
		return false, fmt.Errorf("unknown package repository %q", name)
	}
	osr := OSRelease()
	codename, distro := osr["VERSION_CODENAME"], osr["ID"]
	if _, ok := SupportedCodenames[codename]; !ok {
		return false, fmt.Errorf("this system (%q) isn't supported; use Debian 12/13 or Ubuntu 22.04/24.04/26.04", codename)
	}
	fill := strings.NewReplacer("{codename}", codename, "{distro}", distro).Replace
	want := fmt.Sprintf("# Added by Project OWN\ndeb [signed-by=%s] %s\n", repo.Keyring, fill(repo.Source))
	if b, err := os.ReadFile(repo.List); err == nil && string(b) == want {
		if _, err := os.Stat(repo.Keyring); err == nil {
			return false, nil
		}
	}
	log.Printf("Adding %s's package repository for %s", repo.Title, SupportedCodenames[codename])
	var keyring bytes.Buffer
	client := &http.Client{Timeout: 30 * time.Second}
	for rawURL, fpr := range repo.Keys {
		url := fill(rawURL)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		resp, err := client.Do(req)
		if err != nil {
			return false, fmt.Errorf("couldn't download %s's signing key: %w", repo.Title, err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 {
			return false, fmt.Errorf("couldn't download %s's signing key (HTTP %d)", repo.Title, resp.StatusCode)
		}
		if body, err = dearmor(body); err != nil {
			return false, fmt.Errorf("%s's signing key couldn't be read: %w", repo.Title, err)
		}
		got, err := primaryFingerprint(body)
		if err != nil {
			return false, fmt.Errorf("%s's signing key couldn't be read: %w", repo.Title, err)
		}
		if got != fpr {
			return false, fmt.Errorf("%s's signing key has an unexpected fingerprint (%s); refusing to trust it", repo.Title, got)
		}
		keyring.Write(body)
	}
	if err := os.MkdirAll("/etc/apt/keyrings", 0o755); err != nil {
		return false, err
	}
	if err := writeFileAtomic(repo.Keyring, keyring.Bytes(), 0o644); err != nil {
		return false, err
	}
	return true, writeFileAtomic(repo.List, []byte(want), 0o644)
}

// aptGet runs apt-get, waiting (up to 10 minutes) while something else holds
// the package lock, such as automatic security updates on a fresh server.
func aptGet(ctx context.Context, timeout time.Duration, log *logBuf, args ...string) (sysx.Result, error) {
	full := append([]string{"-o", "DPkg::Lock::Timeout=600"}, args...)
	deadline := time.Now().Add(10 * time.Minute)
	for {
		r, err := sysx.Run(ctx, timeout, nil, "apt-get", full...)
		locked := err != nil && (strings.Contains(r.Output, "Could not get lock") || strings.Contains(r.Output, "Unable to lock"))
		if !locked || time.Now().After(deadline) || ctx.Err() != nil {
			return r, err
		}
		if log != nil {
			log.Printf("Waiting for another package install to finish (often automatic security updates)")
		}
		time.Sleep(10 * time.Second)
	}
}

// aptTool installs a small package something else needs, such as bzip2,
// waiting for automatic updates to finish and refreshing the package lists if
// they're too old to have it.
func aptTool(ctx context.Context, name string, log *logBuf) error {
	log.Printf("Installing %s", name)
	args := []string{"install", "-y", "-q", "--no-install-recommends", name}
	r, err := aptGet(ctx, 10*time.Minute, log, args...)
	if err == nil {
		return nil
	}
	if err := aptUpdate(ctx, log); err != nil {
		return errors.New("the package lists couldn't be refreshed")
	}
	if r, err = aptGet(ctx, 10*time.Minute, log, args...); err != nil {
		return errors.New(sysx.Tail(r.Output, 3))
	}
	return nil
}

func aptUpdate(ctx context.Context, log *logBuf) error {
	log.Printf("Refreshing the package lists")
	r, err := aptGet(ctx, 5*time.Minute, log, "update", "-q")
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
	return installPackagesFor(ctx, names, activeWeb(), log)
}

// installPackagesFor installs packages for a web server: with Nginx or
// Apache, PHP is the PHP-FPM build and needs that server.
func installPackagesFor(ctx context.Context, names []string, web string, log *logBuf) error {
	all, err := pkgs.WithRequirementsFor(names, web)
	if err != nil {
		return err
	}
	var repos []string
	for _, n := range all {
		p, _ := pkgs.Get(n)
		p = p.For(web)
		if p.Repo != "" && !contains(repos, p.Repo) {
			repos = append(repos, p.Repo)
		}
	}
	for _, rp := range repos {
		if _, err := ensureRepo(ctx, rp, log); err != nil {
			return err
		}
	}
	if err := aptUpdate(ctx, log); err != nil {
		return err
	}
	var apt, services []string
	for _, n := range all {
		p, _ := pkgs.Get(n)
		p = p.For(web)
		names, svcs, alt := aptFor(ctx, p)
		if alt {
			log.Printf("%s isn't packaged for this system yet, so %s is installed instead (it works the same way)", p.Title, p.AltTitle)
		}
		// Such as PHP 8.1 on Ubuntu 26.04, which LiteSpeed doesn't build.
		if len(names) > 0 && !installed(ctx, names[0]) && !aptAvailable(ctx, names[0]) {
			return fmt.Errorf("%s isn't available for %s; choose another version, or another package", p.Title, OSRelease()["PRETTY_NAME"])
		}
		apt = append(apt, names...)
		services = append(services, svcs...)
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
	r, err := aptGet(ctx, 20*time.Minute, log, args...)
	log.Raw(r.Output)
	if err != nil {
		return err
	}
	if contains(all, "valkey") {
		os.Remove(storeOwns) // Valkey is chosen now: it's no longer only the spam filter's
	}
	for _, s := range services {
		if s == "lsws" {
			s = olsUnit() // lshttpd on Ubuntu
		}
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
	if err := beforeRemove(ctx, name, log); err != nil {
		return err
	}
	names := p.Apt
	if len(p.Alt) > 0 && allInstalled(ctx, p.Alt) {
		names = p.Alt
	}
	names, kept := removable(ctx, names)
	for _, k := range kept {
		log.Printf("Keeping %s: other installed software needs it", k)
	}
	if len(names) == 0 {
		return fmt.Errorf("%s can't be removed: other installed software needs all of it", p.Title)
	}
	log.Printf("Removing %s", p.Title)
	args := append([]string{"remove", "-y", "-q"}, names...)
	r, err := aptGet(ctx, 10*time.Minute, log, args...)
	log.Raw(r.Output)
	return err
}

// removable splits a package's Debian packages into those apt can remove
// without taking anything else along, and those other software needs. On
// Debian 13, for one, Dovecot itself depends on dovecot-sieve, so removing
// the spam filter must leave it, or the whole mail server would go too.
func removable(ctx context.Context, names []string) (remove, keep []string) {
	ours := map[string]bool{}
	for _, n := range names {
		ours[n] = true
	}
	for _, n := range names {
		if !installed(ctx, n) {
			continue
		}
		r, err := sysx.Run(ctx, time.Minute, nil, "apt-get", "-s", "remove", n)
		if err != nil {
			keep = append(keep, n)
			continue
		}
		if others := alsoRemoved(r.Output, ours); len(others) > 0 {
			keep = append(keep, n)
		} else {
			remove = append(remove, n)
		}
	}
	return remove, keep
}

// alsoRemoved lists the packages a simulated removal (apt-get -s) takes
// away beyond the ones given.
func alsoRemoved(simulation string, ours map[string]bool) []string {
	var out []string
	for _, line := range strings.Split(simulation, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "Remv" && !ours[f[1]] {
			out = append(out, f[1])
		}
	}
	return out
}

// aptFor picks the Debian packages and services for p on this system: its
// usual ones, or its stand-ins where the system doesn't package them yet
// (for example Redis where there's no Valkey). Call it after an apt update.
func aptFor(ctx context.Context, p *pkgs.Package) (names, services []string, alt bool) {
	if len(p.Alt) > 0 && !installed(ctx, p.Apt[0]) && (allInstalled(ctx, p.Alt) || !aptAvailable(ctx, p.Apt[0])) {
		return p.Alt, p.AltServices, true
	}
	return p.Apt, p.Services, false
}

func allInstalled(ctx context.Context, names []string) bool {
	for _, a := range names {
		if !installed(ctx, a) {
			return false
		}
	}
	return len(names) > 0
}

// packageInstalled says whether a package is installed as itself. Valkey
// that the spam filter installed only for its own use doesn't count as the
// Valkey package.
func packageInstalled(ctx context.Context, p *pkgs.Package) bool {
	if p.Name == "valkey" && spamOwnsValkey(ctx) {
		return false
	}
	p = p.For(activeWeb()) // PHP: LiteSpeed's, or PHP-FPM with Nginx or Apache
	return allInstalled(ctx, p.Apt) || (len(p.Alt) > 0 && allInstalled(ctx, p.Alt))
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// afterInstall makes freshly installed software match Project OWN's defaults.
func afterInstall(ctx context.Context, name string, log *logBuf) error {
	switch name {
	case "openlitespeed":
		return olsTakeOver(ctx, log)
	case pkgs.Nginx, pkgs.Apache:
		// Ready for Project OWN's settings; if it's the server in use (chosen
		// when installing), it serves the default site now.
		if err := takeOver(ctx, name, log); err != nil {
			return err
		}
		if activeWeb() == name {
			host, _ := os.Hostname()
			if host == "" || strings.ContainsAny(host, " {};") {
				host = "own"
			}
			// A full restart: the package started it as its own user, and
			// the user it runs as (nobody, set by takeOver) only changes then.
			sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", webUnit(name))
			if r, err := sysx.Run(ctx, 2*time.Minute, nil, "systemctl", "restart", webUnit(name)); err != nil {
				return fmt.Errorf("%s didn't start: %s", pkgs.Title(name), sysx.Tail(r.Output, 3))
			}
			return applyWeb(ctx, ols.Config{ServerName: host}, log)
		}
	case "mariadb":
		return mariadbHarden(ctx, log)
	case "postgresql":
		return pgHarden(ctx, log)
	case "mail":
		return mailBase(ctx, log)
	case "valkey":
		tuneValkey(ctx, log)
	case "docker":
		dockerProxy(ctx, log)
	}
	if strings.HasPrefix(name, "php") && tunePHP(ctx, log) {
		restartPHP(ctx)
	}
	return nil
}
