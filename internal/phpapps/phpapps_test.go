package phpapps

import (
	"strings"
	"testing"

	"github.com/projectownhq/own/internal/applist"
)

func TestApps(t *testing.T) {
	defer applist.Use(applist.Builtin())()
	if len(All()) != len(apps) {
		t.Error("an app has no release pinned in the list built in")
	}
	if WPCLI().URL == "" {
		t.Error("no wp-cli")
	}
	for _, a := range All() {
		if a.Finish != "here" && a.Finish != "browser" {
			t.Errorf("%s: finish %q", a.Name, a.Finish)
		}
		if a.SignIn != "" && (a.SignIn != "email" || a.Finish != "here") {
			t.Errorf("%s: sign in %q", a.Name, a.SignIn)
		}
		if _, b, err := Get(a.Name); err != nil || b.Version != a.Version || a.Version == "" {
			t.Errorf("%s: %q and %q, %v", a.Name, a.Version, b.Version, err)
		}
	}
	if v, b, err := Get("venturi"); err != nil || v.Format != "zip" || v.Strip != 1 || !strings.Contains(b.URL, "/venturi-"+b.Version+".zip") {
		t.Errorf("venturi: %+v %+v %v", v, b, err)
	}
	if _, _, err := Get("nope"); err == nil {
		t.Error("an app that doesn't exist")
	}
}

// A newer list's version is the one that installs, and the PHP it needs goes
// up with it, never down.
func TestNewerList(t *testing.T) {
	l := applist.Builtin()
	wp, joomla := l.PHP["wordpress"][0], l.PHP["joomla"][0]
	wp.Version, wp.MinPHP = "9.9", "8.6"
	joomla.MinPHP = "7.0"
	newer := &applist.List{PHP: map[string][]applist.PHPBuild{"wordpress": {wp}, "joomla": {joomla}}}
	defer applist.Use(newer.Over(l))()
	if a, b, err := Get("wordpress"); err != nil || a.Version != "9.9" || b.Version != "9.9" || a.MinPHP != "8.6" {
		t.Errorf("wordpress: %+v %+v %v", a, b, err)
	}
	if a, _, _ := Get("joomla"); a.MinPHP != "8.3" {
		t.Errorf("a list lowered the PHP Joomla needs to %s", a.MinPHP)
	}
	if a, _, _ := Get("matomo"); a.Version != l.PHP["matomo"][0].Version {
		t.Errorf("matomo isn't in the newer list, so its version stays: %s", a.Version)
	}
}
