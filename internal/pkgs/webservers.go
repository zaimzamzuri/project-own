package pkgs

import "strings"

// Web servers: OpenLiteSpeed unless another is chosen in Settings. The
// panel switches between them; they aren't installed from Packages.
const (
	OpenLiteSpeed = "openlitespeed"
	Nginx         = "nginx"
	Apache        = "apache"
)

func init() {
	catalog[Nginx] = &Package{
		Name: Nginx, Title: "Nginx", Group: "web", Choice: true,
		Purpose:  "A web server you can choose instead of OpenLiteSpeed, in Settings. Each PHP site runs in a PHP-FPM pool of its own, as the site's own user. It doesn't read .htaccess files.",
		Apt:      []string{"nginx"},
		Services: []string{"nginx"},
		Ports:    []string{"80/tcp", "443/tcp"},
		MemoryMB: 10, DiskMB: 5,
	}
	catalog[Apache] = &Package{
		Name: Apache, Title: "Apache", Group: "web", Choice: true,
		Purpose:  "A web server you can choose instead of OpenLiteSpeed, in Settings. It reads .htaccess files; each PHP site runs in a PHP-FPM pool of its own, as the site's own user.",
		Apt:      []string{"apache2"},
		Services: []string{"apache2"},
		Ports:    []string{"80/tcp", "443/tcp"},
		MemoryMB: 25, DiskMB: 10,
	}
}

// Title is a package's name for people, such as "Nginx".
func Title(name string) string {
	if p, err := Get(name); err == nil {
		return p.Title
	}
	return name
}

// IsWebServer says whether name is one of the web servers.
func IsWebServer(name string) bool {
	return name == OpenLiteSpeed || name == Nginx || name == Apache
}

// For is p as it's installed with a web server: with Nginx or Apache, a
// PHP version is the PHP-FPM build (from Ondřej Surý's repository, the
// usual one for several PHP versions on Debian and Ubuntu) instead of
// LiteSpeed's, and it needs that web server.
func (p *Package) For(web string) *Package {
	if p.Group != "php" || web == "" || web == OpenLiteSpeed {
		return p
	}
	v := strings.TrimPrefix(p.Name, "php")
	q := *p
	q.Apt = []string{"php" + v + "-fpm", "php" + v + "-cli", "php" + v + "-common", "php" + v + "-mysql", "php" + v + "-curl",
		"php" + v + "-intl", "php" + v + "-mbstring", "php" + v + "-xml", "php" + v + "-zip", "php" + v + "-gd"}
	if v < "8.5" {
		q.Apt = append(q.Apt, "php"+v+"-opcache")
	}
	q.Optional = []string{"php" + v + "-sqlite3", "php" + v + "-imagick", "php" + v + "-redis", "php" + v + "-pgsql", "php" + v + "-igbinary", "php" + v + "-bcmath"}
	q.Repo = "phpfpm"
	q.Services = []string{"php" + v + "-fpm"}
	q.Requires = []string{web}
	return &q
}

// WithRequirementsFor is WithRequirements with a web server: the web server
// itself is the one in use (OpenLiteSpeed, Nginx or Apache), and PHP is the
// build for it.
func WithRequirementsFor(names []string, web string) ([]string, error) {
	if web == "" {
		web = OpenLiteSpeed
	}
	var out []string
	seen := map[string]bool{}
	var add func(n string) error
	add = func(n string) error {
		if IsWebServer(n) {
			n = web
		}
		if seen[n] {
			return nil
		}
		p, err := Get(n)
		if err != nil {
			return err
		}
		seen[n] = true
		for _, r := range p.For(web).Requires {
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
