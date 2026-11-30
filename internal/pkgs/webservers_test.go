package pkgs

import (
	"slices"
	"testing"
)

func TestPHPForWebServers(t *testing.T) {
	p, _ := Get("php8.4")
	if p.For(OpenLiteSpeed) != p || p.For("") != p || p.Repo != "litespeed" {
		t.Error("PHP on OpenLiteSpeed changed")
	}
	f := p.For(Nginx)
	if !slices.Contains(f.Apt, "php8.4-fpm") || !slices.Contains(f.Apt, "php8.4-opcache") || f.Repo != "phpfpm" ||
		!slices.Equal(f.Requires, []string{Nginx}) || !slices.Equal(f.Services, []string{"php8.4-fpm"}) {
		t.Errorf("PHP 8.4 for Nginx: %+v", f)
	}
	if p.Repo != "litespeed" || slices.Contains(p.Apt, "php8.4-fpm") {
		t.Error("For changed the catalogue's own entry")
	}
	if p85, _ := Get("php8.5"); slices.Contains(p85.For(Apache).Apt, "php8.5-opcache") {
		t.Error("PHP 8.5 has OPcache built in")
	}
	if m, _ := Get("mariadb"); m.For(Nginx) != m {
		t.Error("For changed a package that isn't PHP")
	}
	got, err := WithRequirementsFor([]string{"php8.4", "mariadb"}, Apache)
	if err != nil || !slices.Equal(got, []string{Apache, "php8.4", "mariadb"}) {
		t.Errorf("with Apache: %v %v", got, err)
	}
	// a preset names OpenLiteSpeed; with Nginx in use, it means Nginx
	got, _ = WithRequirementsFor([]string{"openlitespeed", "php8.3"}, Nginx)
	if !slices.Equal(got, []string{Nginx, "php8.3"}) {
		t.Errorf("a preset with Nginx: %v", got)
	}
	got, _ = WithRequirementsFor([]string{"php8.3"}, "")
	if !slices.Equal(got, []string{OpenLiteSpeed, "php8.3"}) {
		t.Errorf("by default: %v", got)
	}
}
