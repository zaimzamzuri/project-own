package helper

// Importing a cPanel account backup. The archive comes from another server,
// so it's unpacked by the unprivileged "nobody" user into a private folder,
// after checking every name in it: nothing it holds can reach outside.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/cpanel"
	"github.com/projectownhq/own/internal/mail"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

const (
	uploadDir = "/var/lib/own/uploads" // where the panel saves an uploaded archive
	// importDir is where the helper unpacks a backup: not under /var/lib/own,
	// which only the panel can enter, since "nobody" unpacks it.
	importDir = "/var/lib/own-import"
)

// topDirRe matches the folder a cPanel backup keeps everything in.
var topDirRe = regexp.MustCompile(`^(cpmove-[a-z0-9_]{1,32}|backup-[0-9.]+_[0-9-]+_[a-z0-9_]{1,32})$`)

// Inspection is what an account backup holds, for the owner to review.
type Inspection struct {
	Account *cpanel.Account   `json:"account"`
	DBSites map[string]string `json:"dbSites"` // database -> the domain whose wp-config.php names it
}

// importPaths is where one import's files live.
func importPaths(id string) (dir, archive, out string) {
	dir = filepath.Join(importDir, id)
	return dir, filepath.Join(dir, "archive.tar.gz"), filepath.Join(dir, "x")
}

