package helper

// Staging copies: a site's files and databases copied to another site, its
// staging copy, to try changes on; and pushed back to the live site once
// they're right, a safety snapshot taken first and put back if anything
// fails.
//
// Files go from one site to the other through tar, read as the first site's
// user and written as the second's: root never reads or writes inside a
// site's folder, where the site's own user could swap a folder for a link
// mid-copy. Root only moves the second site's old entries aside first, and
// back if the copy fails. Written as the site's user, in its folder whose
// group is the web server's (set-group-ID), new files and folders take that
// group as everywhere else, with nothing chmod-ed.
//
// Each database is copied with its engine's own dump, into the other
// site's database, whose user has the same password (the same stored hash),
// so the copied settings files only need the database's name and the
// site's address changed, and both are changed as the second site's user.
// A WordPress copy has its address changed inside its database with
// WP-CLI, and a staging copy asks search engines to stay away. A Venturi
// copy has its address changed with Venturi's own command, which publishes
// its pages again with it.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

// stagingDB is one database copied: from one site's to the other's.
type stagingDB struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Engine string `json:"engine"` // mariadb or postgresql
}

type stagingArgs struct {
	From  ols.Site    `json:"from"`
	To    ols.Site    `json:"to"`
	Files bool        `json:"files"`
	DBs   []stagingDB `json:"dbs"`
	// Live is the site the copy is pushed to; when set, To is the live
	// site, a safety snapshot of it is taken first, and it's put back as
	// it was if anything fails. Its databases are To's side of DBs.
	Push bool `json:"push"`
}

// StagingResult is what a copy or a push did.
type StagingResult struct {
	Safety    string   `json:"safetySnapshot,omitempty"`
	WordPress bool     `json:"wordpress,omitempty"`
	Venturi   bool     `json:"venturi,omitempty"`
	Notes     []string `json:"notes,omitempty"`
}

// keptConfigFiles are the files a copy changes the database names and the
// site's address in: where PHP apps keep their settings. So is config.php
// in the site's folder itself, beside public/, where Venturi keeps its.
var keptConfigFiles = []string{".env", ".env.local", ".env.production", "wp-config.php"}

func init() {
	register("staging.copy", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a stagingArgs
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return stagingCopy(ctx, a, log)
	})
}

func (a stagingArgs) check() error {
	if err := a.From.Validate(); err != nil {
		return err
	}
	if err := a.To.Validate(); err != nil {
		return err
	}
	if a.From.ID == a.To.ID || a.From.Domain == a.To.Domain {
		return errors.New("a site can't be copied onto itself")
	}
	for _, d := range a.DBs {
		if validate.DBName(d.From) != nil || validate.DBName(d.To) != nil || d.From == d.To {
			return errors.New("the databases to copy don't look right")
		}
		if d.Engine != "mariadb" && d.Engine != "postgresql" {
			return errors.New("the database can be MariaDB or PostgreSQL")
		}
	}
	return nil
}

