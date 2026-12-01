// Package pkgs is the package catalogue: everything the panel can install,
// what each one is for, what it costs in memory and disk, and how it is
// installed. Nothing is installed unless someone picks it.
package pkgs

import (
	"fmt"
	"sort"
	"strings"
)

// Package is one installable building block.
type Package struct {
	Name     string   `json:"name"`
	Title    string   `json:"title"`
	Purpose  string   `json:"purpose"`
	Group    string   `json:"group"` // web, php, database, cache, mail, backup, security, access
	Apt      []string `json:"-"`
	Optional []string `json:"-"` // installed only if the repository has them
	// Alt and AltServices stand in for Apt and Services on systems that
	// don't package Apt[0] yet, such as Redis where there's no Valkey.
	Alt         []string `json:"-"`
	AltServices []string `json:"-"`
	AltTitle    string   `json:"altTitle,omitempty"`
	Repo        string   `json:"repo,omitempty"`
	// Choice marks a web server you can choose instead of OpenLiteSpeed:
	// switched to in Settings, not installed from Packages.
	Choice   bool     `json:"choice,omitempty"`
	Services []string `json:"services,omitempty"`
	Ports    []string `json:"ports,omitempty"`
	Requires []string `json:"requires,omitempty"`
	// Idle memory and disk after install, measured on Debian 13 (x86-64) in
	// the end-to-end test (2026-11-29, 16 cores). Small servers run fewer
	// web server workers and a smaller database buffer, so they use less.
	// Zero means "only uses memory while it's working".
	MemoryMB int `json:"memoryMb"`
	DiskMB   int `json:"diskMb"`
	// MinMemoryMB is the smallest server it's offered on, for packages
	// that need a lot of memory while they work.
	MinMemoryMB int `json:"minMemoryMb,omitempty"`
}

// PHPVersions are the PHP versions offered, newest first.
var PHPVersions = []string{"8.5", "8.4", "8.3", "8.2", "8.1"}

// DefaultPHP is preselected in wizards.
const DefaultPHP = "8.4"