func init() {
	register("cpanel.inspect", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return cpanelInspect(ctx, a.ID, log)
	})
	register("cpanel.files", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			ID      string   `json:"id"`
			DocRoot string   `json:"docRoot"`
			Site    ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, cpanelFiles(ctx, a.ID, a.DocRoot, a.Site, log)
	})
	register("cpanel.db", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			ID    string          `json:"id"`
			DB    string          `json:"db"`
			Users []cpanel.DBUser `json:"users"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		// Hashes aren't in DBUser's JSON (they're never shown), so they come
		// from the backup again here.
		return cpanelDB(ctx, a.ID, a.DB, a.Users, log)
	})
	// The mail password hashes, read from the backup itself when importing:
	// they never go to the browser, so they aren't in the inspection.
	register("cpanel.mailhashes", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		base, err := importBase(a.ID)
		if err != nil {
			return nil, err
		}
		out := map[string]string{}
		for d, m := range cpanelMailFiles(base) {
			accts, _ := cpanel.ParseMail(d, m)
			for _, acct := range accts {
				if acct.Hash != "" {
					out[acct.Address] = acct.Hash
				}
			}
		}
		return out, nil
	})
	register("cpanel.mail", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			ID      string `json:"id"`
			Address string `json:"address"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, cpanelMail(ctx, a.ID, a.Address, log)
	})
	register("cpanel.cleanup", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			ID string `json:"id"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := validate.ID(a.ID); err != nil {
			return nil, err
		}
		dir, _, _ := importPaths(a.ID)
		os.RemoveAll(dir)
		os.Remove(filepath.Join(uploadDir, a.ID+".tar.gz"))
		return nil, nil
	})
}

// cpanelInspect takes the uploaded archive, checks every name in it,
// unpacks it as nobody, and reads the account from it.
func cpanelInspect(ctx context.Context, id string, log *logBuf) (*Inspection, error) {
	if err := validate.ID(id); err != nil {
		return nil, err
	}
	nobody, err := user.Lookup("nobody")
	if err != nil {
		return nil, err
	}
	uid, _ := strconv.Atoi(nobody.Uid)
	gid, _ := strconv.Atoi(nobody.Gid)
	dir, archive, out := importPaths(id)
	if !fileExists(archive) {
		upload := filepath.Join(uploadDir, id+".tar.gz")
		if !fileExists(upload) {
			return nil, errors.New("upload the backup first")
		}
		if err := os.MkdirAll(importDir, 0o711); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(out, 0o700); err != nil {
			return nil, err
		}
		if err := os.Rename(upload, archive); err != nil {
			return nil, err
		}
		for _, p := range []string{dir, archive, out} {
			os.Chown(p, uid, gid)
		}
		os.Chmod(dir, 0o700)
		os.Chmod(archive, 0o600)
	}
	log.Printf("Checking what's in the backup")
	r, err := sysx.Run(ctx, time.Hour, nil, "runuser", "-u", "nobody", "--", "tar", "-tzf", archive)
	if err != nil {
		return nil, errors.New("that isn't a .tar.gz archive, or it's damaged")
	}
	top := ""
	for _, name := range strings.Split(strings.TrimSpace(r.Output), "\n") {
		if strings.HasPrefix(name, "/") || strings.Contains("/"+name+"/", "/../") {
			return nil, fmt.Errorf("the archive holds a path that leaves its folder (%q), so it wasn't opened", name)
		}
		first := strings.SplitN(strings.TrimPrefix(name, "./"), "/", 2)[0]
		if top == "" {
			top = first
		} else if first != top && first != "" {
			return nil, errors.New("this isn't a cPanel account backup: it has more than one top folder")
		}
	}
	if !topDirRe.MatchString(top) {
		return nil, errors.New("this isn't a cPanel account backup (cpmove-USER or backup-DATE_USER)")
	}
	log.Printf("Unpacking it (big accounts take a while)")
	if r, err := sysx.Run(ctx, 6*time.Hour, nil, "runuser", "-u", "nobody", "--", "tar", "-xzf", archive,
		"-C", out, "--no-same-owner", "--no-same-permissions", "--delay-directory-restore"); err != nil {
		return nil, fmt.Errorf("couldn't unpack it: %s", sysx.Tail(r.Output, 2))
	}
	base := filepath.Join(out, top)
	// Some backups keep the home folder as a tar of its own.
	if ht := filepath.Join(base, "homedir.tar"); fileExists(ht) && !fileExists(filepath.Join(base, "homedir")) {
		os.MkdirAll(filepath.Join(base, "homedir"), 0o700)
		os.Chown(filepath.Join(base, "homedir"), uid, gid)
		if r, err := sysx.Run(ctx, 6*time.Hour, nil, "runuser", "-u", "nobody", "--", "tar", "-xf", ht,
			"-C", filepath.Join(base, "homedir"), "--no-same-owner", "--no-same-permissions"); err != nil {
			return nil, fmt.Errorf("couldn't unpack its home folder: %s", sysx.Tail(r.Output, 2))
		}
	}
	files := cpanel.Files{Userdata: map[string]string{}}
	entries, _ := os.ReadDir(filepath.Join(base, "userdata"))
	for _, e := range entries {
		if e.Type().IsRegular() {
			if b, err := readSmall(filepath.Join(base, "userdata", e.Name())); err == nil {
				files.Userdata[e.Name()] = string(b)
			}
		}
	}
	if b, err := readSmall(filepath.Join(base, "mysql.sql")); err == nil {
		files.Grants = string(b)
	}
	dumps, _ := filepath.Glob(filepath.Join(base, "mysql", "*.sql"))
	for _, d := range dumps {
		files.Dumps = append(files.Dumps, strings.TrimSuffix(filepath.Base(d), ".sql"))
	}
	files.Mail = cpanelMailFiles(base)
	acct, err := cpanel.Parse(files)
	if err != nil {
		return nil, err
	}
	ins := &Inspection{Account: acct, DBSites: map[string]string{}}
	for _, d := range acct.Domains {
		if b, err := readSmall(filepath.Join(base, "homedir", d.DocRoot, "wp-config.php")); err == nil {
			if db := cpanel.WordPressDB(string(b)); db != "" {
				ins.DBSites[db] = d.Name
			}
		}
	}
	os.WriteFile(filepath.Join(dir, "top"), []byte(top), 0o600)
	log.Printf("Found %s and %s", count(len(acct.Domains), "domain", "domains"), count(len(acct.Databases), "database", "databases"))
	return ins, nil
}

// readSmall reads a file of at most 4 MB (account files, configs) from the
// unpacked backup, refusing links on the way to it.
func readSmall(path string) ([]byte, error) {
	if err := noLinks(filepath.Dir(path)); err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4<<20 {
		return nil, errors.New("not a small regular file")
	}
	return os.ReadFile(path)
}

// noLinks refuses a path in the unpacked backup that goes through a link.
// The backup came from elsewhere, and tar makes links to anywhere: one
// called homedir pointing at / would have root copy the server's own files
// into the new site. (Links inside a site's files are copied as links.)
func noLinks(path string) error {
	path = filepath.Clean(path)
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if real != path {
		return fmt.Errorf("%s in the backup is a link to somewhere else, so it isn't used", filepath.Base(path))
	}
	return nil
}

// importBase is the unpacked backup's top folder for an import.
func importBase(id string) (string, error) {
	if err := validate.ID(id); err != nil {
		return "", err
	}
	dir, _, out := importPaths(id)
	top, err := os.ReadFile(filepath.Join(dir, "top"))
	if err != nil || !topDirRe.Match(top) {
		return "", errors.New("look at the backup first")
	}
	return filepath.Join(out, string(top)), nil
}

// cpanelFiles copies a domain's folder into its new site, then gives the
// files to the site's user with permissions the web server can read.
func cpanelFiles(ctx context.Context, id, docRoot string, s ols.Site, log *logBuf) error {
	if err := s.Validate(); err != nil {
		return err
	}
	base, err := importBase(id)
	if err != nil {
		return err
	}
	docRoot = filepath.Clean(docRoot)
	if docRoot == "." || filepath.IsAbs(docRoot) || strings.HasPrefix(docRoot, "..") {
		return errors.New("bad folder")
	}
	src := filepath.Join(base, "homedir", docRoot)
	if st, err := os.Lstat(src); err != nil || !st.IsDir() {
		return fmt.Errorf("the backup has no folder %s", docRoot)
	}
	if err := noLinks(src); err != nil {
		return err
	}
	// The new site's welcome page makes way for the old site's files.
	os.Remove(filepath.Join(s.DocRoot(), "index.html"))
	if r, err := sysx.Run(ctx, 6*time.Hour, nil, "cp", "-a", "--no-dereference", src+"/.", s.DocRoot()+"/"); err != nil {
		return fmt.Errorf("couldn't copy the files: %s", sysx.Tail(r.Output, 2))
	}
	if err := adoptFiles(s); err != nil {
		return err
	}
	// Readable by the web server (through the group), not by anyone else.
	filepath.WalkDir(s.DocRoot(), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		st, err := os.Lstat(p)
		if err != nil {
			return nil
		}
		m := st.Mode().Perm()&0o770 | 0o640
		if d.IsDir() {
			m |= 0o110
		}
		os.Chmod(p, m)
		return nil
	})
	log.Printf("Copied the files of %s", s.Domain)
	return nil
}

// ImportedUser is a database user made by an import; Password is set (and
// shown once) when the old password couldn't come over.
type ImportedUser struct {
	Name     string `json:"name"`
	Password string `json:"password,omitempty"`
}

// cpanelDB loads a database from the backup and makes its users again: with
// their old password hashes where MariaDB can take them, or new passwords.
func cpanelDB(ctx context.Context, id, db string, users []cpanel.DBUser, log *logBuf) ([]ImportedUser, error) {
	if err := validate.DBName(db); err != nil {
		return nil, err
	}
	base, err := importBase(id)
	if err != nil {
		return nil, err
	}
	dump := filepath.Join(base, "mysql", db+".sql")
	if st, err := os.Lstat(dump); err != nil || !st.Mode().IsRegular() {
		return nil, fmt.Errorf("the backup has no dump of %s", db)
	}
	if err := noLinks(filepath.Dir(dump)); err != nil {
		return nil, err
	}
	if out, _ := mariadb(ctx, fmt.Sprintf("SHOW DATABASES LIKE '%s';", db)); strings.TrimSpace(out) != "" {
		return nil, fmt.Errorf("a database called %s is already here", db)
	}
	// The hashes come from the backup itself, never from the request.
	grants, _ := readSmall(filepath.Join(base, "mysql.sql"))
	hashes := map[string]string{}
	for _, u := range cpanel.ParseGrants(string(grants)) {
		hashes[u.Name] = u.Hash
	}
	log.Printf("Loading database %s", db)
	if err := dbImport(ctx, db, dump); err != nil {
		return nil, err
	}
	var made []ImportedUser
	for _, u := range users {
		if validate.DBName(u.Name) != nil || len(u.Name) > 32 {
			continue
		}
		iu := ImportedUser{Name: u.Name}
		auth := ""
		if h := hashes[u.Name]; nativeHashRe.MatchString(h) {
			auth = fmt.Sprintf("IDENTIFIED BY PASSWORD '%s'", h)
		} else {
			iu.Password = newDBPass()
			auth = fmt.Sprintf("IDENTIFIED BY '%s'", iu.Password)
		}
		sql := ""
		for _, host := range []string{"localhost", "127.0.0.1"} {
			sql += fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%s' %s WITH MAX_USER_CONNECTIONS 20;", u.Name, host, auth)
			sql += fmt.Sprintf("GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%s';", db, u.Name, host)
		}
		if _, err := mariadb(ctx, sql); err != nil {
			return made, fmt.Errorf("database %s is loaded, but its user %s couldn't be made: %w", db, u.Name, err)
		}
		made = append(made, iu)
	}
	log.Printf("Database %s is ready, with %s", db, count(len(made), "user", "users"))
	return made, nil
}

// newDBPass is a password for a database user whose old one couldn't come
// over (it's shown once, for the site's settings).
func newDBPass() string {
	return strings.NewReplacer("-", "", "_", "").Replace(auth.RandomString(24))
}

// cpanelMail copies one mailbox's mail (homedir/mail/DOMAIN/USER, a Maildir
// like Dovecot's) into its new mailbox. The backup came from another server,
// so links in it are dropped (they could point at other mailboxes, all of
// which vmail can read), and the old server's index files go: Dovecot makes
// its own.
func cpanelMail(ctx context.Context, id, address string, log *logBuf) error {
	addr, err := mail.Address(address)
	if err != nil {
		return err
	}
	base, err := importBase(id)
	if err != nil {
		return err
	}
	local, domain, _ := strings.Cut(addr, "@")
	src := filepath.Join(base, "homedir", "mail", domain, local)
	st, err := os.Lstat(src)
	if err != nil || !st.IsDir() {
		log.Printf("%s: no mail in the backup", addr)
		return nil
	}
	if err := noLinks(src); err != nil {
		return err
	}
	home := filepath.Join(mail.VmailRoot, domain, local)
	dst := filepath.Join(home, "Maildir")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	// The domain's folder may be new too: it's the mail server's, like
	// the ones Dovecot makes.
	chownTo(filepath.Join(mail.VmailRoot, domain), mail.VmailUser)
	if r, err := sysx.Run(ctx, 6*time.Hour, nil, "cp", "-a", "--no-dereference", src+"/.", dst+"/"); err != nil {
		return fmt.Errorf("couldn't copy the mail of %s: %s", addr, sysx.Tail(r.Output, 2))
	}
	sysx.Run(ctx, time.Hour, nil, "find", dst, "-type", "l", "-delete")
	sysx.Run(ctx, time.Hour, nil, "find", dst, "-type", "f", "(", "-name", "dovecot.index*", "-o", "-name", "dovecot.list.index*", "-o", "-name", "maildirsize", ")", "-delete")
	if r, err := sysx.Run(ctx, time.Hour, nil, "chown", "-R", "--no-dereference", mail.VmailUser+":"+mail.VmailUser, home); err != nil {
		return fmt.Errorf("couldn't give the mail of %s to the mail server: %s", addr, sysx.Tail(r.Output, 2))
	}
	sysx.Run(ctx, time.Hour, nil, "chmod", "-R", "u+rwX,go-rwx", home)
	n, _ := filepath.Glob(filepath.Join(dst, "cur", "*"))
	m, _ := filepath.Glob(filepath.Join(dst, "new", "*"))
	log.Printf("%s: mail copied (%s in the inbox)", addr, count(len(n)+len(m), "message", "messages"))
	return nil
}

// cpanelMailFiles reads each domain's email files from the unpacked
// backup: homedir/etc/DOMAIN/{passwd,shadow,quota} and va/DOMAIN.
func cpanelMailFiles(base string) map[string]cpanel.MailFiles {
	out := map[string]cpanel.MailFiles{}
	etc, _ := os.ReadDir(filepath.Join(base, "homedir", "etc"))
	for _, e := range etc {
		if !e.IsDir() || validate.Domain(e.Name()) != nil {
			continue
		}
		read := func(parts ...string) string {
			b, _ := readSmall(filepath.Join(append([]string{base}, parts...)...))
			return string(b)
		}
		m := cpanel.MailFiles{Passwd: read("homedir", "etc", e.Name(), "passwd"), Shadow: read("homedir", "etc", e.Name(), "shadow"),
			Quota: read("homedir", "etc", e.Name(), "quota"), VA: read("va", e.Name())}
		if strings.TrimSpace(m.Passwd) != "" || strings.TrimSpace(m.VA) != "" {
			out[e.Name()] = m
		}
	}
	return out
}