func stagingCopy(ctx context.Context, a stagingArgs, log *logBuf) (*StagingResult, error) {
	if err := a.check(); err != nil {
		return nil, err
	}
	// both sites stay still while they're copied; locked in the same order
	// every time, so two copies can't wait on each other
	first, second := a.From.ID, a.To.ID
	if second < first {
		first, second = second, first
	}
	defer lockSite(first)()
	defer lockSite(second)()

	res := &StagingResult{}
	var liveDBs dbLists
	for _, d := range a.DBs {
		if d.Engine == "postgresql" {
			liveDBs.PGDatabases = append(liveDBs.PGDatabases, d.To)
		} else {
			liveDBs.Databases = append(liveDBs.Databases, d.To)
		}
	}
	if a.Push {
		if !fileExists("/usr/bin/restic") {
			return nil, errors.New("pushing to the live site takes a safety snapshot of it first: install Backups (restic) from Packages")
		}
		log.Printf("Taking a safety snapshot of %s first, so this can be undone", a.To.Domain)
		safety, err := backupSite(ctx, backupArgs{Site: a.To, dbLists: liveDBs, Kind: "safety"}, log)
		if err != nil {
			return nil, fmt.Errorf("the safety snapshot failed, so nothing was changed: %w", err)
		}
		res.Safety = safety
	}
	wpBefore := ""
	if a.Push && len(a.DBs) > 0 && isWordPress(a.To) {
		// the live site's own choice about search engines stays
		wpBefore, _ = wpOption(ctx, a.To, "blog_public")
	}
	err := stagingSteps(ctx, a, res, wpBefore, log)
	if err != nil && a.Push {
		log.Printf("The push didn't finish; putting %s back as it was", a.To.Domain)
		what := "all"
		if !a.Files {
			what = "database"
		} else if len(a.DBs) == 0 {
			what = "files"
		}
		if err2 := restoreSnapshot(ctx, a.To, res.Safety, what, liveDBs, log); err2 != nil {
			return res, fmt.Errorf("the push failed (%v), and so did putting the site back (%v): safety snapshot %s has it as it was", err, err2, res.Safety[:8])
		}
		return res, fmt.Errorf("the push failed, so %s is as it was: %w", a.To.Domain, err)
	}
	return res, err
}

func stagingSteps(ctx context.Context, a stagingArgs, res *StagingResult, wpBefore string, log *logBuf) error {
	// the address Venturi had on this side, if it ran here: kept
	vtBefore := ""
	if isVenturi(a.To) {
		vtBefore = venturiAddress(ctx, a.To)
	}
	if a.Files {
		log.Printf("Copying %s's files to %s", a.From.Domain, a.To.Domain)
		if err := copySiteFiles(ctx, a.From, a.To, log); err != nil {
			return err
		}
		if err := renameInSite(ctx, a.From, a.To, a.DBs); err != nil {
			return fmt.Errorf("the files are copied, but their settings couldn't be changed: %w", err)
		}
		// OpenLiteSpeed reads .htaccess files only when it starts: a graceful
		// restart puts the copied rules (WordPress's links, Venturi's pages)
		// to work as soon as this is done, not at the watcher's next look.
		if activeWeb() == pkgs.OpenLiteSpeed && olsInstalled() {
			sysx.Run(ctx, 2*time.Minute, nil, olsCtl, "restart")
		}
	}
	for _, d := range a.DBs {
		log.Printf("Copying database %s to %s", d.From, d.To)
		if err := copyDatabase(ctx, d, !a.Push); err != nil {
			return err
		}
	}
	if len(a.DBs) > 0 && isWordPress(a.To) {
		res.WordPress = true
		from, to := "//"+a.From.Domain, "//"+a.To.Domain
		log.Printf("Changing WordPress's address from %s to %s in its database", from, to)
		if _, err := wpRun(ctx, a.To, "search-replace", from, to, "--all-tables-with-prefix", "--skip-columns=guid", "--quiet"); err != nil {
			return err
		}
		switch {
		case !a.Push:
			wpRun(ctx, a.To, "option", "update", "blog_public", "0")
			res.Notes = append(res.Notes, "WordPress on the copy asks search engines not to index it.")
		case wpBefore != "":
			wpRun(ctx, a.To, "option", "update", "blog_public", wpBefore)
		}
	}
	if isVenturi(a.To) && (a.Files || len(a.DBs) > 0) {
		res.Venturi = true
		if err := venturiPoint(ctx, a.To, vtBefore, len(a.DBs) > 0, log); err != nil {
			return err
		}
		if !a.Push && len(a.DBs) > 0 {
			res.Notes = append(res.Notes, "Venturi on the copy has the live shop's payment keys and ad accounts: switch payments to test keys, and Meta and TikTok off, in its Studio before trying a checkout there.")
		}
	}
	return nil
}

// isVenturi says whether a site runs Venturi, installed: its code and
// config.php beside the public folder.
func isVenturi(s ols.Site) bool {
	return s.Kind == "php" && fileExists(filepath.Join(s.Root(), "venturi")) && fileExists(filepath.Join(s.Root(), "app", "boot.php")) &&
		fileExists(filepath.Join(s.Root(), "config.php")) && fileExists(filepath.Join(s.DocRoot(), "index.php"))
}