var catalog = map[string]*Package{
	"openlitespeed": {
		Name: "openlitespeed", Title: "OpenLiteSpeed", Group: "web",
		Purpose:  "The web server: serves your sites, handles SSL and forwards traffic to apps.",
		Apt:      []string{"openlitespeed"},
		Repo:     "litespeed",
		Services: []string{"lsws"},
		Ports:    []string{"80/tcp", "443/tcp"},
		MemoryMB: 60, DiskMB: 120,
	},
	"mail": {
		Name: "mail", Title: "Email", Group: "mail",
		Purpose:  "Email for your sites' domains: mailboxes, forwards, and signed mail that arrives. Postfix sends and receives, Dovecot keeps the mailboxes, OpenDKIM signs.",
		Apt:      []string{"postfix", "dovecot-imapd", "dovecot-lmtpd", "opendkim"},
		Services: []string{"postfix", "dovecot", "opendkim"},
		// 25: mail from other servers; 465 and 587: mail apps sending;
		// 993: mail apps reading (IMAP over TLS).
		Ports:    []string{"25/tcp", "465/tcp", "587/tcp", "993/tcp"},
		MemoryMB: 40, DiskMB: 40, // 38 MB idle, measured on Debian 12 (2026-11-30)
	},
	"spam": {
		Name: "spam", Title: "Spam filter (Rspamd)", Group: "mail",
		Purpose:  "Checks the mail that arrives: spam goes to each mailbox's Junk folder and obvious spam is refused. It learns, from mail that is clearly spam or clearly not and from what people move into and out of Junk. Rspamd, with Dovecot's Sieve to file it.",
		Apt:      []string{"rspamd", "dovecot-sieve"},
		Services: []string{"rspamd"},
		Requires: []string{"mail"},
		MemoryMB: 125, DiskMB: 70, MinMemoryMB: 1024, // 99 to 116 MB (PSS) after checking mail, learning included, plus 4 to 5 MB for its store; Debian 12 and 13, Ubuntu 22.04, 24.04 and 26.04 (2026-12-01)
	},
	"mariadb": {
		Name: "mariadb", Title: "MariaDB", Group: "database",
		Purpose:  "Database for WordPress, Laravel and most PHP apps. Listens only inside the server.",
		Apt:      []string{"mariadb-server", "mariadb-client"},
		Services: []string{"mariadb"},
		MemoryMB: 140, DiskMB: 230,
	},
	"postgresql": {
		Name: "postgresql", Title: "PostgreSQL", Group: "database",
		Purpose: "Database for Rails, Django and other apps that prefer it, with what their PostgreSQL drivers build against. Listens only inside the server.",
		Apt:     []string{"postgresql", "postgresql-client"},
		// what apps' PostgreSQL drivers build against: Ruby's pg gem, Python's psycopg2
		Optional: []string{"libpq-dev"},
		Services: []string{"postgresql"},
		MemoryMB: 80, DiskMB: 190, // 78 MB (PSS) idle after the live test with 1 GB of shared buffers (smaller servers get less); 63 MB of its own packages, and LLVM for its query compiler (130 MB) unless something brought it already; Debian 12 (2026-12-01)
	},
	"restic": {
		Name: "restic", Title: "Backups (restic)", Group: "backup",
		Purpose:  "Encrypted snapshot backups. Runs only while a backup runs.",
		Apt:      []string{"restic"},
		MemoryMB: 0, DiskMB: 30,
	},
	"valkey": {
		Name: "valkey", Title: "Valkey cache", Group: "cache",
		Purpose:  "In-memory cache and queues (the open-source fork of Redis). Speeds up WordPress and Laravel.",
		Apt:      []string{"valkey-server"},
		Services: []string{"valkey-server"},
		// Debian 12 and Ubuntu 22.04/24.04 don't package Valkey; Redis
		// speaks the same protocol, so apps can't tell the difference.
		Alt: []string{"redis-server"}, AltServices: []string{"redis-server"}, AltTitle: "Redis",
		MemoryMB: 15, DiskMB: 10,
	},
	"docker": {
		Name: "docker", Title: "Docker", Group: "apps",
		Purpose:  "Runs apps from the app catalogue, such as Immich, Nextcloud and code-server. Installed by itself when you add the first app.",
		Apt:      []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-compose-plugin"},
		Repo:     "docker",
		Services: []string{"docker"},
		MemoryMB: 150, DiskMB: 450,
	},
	"fail2ban": {
		Name: "fail2ban", Title: "fail2ban", Group: "security",
		Purpose:  "Bans addresses that keep guessing passwords: SSH, this panel's sign-in and WordPress login pages. The server itself and your own Tailscale devices are never banned.",
		Apt:      []string{"fail2ban", "python3-systemd"},
		Services: []string{"fail2ban"},
		MemoryMB: 40, DiskMB: 15,
	},
	"nodejs": {
		Name: "nodejs", Title: "Node.js 22", Group: "runtimes",
		Purpose:  "Runs Node.js apps: Express, Next.js, Nuxt, NestJS and the like. Each app runs as its site's own user. Comes with npm.",
		Apt:      []string{"nodejs"},
		Repo:     "nodesource",
		MemoryMB: 0, DiskMB: 200,
	},
	"python": {
		Name: "python", Title: "Python 3", Group: "runtimes",
		Purpose:  "Runs Python apps: Django, Flask, FastAPI and the like. Each site gets its own environment (venv) for its packages.",
		Apt:      []string{"python3", "python3-venv", "python3-pip"},
		MemoryMB: 0, DiskMB: 80,
	},
	"ruby": {
		Name: "ruby", Title: "Ruby", Group: "runtimes",
		Purpose:  "Runs Ruby apps: Rails, Sinatra, Hanami and the like, with Bundler. Each site keeps its gems in its own folder. Comes with the compiler that gems with native parts need.",
		Apt:      []string{"ruby", "ruby-dev", "ruby-bundler", "build-essential", "libyaml-dev", "libssl-dev", "zlib1g-dev", "libffi-dev"},
		MemoryMB: 0, DiskMB: 350,
	},
	"rclone": {
		Name: "rclone", Title: "rclone (offsite copies)", Group: "backup",
		Purpose:  "Copies backups off this server, to S3-compatible storage or to another machine over SFTP. Installed by itself when you set up offsite copies.",
		Apt:      []string{"rclone"},
		MemoryMB: 0, DiskMB: 60,
	},
	"lynis": {
		Name: "lynis", Title: "Lynis (security check-up)", Group: "security",
		Purpose:  "Checks this server's security settings and gives it a score, with a list of what to improve. Runs only when you ask, or weekly if you choose.",
		Apt:      []string{"lynis"},
		MemoryMB: 0, DiskMB: 5,
	},
	"clamav": {
		Name: "clamav", Title: "ClamAV (malware scan)", Group: "security",
		Purpose:  "Scans your sites' files for known malware, such as PHP web shells planted through an old plugin. Its virus definitions update by themselves. A scan needs about 1 GB of memory while it runs.",
		Apt:      []string{"clamav", "clamav-freshclam"},
		Services: []string{"clamav-freshclam"},
		MemoryMB: 25, DiskMB: 400, MinMemoryMB: 2048,
	},
	"tailscale": {
		Name: "tailscale", Title: "Tailscale", Group: "access",
		Purpose:  "Reach this server and its panel from your own laptop and phone, from anywhere, without opening ports. Free for personal use.",
		Apt:      []string{"tailscale"},
		Repo:     "tailscale",
		Services: []string{"tailscaled"},
		Ports:    []string{"41641/udp"}, // direct connections; it works without, just slower
		MemoryMB: 43, DiskMB: 50,
	},
	"cloudflared": {
		Name: "cloudflared", Title: "Cloudflare Tunnel", Group: "access",
		Purpose:  "Put sites online from a home PC or an office network, without opening ports or a fixed IP address. Runs only while a tunnel or share link is on (about 40 MB then).",
		Apt:      []string{"cloudflared"},
		Repo:     "cloudflare",
		MemoryMB: 0, DiskMB: 40,
	},
}

