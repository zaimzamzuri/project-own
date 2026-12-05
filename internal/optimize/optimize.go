// Package optimize lists what a PHP site's Optimize card offers: each item
// says what it does and what it costs, so the owner can decide, and the
// recommended ones are safe to turn on for any site of that kind.
//
// What every site and the server get without asking (OPcache, session
// clean-up, browser caching of scripts and fonts, MariaDB and Valkey sized
// to the server) is in package ols and the helper; these are the choices.
package optimize

// Item is one thing a site's Optimize card can turn on or run.
type Item struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Why says what it does, in a sentence or two.
	Why string `json:"why"`
	// TradeOff says what it costs or breaks, if anything.
	TradeOff string `json:"tradeOff,omitempty"`
	// Kind is "switch" (on or off), "action" (runs once) or "info" (a
	// measurement, with advice).
	Kind string `json:"kind"`
	// Recommended items are turned on by "Apply recommended", and for
	// one-click installs of the app.
	Recommended bool `json:"recommended"`
	// Apps it's for: "php" is any PHP site, the others are PHP apps.
	Apps []string `json:"-"`
	// Web items are settings of the web server (package ols), changed by the
	// panel; the others are changed in the app, by the helper.
	Web bool `json:"-"`
}

// Items, in the order the card shows them.
var Items = []Item{
	// WordPress
	{ID: "wp-cache", Title: "Page cache (LiteSpeed Cache)", Kind: "switch", Recommended: true, Apps: []string{"wordpress"},
		Why:      "Visitors get pages the web server saved, without starting PHP or asking the database: the biggest speed-up for a WordPress site. Installs the official LiteSpeed Cache plugin, checked against WordPress.org's checksums.",
		TradeOff: "Its extra page optimizations (CSS and JavaScript minifying, image services) stay off: turn them on in the plugin only if you test your site after. Not used if another cache plugin is active."},
	{ID: "wp-cron", Title: "Background jobs on a timer", Kind: "switch", Recommended: true, Apps: []string{"wordpress"},
		Why: "Runs WordPress's scheduled jobs (scheduled posts, update checks, plugin tasks) every 5 minutes from the server, instead of during visitors' page loads. With a page cache, visits no longer start them at all, so quiet sites need this."},
	{ID: "wp-file-edit", Title: "No code editing in wp-admin", Kind: "switch", Recommended: true, Apps: []string{"wordpress"},
		Why:      "Turns off the theme and plugin file editors, so a stolen admin password can't be used to put code on the site.",
		TradeOff: "Edit code over SFTP or Git instead. Installing and updating plugins still works."},
	{ID: "wp-revisions", Title: "Keep 10 revisions of each post", Kind: "switch", Recommended: true, Apps: []string{"wordpress"},
		Why: "WordPress keeps every saved version of every post forever, which slowly bloats the database. Ten is plenty to undo mistakes."},
	{ID: "wp-pingbacks", Title: "No pingbacks", Kind: "switch", Recommended: true, Apps: []string{"wordpress"},
		Why:      "Pingbacks are almost all spam today, and other sites can use them to make yours send requests.",
		TradeOff: "Other blogs linking to yours won't show up as comments."},
	{ID: "wp-xmlrpc", Title: "Turn off XML-RPC", Kind: "switch", Web: true, Apps: []string{"wordpress"},
		Why:      "Closes xmlrpc.php at the web server, an old remote-control door that password guessers and pingback floods aim at.",
		TradeOff: "Jetpack, some versions of the WordPress mobile app and old publishing tools need it: leave it on if you use them."},
	{ID: "wp-transients", Title: "Clear expired temporary data", Kind: "action", Recommended: true, Apps: []string{"wordpress"},
		Why: "Deletes cached values (transients) that have expired but are still in the database."},
	{ID: "wp-cleanup", Title: "Empty spam, trash and old revisions", Kind: "action", Apps: []string{"wordpress"},
		Why:      "Deletes spam and binned comments, binned posts and pages, and all saved revisions, for a smaller, faster database.",
		TradeOff: "This can't be undone in WordPress, so the site is backed up first."},
	{ID: "wp-autoload", Title: "Settings loaded on every page", Kind: "info", Apps: []string{"wordpress"},
		Why: "WordPress loads its \"autoloaded\" settings on every page. Above about 800 KB they slow every page down, usually because of a plugin that's gone or stores too much."},

	// Nextcloud
	{ID: "nc-cron", Title: "Background jobs on a timer", Kind: "switch", Recommended: true, Apps: []string{"nextcloud"},
		Why: "Runs Nextcloud's background jobs (clean-ups, previews, notifications) every 5 minutes from the server, as Nextcloud recommends, instead of when someone has a page open."},
	{ID: "nc-memory", Title: "512 MB of memory for PHP", Kind: "switch", Recommended: true, Web: true, Apps: []string{"nextcloud"},
		Why: "Nextcloud asks for at least 512 MB; with less, big uploads and some apps fail."},
	{ID: "nc-indices", Title: "Add missing database indices", Kind: "action", Recommended: true, Apps: []string{"nextcloud"},
		Why: "Adds the database indices newer Nextcloud versions expect, which speeds up big folders. Safe to run again."},

	// Matomo
	{ID: "mt-cron", Title: "Make reports on a timer", Kind: "switch", Recommended: true, Apps: []string{"matomo"},
		Why: "Builds Matomo's reports every hour from the server, so opening a dashboard doesn't make you wait while it crunches visits, as Matomo recommends for any site with real traffic."},

	// MediaWiki
	{ID: "mw-cron", Title: "Background jobs on a timer", Kind: "switch", Recommended: true, Apps: []string{"mediawiki"},
		Why: "Runs MediaWiki's job queue (updating links and search after edits) every 5 minutes from the server, instead of during page views."},

	// Venturi
	{ID: "vt-cron", Title: "Background jobs every minute", Kind: "switch", Recommended: true, Apps: []string{"venturi"},
		Why: "Sends Venturi's emails, ad events for Meta and TikTok, webhooks and reminders for unpaid orders every minute from the server, as Venturi asks, instead of only now and then while someone has Studio or the checkout open."},

	// Any PHP site
	{ID: "php-warm", Title: "Keep PHP ready between visits", Kind: "switch", Web: true, Apps: []string{"php", "wordpress", "nextcloud", "matomo", "mediawiki", "joomla", "drupal", "venturi"},
		Why:      "Keeps the site's PHP, and its compiled code, for 10 minutes after the last visit instead of 1, so the next visitor doesn't wait for PHP to start and compile again.",
		TradeOff: "It holds on to its memory (often 50 to 150 MB) for longer. Best on servers with 2 GB or more."},
}

// Get finds an item.
func Get(id string) (Item, bool) {
	for _, it := range Items {
		if it.ID == id {
			return it, true
		}
	}
	return Item{}, false
}

// For lists the items for an app ("php" for a PHP site with none).
func For(app string) []Item {
	var out []Item
	for _, it := range Items {
		for _, a := range it.Apps {
			if a == app {
				out = append(out, it)
				break
			}
		}
	}
	return out
}

// CronOf is the background-jobs switch's app, if the item is one.
func CronOf(id string) string {
	return map[string]string{"wp-cron": "wordpress", "nc-cron": "nextcloud", "mt-cron": "matomo", "mw-cron": "mediawiki", "vt-cron": "venturi"}[id]
}