var venturiURL = regexp.MustCompile(`^https?://[a-z0-9.\-]+(:\d{1,5})?(/[A-Za-z0-9._~\-/]*)?$`)

// venturiAddress is the address a Venturi site has stored, or "".
func venturiAddress(ctx context.Context, s ols.Site) string {
	r, err := asSiteInput(ctx, s, 2*time.Minute, s.Root(), "", phpCLI(s.PHPVersion), "venturi", "address")
	if out := strings.TrimSpace(r.Output); err == nil && venturiURL.MatchString(out) {
		return out
	}
	return ""
}

// venturiPoint points a copied Venturi at its site: with a copied database,
// the address it had here before (or the usual one for the site), which
// publishes every page again; with only files copied, the database is still
// its own, so its pages are published again with its own address.
func venturiPoint(ctx context.Context, s ols.Site, before string, db bool, log *logBuf) error {
	args := []string{"venturi", "publish"}
	if db {
		url := before
		if url == "" {
			url = validate.SiteURL(s.Domain)
		}
		log.Printf("Changing Venturi's address to %s and publishing its pages again", url)
		args = []string{"venturi", "address", url}
	} else {
		log.Printf("Publishing Venturi's pages again with %s's address", s.Domain)
	}
	if r, err := asSiteInput(ctx, s, 10*time.Minute, s.Root(), "", phpCLI(s.PHPVersion), args...); err != nil {
		return fmt.Errorf("couldn't point Venturi at %s: %s", s.Domain, sysx.Tail(r.Output, 2))
	}
	return nil
}

// siteOwn are the entries of a site's folder that stay its own: its
// temporary files, its logs, and .ssh, with its deploy key and SFTP keys.
var siteOwn = map[string]bool{"tmp": true, "logs": true, ".ssh": true}

// copySiteFiles replaces to's folder with from's, all but siteOwn, read as
// from's user and written as to's.
func copySiteFiles(ctx context.Context, from, to ols.Site, log *logBuf) error {
	entries, err := os.ReadDir(from.Root())
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if n := e.Name(); !siteOwn[n] && !strings.HasPrefix(n, ".own-") {
			names = append(names, "./"+n)
		}
	}
	if err := roomFor(ctx, from, names); err != nil {
		return err
	}
	// to's own entries go aside (root moves only these names), and come
	// back if the copy fails
	aside, err := os.MkdirTemp(ols.SitesRoot, ".own-aside-")
	if err != nil {
		return err
	}
	os.Chmod(aside, 0o700)
	old, err := os.ReadDir(to.Root())
	if err != nil {
		os.Remove(aside)
		return err
	}
	var moved []string
	putBack := func() {
		// what the copy made goes (rm doesn't follow links), and the old back
		cur, _ := os.ReadDir(to.Root())
		for _, e := range cur {
			if n := e.Name(); !siteOwn[n] {
				sysx.Run(context.Background(), 30*time.Minute, nil, "rm", "-rf", "--one-file-system", "--", filepath.Join(to.Root(), n))
			}
		}
		for _, n := range moved {
			os.Rename(filepath.Join(aside, n), filepath.Join(to.Root(), n))
		}
		os.Remove(aside)
	}
	for _, e := range old {
		if n := e.Name(); !siteOwn[n] {
			if err := os.Rename(filepath.Join(to.Root(), n), filepath.Join(aside, n)); err != nil {
				putBack()
				return err
			}
			moved = append(moved, n)
		}
	}
	if len(names) > 0 {
		// bash for pipefail: a read that fails fails the copy
		script := `set -o pipefail; f=$1 fr=$2 t=$3 tr=$4; shift 4
runuser -u "$f" -- tar -C "$fr" --one-file-system -cf - -- "$@" | runuser -u "$t" -- sh -c 'umask 027; exec tar -C "$0" --no-overwrite-dir --no-same-owner -xf -' "$tr"`
		args := append([]string{"-c", script, "copy", from.SysUser, from.Root(), to.SysUser, to.Root()}, names...)
		r, err := sysx.Run(ctx, 2*time.Hour, nil, "bash", args...)
		if err != nil {
			putBack()
			return fmt.Errorf("the files couldn't be copied: %s", sysx.Tail(r.Output, 3))
		}
	}
	sysx.Run(context.Background(), 30*time.Minute, nil, "rm", "-rf", "--one-file-system", "--", aside)
	return nil
}