func init() {
	for _, v := range PHPVersions {
		s := strings.ReplaceAll(v, ".", "")
		apt := []string{"lsphp" + s, "lsphp" + s + "-common", "lsphp" + s + "-mysql", "lsphp" + s + "-curl", "lsphp" + s + "-intl"}
		if v < "8.5" {
			// OPcache keeps compiled PHP in memory, so pages don't compile on
			// every visit. From PHP 8.5 it's built in.
			apt = append(apt, "lsphp"+s+"-opcache")
		}
		catalog["php"+v] = &Package{
			Name: "php" + v, Title: "PHP " + v, Group: "php",
			Purpose:  "Runs PHP sites such as WordPress and Laravel. Each site's PHP starts on demand (about 60 MB while busy) and stops when idle.",
			Apt:      apt,
			Optional: []string{"lsphp" + s + "-sqlite3", "lsphp" + s + "-imagick", "lsphp" + s + "-redis", "lsphp" + s + "-pgsql", "lsphp" + s + "-igbinary"},
			Repo:     "litespeed",
			Requires: []string{"openlitespeed"},
			MemoryMB: 0, DiskMB: 60,
		}
	}
}

// Get returns a package by name.
func Get(name string) (*Package, error) {
	p, ok := catalog[name]
	if !ok {
		return nil, fmt.Errorf("there's no package called %q", name)
	}
	return p, nil
}

// All returns every package, sorted by group then name.
func All() []*Package {
	out := make([]*Package, 0, len(catalog))
	for _, p := range catalog {
		out = append(out, p)
	}
	order := map[string]int{"web": 0, "php": 1, "database": 2, "cache": 3, "mail": 4, "backup": 5, "security": 6, "access": 7, "apps": 8}
	sort.Slice(out, func(i, j int) bool {
		if order[out[i].Group] != order[out[j].Group] {
			return order[out[i].Group] < order[out[j].Group]
		}
		return out[i].Name > out[j].Name // newest PHP first
	})
	return out
}

// WithRequirements returns names plus everything they need, dependencies first.
func WithRequirements(names []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	var add func(string) error
	add = func(n string) error {
		if seen[n] {
			return nil
		}
		p, err := Get(n)
		if err != nil {
			return err
		}
		seen[n] = true
		for _, r := range p.Requires {
			if err := add(r); err != nil {
				return err
			}
		}
		out = append(out, n)
		return nil
	}
	for _, n := range names {
		if err := add(n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Preset is a ready-made starting point in the setup wizard.
type Preset struct {
	Name     string   `json:"name"`
	Title    string   `json:"title"`
	Purpose  string   `json:"purpose"`
	Packages []string `json:"packages"`
}

// Presets are offered first; everything can be changed later.
var Presets = []Preset{
	{Name: "wordpress", Title: "WordPress sites", Purpose: "Fast WordPress with OpenLiteSpeed, PHP, MariaDB and a Valkey cache.",
		Packages: []string{"openlitespeed", "php" + DefaultPHP, "mariadb", "valkey", "restic"}},
	{Name: "laravel", Title: "Laravel and PHP apps", Purpose: "OpenLiteSpeed, PHP, MariaDB and Valkey for queues and cache.",
		Packages: []string{"openlitespeed", "php" + DefaultPHP, "mariadb", "valkey", "restic"}},
	{Name: "static", Title: "Static sites", Purpose: "Just the web server, for plain HTML or built front-end sites.",
		Packages: []string{"openlitespeed", "restic"}},
	{Name: "minimal", Title: "Bare minimum", Purpose: "Only the panel. Add packages later, when you need them.",
		Packages: []string{}},
}

// PresetByName returns a preset.
func PresetByName(n string) (Preset, error) {
	for _, p := range Presets {
		if p.Name == n {
			return p, nil
		}
	}
	return Preset{}, fmt.Errorf("there's no preset called %q", n)
}
