// Package cpanel reads a cPanel account backup (cpmove-USER.tar.gz, or a
// "full backup" backup-DATE_USER.tar.gz): its domains and their folders, its
// databases, and its database users with their password hashes, so the
// account can be brought over to Project OWN.
package cpanel

import (
	"bufio"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/projectownhq/own/internal/mail"
	"github.com/projectownhq/own/internal/validate"
)

// Account is what an account backup holds that Project OWN brings over.
type Account struct {
	User       string   `json:"user"`
	Home       string   `json:"home"` // the account's home folder on the old server, such as /home/acme
	MainDomain string   `json:"mainDomain"`
	Domains    []Domain `json:"domains"`
	Databases  []string `json:"databases"`
	DBUsers    []DBUser `json:"dbUsers"`
	Mailboxes  int      `json:"mailboxes"` // email accounts
	// Email accounts and forwarders, when the backup has their files.
	MailAccounts []MailAccount `json:"mailAccounts,omitempty"`
	Forwards     []Forward     `json:"forwards,omitempty"`
	Skipped      []string      `json:"skipped,omitempty"`
}

// Domain becomes a site.
type Domain struct {
	Name       string   `json:"name"`
	Aliases    []string `json:"aliases,omitempty"`
	DocRoot    string   `json:"docRoot"`              // its folder, relative to the home folder
	Kind       string   `json:"kind"`                 // main, addon or sub
	PHPVersion string   `json:"phpVersion,omitempty"` // such as 8.1, when cPanel recorded one
}

// DBUser is a database user with its password hash.
type DBUser struct {
	Name      string   `json:"name"`
	Hash      string   `json:"-"` // a mysql_native_password hash, or "" when it can't come over
	Databases []string `json:"databases"`
	NeedsPass bool     `json:"needsPassword,omitempty"` // its password is stored in a form MariaDB can't take
}

var (
	nativeHashRe = regexp.MustCompile(`^\*[0-9A-F]{40}$`)
	// GRANT USAGE ON *.* TO 'u'@'localhost' IDENTIFIED BY PASSWORD '*HASH'
	grantPassRe = regexp.MustCompile("(?i)TO\\s+'([^']+)'@'([^']*)'\\s+IDENTIFIED\\s+BY\\s+PASSWORD\\s+'([^']+)'")
	// CREATE USER / ALTER USER 'u'@'h' IDENTIFIED WITH 'plugin' AS 'hash'
	createUserRe = regexp.MustCompile("(?i)(?:CREATE|ALTER)\\s+USER\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?'([^']+)'@'([^']*)'\\s+IDENTIFIED\\s+(?:WITH\\s+'?([a-z0-9_]+)'?\\s+)?(?:AS|BY\\s+PASSWORD)\\s+'([^']+)'")
	// GRANT ALL PRIVILEGES ON `db`.* TO 'u'@'h'
	grantDBRe = regexp.MustCompile("(?i)GRANT\\s+.+?\\s+ON\\s+`([^`]+)`\\.\\*\\s+TO\\s+'([^']+)'@'([^']*)'")
	eaPHPRe   = regexp.MustCompile(`^(?:ea-|alt-)?php(\d)(\d)$`)
)

// parseYAML reads the simple YAML cPanel writes in its userdata files: top
// level "key: value", and under a key either "  - item" lists or
// "  key: value" maps. It's all this package needs.
func parseYAML(text string) (scalars map[string]string, lists map[string][]string, maps map[string]map[string]string) {
	scalars, lists, maps = map[string]string{}, map[string][]string{}, map[string]map[string]string{}
	var current string
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), " \r")
		if line == "" || line == "---" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		t := strings.TrimSpace(line)
		switch {
		case indented && strings.HasPrefix(t, "- ") && current != "":
			lists[current] = append(lists[current], unquote(strings.TrimSpace(t[2:])))
		case indented && current != "":
			if k, v, ok := strings.Cut(t, ":"); ok {
				if maps[current] == nil {
					maps[current] = map[string]string{}
				}
				maps[current][unquote(strings.TrimSpace(k))] = unquote(strings.TrimSpace(v))
			}
		case !indented:
			k, v, ok := strings.Cut(t, ":")
			if !ok {
				continue
			}
			current = strings.TrimSpace(k)
			if v = strings.TrimSpace(v); v != "" && v != "{}" && v != "[]" {
				scalars[current] = unquote(v)
			}
		}
	}
	return
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '\'' && s[len(s)-1] == '\'' || s[0] == '"' && s[len(s)-1] == '"') {
		return s[1 : len(s)-1]
	}
	return s
}

// PHPVersion turns cPanel's name for a PHP version (ea-php81) into ours (8.1).
func PHPVersion(name string) string {
	if m := eaPHPRe.FindStringSubmatch(strings.TrimSpace(name)); m != nil {
		return m[1] + "." + m[2]
	}
	return ""
}