// roomFor checks the disk has room for a copy of a site's files, with a
// little to spare.
func roomFor(ctx context.Context, s ols.Site, names []string) error {
	if len(names) == 0 {
		return nil
	}
	args := append([]string{"-u", s.SysUser, "--", "du", "-sck", "--one-file-system", "--"}, names...)
	cmd := append([]string{"sh", "-c", `cd "$0" && exec "$@"`, s.Root(), "runuser"}, args...)
	r, _ := sysx.Run(ctx, 10*time.Minute, nil, cmd[0], cmd[1:]...)
	lines := strings.Split(strings.TrimSpace(r.Output), "\n")
	f := strings.Fields(lines[len(lines)-1])
	if len(f) == 0 || f[len(f)-1] != "total" {
		return nil // du couldn't tell: tar will say if the disk fills
	}
	kb, _ := strconv.ParseInt(f[0], 10, 64)
	var st syscall.Statfs_t
	if syscall.Statfs(ols.SitesRoot, &st) == nil {
		free := int64(st.Bavail) * int64(st.Bsize) / 1024
		if free < kb+kb/10+50*1024 {
			return fmt.Errorf("there isn't room for a copy of %s's files (%s): %s free", s.Domain, humanBytes(kb*1024), humanBytes(free*1024))
		}
	}
	return nil
}

// renameInSite points the copied files at their new site, as to's user:
// links into from's folder go to to's, and in the settings files PHP apps
// keep (.env, wp-config.php), the database names and the site's address
// are changed.
func renameInSite(ctx context.Context, from, to ols.Site, dbs []stagingDB) error {
	sedArgs := []string{}
	for _, d := range dbs {
		sedArgs = append(sedArgs, "-e", `s/\b`+d.From+`\b/`+d.To+`/g`)
	}
	sedArgs = append(sedArgs, "-e", `s#//`+regexp.QuoteMeta(from.Domain)+`\b#//`+to.Domain+`#g`)
	var names []string
	for i, n := range keptConfigFiles {
		if i > 0 {
			names = append(names, "-o")
		}
		names = append(names, "-name", n)
	}
	names = append(names, "-o", "-path", "./config.php")
	links := `cd "$0" || exit 1; from=$1 to=$2
find . -xdev \( -path ./logs -o -path ./tmp \) -prune -o -type l \( -lname "$from" -o -lname "$from/*" \) -print0 | while IFS= read -r -d '' l; do
  t=$(readlink -- "$l"); ln -sfn -- "$to${t#"$from"}" "$l" || exit 1
done`
	if r, err := asSite(ctx, to, 10*time.Minute, to.Root(), nil, "/bin/bash", "-c", links, to.Root(), from.Root(), to.Root()); err != nil {
		return fmt.Errorf("its links: %s", sysx.Tail(r.Output, 2))
	}
	// logs belong to the web server (the site's user can't read them), tmp
	// to the site alone: neither holds settings
	findArgs := append([]string{".", "-xdev", "-maxdepth", "4", "(", "-path", "./logs", "-o", "-path", "./tmp", ")", "-prune", "-o",
		"-type", "f", "-size", "-1024k", "("}, names...)
	findArgs = append(findArgs, ")", "-exec", "sed", "-i")
	findArgs = append(findArgs, sedArgs...)
	findArgs = append(findArgs, "--", "{}", "+")
	if r, err := asSite(ctx, to, 10*time.Minute, to.Root(), nil, "find", findArgs...); err != nil {
		return fmt.Errorf("its settings files: %s", sysx.Tail(r.Output, 2))
	}
	return nil
}

