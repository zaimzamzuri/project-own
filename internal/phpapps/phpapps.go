// Package phpapps is the one-click PHP apps: popular PHP software installed
// straight into a PHP site, the way Softaculous does on cPanel, but open
// and checked. Each app is its official release, pinned to the SHA-256 of
// the file by the app list (package applist), which can bring newer
// versions between Project OWN's own releases. Most install completely from
// the command line, with a database and an admin account made for you; a
// few are set up with their database and finished in the browser.
package phpapps

import (
	"fmt"
	"sort"

	"github.com/projectownhq/own/internal/applist"
)

// Build is an app's pinned release.
type Build = applist.PHPBuild

// App is one PHP app.
type App struct {
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Category    string `json:"category"`
	Homepage    string `json:"homepage"`
	Version     string `json:"version"`
	// Finish is "here" for apps installed completely, or "browser" for
	// apps whose own installer runs on first visit.
	Finish string `json:"finish"`
	// MinPHP is the oldest PHP it runs on: the one here, or a newer one that
	// the app list says its version needs.
	MinPHP string `json:"minPhp"`
	// SignIn is "email" for an app whose admin signs in with the email
	// address given, rather than the user name admin.
	SignIn string `json:"signIn,omitempty"`
	// TitleLabel is what the app calls the title ("Store name"); "Site
	// title" when empty.
	TitleLabel string `json:"titleLabel,omitempty"`
	Format     string `json:"-"` // tar.gz, tar.bz2, zip
	Strip      int    `json:"-"` // leading folders to drop when unpacking
}

var apps = []App{
	{Name: "wordpress", Title: "WordPress", Category: "Websites and blogs", Homepage: "https://wordpress.org", Finish: "here", MinPHP: "8.1", Format: "tar.gz", Strip: 1,
		Description: "The world's most used site builder and blog, with thousands of themes and plugins."},
	{Name: "joomla", Title: "Joomla", Category: "Websites and blogs", Homepage: "https://www.joomla.org", Finish: "here", MinPHP: "8.3", Format: "tar.gz", Strip: 0,
		Description: "A flexible content management system for sites with many pages, users and languages."},
	{Name: "drupal", Title: "Drupal", Category: "Websites and blogs", Homepage: "https://www.drupal.org", Finish: "browser", MinPHP: "8.3", Format: "tar.gz", Strip: 1,
		Description: "A content management system for large and structured sites. Finish its setup in the browser; its database is ready."},
	{Name: "mediawiki", Title: "MediaWiki", Category: "Wikis and knowledge", Homepage: "https://www.mediawiki.org", Finish: "here", MinPHP: "8.3", Format: "tar.gz", Strip: 1,
		Description: "The wiki behind Wikipedia: pages anyone you allow can edit, with history and search."},
	{Name: "nextcloud", Title: "Nextcloud", Category: "Files", Homepage: "https://nextcloud.com", Finish: "here", MinPHP: "8.3", Format: "tar.bz2", Strip: 1,
		Description: "Files, calendar and contacts in sync across your devices, here in the site itself (not Docker)."},
	{Name: "matomo", Title: "Matomo", Category: "Analytics", Homepage: "https://matomo.org", Finish: "browser", MinPHP: "8.2", Format: "zip", Strip: 1,
		Description: "Website analytics you own, like Google Analytics but on your server. Finish its setup in the browser; its database is ready."},
	{Name: "venturi", Title: "Venturi", Category: "Shops and checkout", Homepage: "https://zaimzamzuri.my/venturi/", Finish: "here", MinPHP: "8.3", Format: "zip", Strip: 1,
		SignIn: "email", TitleLabel: "Store name",
		Description: "Sales funnels and checkout: sales pages that open fast, order bumps and one-click upsells, cash on delivery and local payment methods, and every sale counted for your Meta and TikTok ads."},
}

// at is the app at the version the list has.
func (a App) at(b Build) App {
	a.Version = b.Version
	if b.MinPHP != "" && applist.Newer(a.MinPHP, b.MinPHP) {
		a.MinPHP = b.MinPHP
	}
	return a
}

// All lists the apps by title, each at the version it installs now.
func All() []App {
	l := applist.Current()
	out := make([]App, 0, len(apps))
	for _, a := range apps {
		if b, ok := l.PHPBuild(a.Name); ok {
			out = append(out, a.at(b))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	return out
}

// Get returns an app and its build.
func Get(name string) (App, Build, error) {
	for _, a := range apps {
		if a.Name == name {
			b, ok := applist.Current().PHPBuild(name)
			if !ok {
				return App{}, Build{}, fmt.Errorf("%s has no release pinned", a.Title)
			}
			return a.at(b), b, nil
		}
	}
	return App{}, Build{}, fmt.Errorf("there's no PHP app called %q", name)
}

// WPCLI is the pinned wp-cli, which installs WordPress.
func WPCLI() Build {
	b, _ := applist.Current().PHPBuild("wp-cli")
	return b
}