// Files gives Parse what it needs from the backup, by path inside it:
// "userdata/main", "userdata/<domain>", "mysql.sql", and the names of the
// database dumps in mysql/.
type Files struct {
	Userdata  map[string]string    // file name under userdata/ -> contents
	Grants    string               // mysql.sql
	Dumps     []string             // database names with a dump in mysql/
	Mail      map[string]MailFiles // by domain, when the backup has email files
	Mailboxes int
}

// Parse works out the account from its backup's files.
func Parse(f Files) (*Account, error) {
	main, ok := f.Userdata["main"]
	if !ok {
		return nil, fmt.Errorf("this isn't a cPanel account backup: it has no userdata/main")
	}
	scal, lists, maps := parseYAML(main)
	a := &Account{MainDomain: strings.ToLower(scal["main_domain"]), Mailboxes: f.Mailboxes}
	if a.MainDomain == "" {
		return nil, fmt.Errorf("the backup doesn't say which domain is the account's main one")
	}
	// A domain's own file says where its folder is.
	domainFile := func(name string) (docroot, home, php string, aliases []string) {
		s, _, _ := parseYAML(f.Userdata[name])
		docroot, home, php = s["documentroot"], s["homedir"], PHPVersion(s["phpversion"])
		for _, al := range strings.Fields(s["serveralias"]) {
			if al == "www."+name {
				aliases = append(aliases, al)
			}
		}
		if a.User == "" {
			a.User = s["user"]
		}
		return
	}
	docroot, home, php, aliases := domainFile(a.MainDomain)
	a.Home = home
	if a.Home == "" && docroot != "" {
		a.Home = path.Dir(docroot)
	}
	rel := func(dr string) (string, bool) {
		dr = path.Clean(dr)
		if a.Home == "" || !strings.HasPrefix(dr, a.Home+"/") {
			return "", false
		}
		r := strings.TrimPrefix(dr, a.Home+"/")
		if r == "" || strings.HasPrefix(r, "..") {
			return "", false
		}
		return r, true
	}
	add := func(name, kind, dr, php string, aliases []string) {
		name = strings.ToLower(name)
		if validate.Domain(name) != nil {
			a.Skipped = append(a.Skipped, name+": not a domain name Project OWN can use")
			return
		}
		r, ok := rel(dr)
		if !ok {
			a.Skipped = append(a.Skipped, name+": its folder is outside the account's home")
			return
		}
		a.Domains = append(a.Domains, Domain{Name: name, Aliases: aliases, DocRoot: r, Kind: kind, PHPVersion: php})
	}
	for _, parked := range lists["parked_domains"] {
		if validate.Domain(strings.ToLower(parked)) == nil {
			aliases = append(aliases, strings.ToLower(parked))
		}
	}
	add(a.MainDomain, "main", docroot, php, aliases)
	// Addon domains point at a sub domain, whose file holds the folder.
	backing := map[string]bool{}
	addons := maps["addon_domains"]
	names := make([]string, 0, len(addons))
	for n := range addons {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, addon := range names {
		sub := addons[addon]
		backing[strings.ToLower(sub)] = true
		dr, _, php, _ := domainFile(sub)
		add(addon, "addon", dr, php, []string{"www." + strings.ToLower(addon)})
	}
	for _, sub := range lists["sub_domains"] {
		if backing[strings.ToLower(sub)] {
			continue // only there to hold an addon domain
		}
		dr, _, php, al := domainFile(sub)
		add(sub, "sub", dr, php, al)
	}
	a.DBUsers, a.Databases = parseGrants(f.Grants, f.Dumps)
	if f.Mail != nil {
		doms := make([]string, 0, len(f.Mail))
		for d := range f.Mail {
			doms = append(doms, d)
		}
		sort.Strings(doms)
		for _, d := range doms {
			accts, fwds := ParseMail(d, f.Mail[d])
			a.MailAccounts = append(a.MailAccounts, accts...)
			a.Forwards = append(a.Forwards, fwds...)
		}
		a.Mailboxes = len(a.MailAccounts)
	}
	return a, nil
}

// MailFiles are one domain's email files in the backup: homedir/etc/DOMAIN/
// passwd, shadow and quota, and va/DOMAIN (its forwarders).
type MailFiles struct {
	Passwd, Shadow, Quota, VA string
}

// MailAccount is an email account, with its password hash in Dovecot's
// form when it can come over.
type MailAccount struct {
	Address   string `json:"address"`
	Hash      string `json:"-"`
	QuotaMB   int    `json:"quotaMb,omitempty"`
	NeedsPass bool   `json:"needsPassword,omitempty"` // its hash is of a kind Project OWN doesn't take
}

// Forward is one of cPanel's forwarders.
type Forward struct {
	Address string   `json:"address"`
	To      []string `json:"to"`
}

// dovecotHash turns a crypt(3) hash from cPanel's shadow file into Dovecot's
// form, or "" when it's a kind not taken (such as MD5-CRYPT).
func dovecotHash(h string) string {
	var out string
	switch {
	case strings.HasPrefix(h, "$6$"):
		out = "{SHA512-CRYPT}" + h
	case strings.HasPrefix(h, "$5$"):
		out = "{SHA256-CRYPT}" + h
	case strings.HasPrefix(h, "$2y$"), strings.HasPrefix(h, "$2a$"), strings.HasPrefix(h, "$2b$"):
		out = "{BLF-CRYPT}" + h
	}
	if out != "" && mail.ValidHash(out) {
		return out
	}
	return ""
}

// ParseMail reads a domain's email accounts and forwarders.
func ParseMail(domain string, m MailFiles) ([]MailAccount, []Forward) {
	domain = strings.ToLower(domain)
	if validate.Domain(domain) != nil {
		return nil, nil
	}
	fields := func(text string) map[string][]string {
		out := map[string][]string{}
		for _, line := range strings.Split(text, "\n") {
			f := strings.Split(strings.TrimSpace(line), ":")
			if len(f) >= 2 && f[0] != "" {
				out[strings.ToLower(f[0])] = f[1:]
			}
		}
		return out
	}
	hashes, quotas := fields(m.Shadow), fields(m.Quota)
	var accts []MailAccount
	for _, line := range strings.Split(m.Passwd, "\n") {
		local, _, _ := strings.Cut(strings.TrimSpace(line), ":")
		addr, err := mail.Address(local + "@" + domain)
		if local == "" || err != nil {
			continue
		}
		a := MailAccount{Address: addr}
		if h := hashes[strings.ToLower(local)]; len(h) > 0 {
			a.Hash = dovecotHash(h[0])
		}
		a.NeedsPass = a.Hash == ""
		if q := quotas[strings.ToLower(local)]; len(q) > 0 {
			var bytes int64
			fmt.Sscan(q[0], &bytes)
			if bytes > 0 {
				a.QuotaMB = int((bytes + 1<<20 - 1) >> 20)
			}
		}
		accts = append(accts, a)
	}
	// va/DOMAIN: "address: target, target". Catch-alls (*), refusals
	// (:fail:, :blackhole:), pipes and files aren't brought over.
	var fwds []Forward
	for _, line := range strings.Split(m.VA, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		addr, err := mail.Address(strings.TrimSpace(k))
		if !ok || err != nil || !strings.HasSuffix(addr, "@"+domain) {
			continue
		}
		var to []string
		for _, t := range strings.Split(v, ",") {
			if x, err := mail.Address(strings.Trim(strings.TrimSpace(t), `"`)); err == nil && x != addr {
				to = append(to, x)
			}
		}
		if len(to) > 0 {
			fwds = append(fwds, Forward{Address: addr, To: to})
		}
	}
	return accts, fwds
}

// parseGrants reads mysql.sql: each user's password hash and databases.
// Users for other hosts than localhost are the same people; one entry each.
func parseGrants(grants string, dumps []string) ([]DBUser, []string) {
	users := map[string]*DBUser{}
	get := func(name string) *DBUser {
		if users[name] == nil {
			users[name] = &DBUser{Name: name}
		}
		return users[name]
	}
	setHash := func(u *DBUser, plugin, hash string) {
		if u.Hash != "" {
			return
		}
		if (plugin == "" || strings.EqualFold(plugin, "mysql_native_password")) && nativeHashRe.MatchString(hash) {
			u.Hash, u.NeedsPass = hash, false
		} else {
			u.NeedsPass = true
		}
	}
	for _, line := range strings.Split(grants, ";") {
		line = strings.TrimSpace(strings.ReplaceAll(line, "\n", " "))
		if m := grantPassRe.FindStringSubmatch(line); m != nil {
			setHash(get(m[1]), "", m[3])
		}
		if m := createUserRe.FindStringSubmatch(line); m != nil {
			setHash(get(m[1]), m[3], m[4])
		}
		if m := grantDBRe.FindStringSubmatch(line); m != nil {
			db := strings.ReplaceAll(m[1], `\_`, "_")
			db = strings.ReplaceAll(db, `\%`, "%")
			u := get(m[2])
			if !contains(u.Databases, db) && !strings.ContainsAny(db, "%*") {
				u.Databases = append(u.Databases, db)
			}
		}
	}
	var out []DBUser
	for _, u := range users {
		if validate.DBName(u.Name) != nil || len(u.Name) > 32 {
			continue // cPanel's own system users and anything we can't name
		}
		sort.Strings(u.Databases)
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	var dbs []string
	for _, d := range dumps {
		if validate.DBName(d) == nil {
			dbs = append(dbs, d)
		}
	}
	sort.Strings(dbs)
	return out, dbs
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// wpDBRe finds a WordPress site's database name in its wp-config.php.
var wpDBRe = regexp.MustCompile(`define\(\s*['"]DB_NAME['"]\s*,\s*['"]([a-z0-9_]+)['"]\s*\)`)

// WordPressDB returns the database a wp-config.php names, or "".
func WordPressDB(wpConfig string) string {
	if m := wpDBRe.FindStringSubmatch(wpConfig); m != nil {
		return m[1]
	}
	return ""
}

// ParseGrants reads just the database users (with their password hashes)
// from a backup's mysql.sql.
func ParseGrants(grants string) []DBUser {
	users, _ := parseGrants(grants, nil)
	return users
}