// copyDatabase copies one database's data into another. A new one (fresh)
// is made first, its user with the same password as the first's.
func copyDatabase(ctx context.Context, d stagingDB, fresh bool) error {
	tmp, err := os.MkdirTemp("/var/tmp", "own-staging-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	dump := filepath.Join(tmp, "dump.sql")
	if d.Engine == "postgresql" {
		if fresh {
			if err := pgCreateLike(ctx, d.From, d.To); err != nil {
				return err
			}
		}
		if err := pgDump(ctx, d.From, dump); err != nil {
			return err
		}
		return pgImportTrusted(ctx, d.To, dump)
	}
	if fresh {
		if err := mariadbCreateLike(ctx, d.From, d.To); err != nil {
			return err
		}
	}
	if err := dbDump(ctx, d.From, dump); err != nil {
		return err
	}
	if err := renameDefiners(dump, d.From, d.To); err != nil {
		return err
	}
	// emptied first, so tables only the old one had go too; the user's
	// rights on it stay (MariaDB keeps them by the database's name)
	if _, err := mariadb(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS `%s`; CREATE DATABASE `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", d.To, d.To)); err != nil {
		return err
	}
	return dbImport(ctx, d.To, dump)
}

// renameDefiners makes the views, triggers and routines in a MariaDB dump
// run as the new database's user, not the old one's.
// It goes line by line: a dump can be bigger than the server's memory.
func renameDefiners(path, from, to string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(path+".new", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	old, repl := []byte("DEFINER=`"+from+"`@"), []byte("DEFINER=`"+to+"`@")
	br := bufio.NewReaderSize(in, 1<<20)
	for {
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			if bytes.Contains(line, old) {
				line = bytes.ReplaceAll(line, old, repl)
			}
			if _, err := out.Write(line); err != nil {
				out.Close()
				os.Remove(path + ".new")
				return err
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			os.Remove(path + ".new")
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		os.Remove(path + ".new")
		return err
	}
	return os.Rename(path+".new", path)
}

// mariadbCreateLike makes a database and its user, with the same password
// as another database's user.
func mariadbCreateLike(ctx context.Context, from, to string) error {
	out, err := mariadb(ctx, fmt.Sprintf("SELECT Password FROM mysql.user WHERE User='%s' AND Host='localhost';", from))
	if err != nil {
		return err
	}
	hash := strings.TrimSpace(out)
	if !nativeHashRe.MatchString(hash) {
		return fmt.Errorf("the password of %s's user is stored in a form a copy can't take", from)
	}
	sql := fmt.Sprintf("CREATE DATABASE `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", to)
	for _, host := range []string{"localhost", "127.0.0.1"} {
		sql += fmt.Sprintf("CREATE USER '%s'@'%s' IDENTIFIED BY PASSWORD '%s' WITH MAX_USER_CONNECTIONS 20;", to, host, hash)
		sql += fmt.Sprintf("GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%s';", to, to, host)
	}
	if _, err := mariadb(ctx, sql); err != nil {
		if strings.Contains(err.Error(), "exists") {
			return fmt.Errorf("a database or user called %s already exists", to)
		}
		return err
	}
	return nil
}

// pgCreateLike makes a PostgreSQL database and its role, with the same
// password as another database's role.
func pgCreateLike(ctx context.Context, from, to string) error {
	out, err := psql(ctx, "", fmt.Sprintf("SELECT rolpassword FROM pg_authid WHERE rolname='%s';", from))
	if err != nil {
		return err
	}
	hash := strings.TrimSpace(out)
	if !scramRe.MatchString(hash) {
		return fmt.Errorf("the password of %s's role is stored in a form a copy can't take", from)
	}
	if out, _ := psql(ctx, "", fmt.Sprintf("SELECT 1 FROM pg_database WHERE datname='%s' UNION SELECT 1 FROM pg_roles WHERE rolname='%s';", to, to)); strings.TrimSpace(out) != "" {
		return fmt.Errorf("a database or role called %s already exists", to)
	}
	sql := fmt.Sprintf("CREATE ROLE \"%s\" LOGIN PASSWORD '%s' CONNECTION LIMIT 20;\n", to, hash) +
		fmt.Sprintf("CREATE DATABASE \"%s\" OWNER \"%s\" ENCODING 'UTF8' TEMPLATE template0;\n", to, to) +
		fmt.Sprintf("REVOKE ALL ON DATABASE \"%s\" FROM PUBLIC;\n", to)
	if _, err := psql(ctx, "", sql); err != nil {
		return err
	}
	pgOwnPublic(ctx, to, to)
	return nil
}

// isWordPress says whether a site serves WordPress from its public folder.
func isWordPress(s ols.Site) bool {
	return s.Kind == "php" && fileExists(filepath.Join(s.DocRoot(), "wp-includes", "version.php")) &&
		(fileExists(filepath.Join(s.DocRoot(), "wp-config.php")) || fileExists(filepath.Join(s.Root(), "shared", "wp-config.php")))
}

// wpRun runs WP-CLI in a WordPress site, as its user, with its PHP.
func wpRun(ctx context.Context, s ols.Site, args ...string) (string, error) {
	cli, err := ensureWPCLI(ctx, &logBuf{})
	if err != nil {
		return "", err
	}
	php := phpCLI(s.PHPVersion)
	full := append([]string{"-d", "memory_limit=512M", cli, "--path=" + s.DocRoot(), "--skip-plugins", "--skip-themes"}, args...)
	r, err := asSiteInput(ctx, s, 30*time.Minute, s.DocRoot(), "", php, full...)
	if err != nil {
		return r.Output, fmt.Errorf("WP-CLI: %s", sysx.Tail(r.Output, 2))
	}
	return r.Output, nil
}

// wpOption reads one WordPress option.
func wpOption(ctx context.Context, s ols.Site, name string) (string, error) {
	out, err := wpRun(ctx, s, "option", "get", name)
	return strings.TrimSpace(out), err
}

func init() {
	register("wordpress.healurl", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return wpHealURL(ctx, a.Site, log)
	})
}

// wpHealURL fixes a one-click WordPress whose address was stored with
// /public on the end (installs from v0.17.0 to v0.24.0: WordPress guessed
// it from where the installer ran, the site's folder above public), so its
// pages linked to /public/... and found nothing. Only that exact address is
// changed, with WP-CLI's search-replace, which knows WordPress's stored
// settings; images placed in posts since are fixed with it.
//
// It also takes a NAME.localhost off https, which installs before v0.32.0
// gave it: no browser accepts a certificate for it, so signing in to
// WordPress started with a warning.
func wpHealURL(ctx context.Context, s ols.Site, log *logBuf) (map[string]any, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if !isWordPress(s) {
		return map[string]any{"fixed": false}, nil
	}
	cur, err := wpOption(ctx, s, "siteurl")
	if err != nil {
		return nil, err
	}
	now, steps := healedURL(cur, s.Domain)
	if len(steps) == 0 {
		return map[string]any{"fixed": false}, nil
	}
	for _, x := range steps {
		if _, err := wpRun(ctx, s, "search-replace", x[0], x[1], "--all-tables-with-prefix", "--skip-columns=guid", "--quiet"); err != nil {
			return nil, err
		}
	}
	log.Printf("%s's WordPress address was %s; it's %s now", s.Domain, cur, now)
	return map[string]any{"fixed": true, "from": cur, "to": now}, nil
}

// healedURL says what a one-click WordPress's address should be instead of
// cur, and what to search for and replace to get there; no steps when cur is
// right, or is anything the installer didn't write.
func healedURL(cur, domain string) (now string, steps [][2]string) {
	now = cur
	if now == "https://"+domain+"/public" || now == "http://"+domain+"/public" {
		steps = append(steps, [2]string{"//" + domain + "/public", "//" + domain})
		now = strings.TrimSuffix(now, "/public")
	}
	if validate.LocalOnly(domain) && now == "https://"+domain {
		steps = append(steps, [2]string{"https://" + domain, "http://" + domain})
		now = "http://" + domain
	}
	return now, steps
}
