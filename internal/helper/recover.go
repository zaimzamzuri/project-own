package helper

// Bringing sites back on another server: the recovery kit's keys, database
// users carried by their password hash, and restored files handed to this
// server's site user.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/validate"
)

// dbUser is what a backup keeps about a database's user: its name and
// password hash, never the password.
type dbUser struct {
	User string `json:"user"`
	Hash string `json:"hash"`
}

// dbUserSave writes the user of database name (users are named after their
// database) with its password hash.
func dbUserSave(ctx context.Context, name, path string) error {
	if err := validate.DBName(name); err != nil {
		return err
	}
	out, err := mariadb(ctx, fmt.Sprintf("SELECT Password FROM mysql.user WHERE User='%s' AND Host='localhost';", name))
	if err != nil {
		return err
	}
	hash := strings.TrimSpace(out)
	if hash == "" {
		return errors.New("it has no user of the same name")
	}
	if !nativeHashRe.MatchString(hash) {
		return errors.New("its password is stored in a form backups can't carry")
	}
	b, _ := json.Marshal(dbUser{User: name, Hash: hash})
	return writeFileAtomic(path, b, 0o600)
}

// dbUserRestore makes the database's user again, with the same password,
// if it doesn't exist. The file comes from a backup, so it's checked
// strictly: it can only make the user of this database, limited to it.
func dbUserRestore(ctx context.Context, name, path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var u dbUser
	if err := json.Unmarshal(b, &u); err != nil {
		return err
	}
	if u.User != name || validate.DBName(u.User) != nil || !nativeHashRe.MatchString(u.Hash) {
		return errors.New("the saved user doesn't look right, so it was left out")
	}
	sql := ""
	for _, host := range []string{"localhost", "127.0.0.1"} {
		sql += fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%s' IDENTIFIED BY PASSWORD '%s' WITH MAX_USER_CONNECTIONS 20;", u.User, host, u.Hash)
		sql += fmt.Sprintf("GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%s';", name, u.User, host)
	}
	_, err = mariadb(ctx, sql)
	return err
}

// backupKeys returns every site's backup key, for the recovery kit.
func backupKeys() map[string]string {
	out := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(keyRoot, "*.key"))
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".key")
		if validate.ID(id) != nil {
			continue
		}
		if b, err := os.ReadFile(f); err == nil {
			out[id] = strings.TrimSpace(string(b))
		}
	}
	return out
}

// RecoverResult says what a recovery brought back.
type RecoverResult struct {
	Snapshot string    `json:"snapshot"`
	Time     time.Time `json:"time"`
	Loads    bool      `json:"loads"` // the site answered afterwards
}

// recoverSite brings a site back from its offsite copy onto this server: it
// puts the key from the recovery kit in place, fetches the backup store
// (unless it's already here), restores the newest backup, and gives the
// files to this server's site user. The site must already be set up here,
// with the same ID.
func recoverSite(ctx context.Context, s ols.Site, key string, dbs dbLists, at time.Time, log *logBuf) (*RecoverResult, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if !backupKeyRe.MatchString(key) {
		return nil, errors.New("that backup key doesn't look right; use the recovery kit as it was downloaded")
	}
	if err := dbs.validate(); err != nil {
		return nil, err
	}
	defer lockSite(s.ID)()
	if err := os.MkdirAll(keyRoot, 0o700); err != nil {
		return nil, err
	}
	if b, err := os.ReadFile(keyPath(s.ID)); err == nil {
		if strings.TrimSpace(string(b)) != key {
			return nil, errors.New("this server already has a different backup key for this site")
		}
	} else if err := writeFileAtomic(keyPath(s.ID), []byte(key+"\n"), 0o600); err != nil {
		return nil, err
	}
	setAsideFor(s.ID, at, log)
	if !fileExists(filepath.Join(repoPath(s.ID), "config")) {
		log.Printf("Fetching %s's backups from the offsite copy", s.Domain)
		if err := offsiteFetch(ctx, s.ID, at, log); err != nil {
			return nil, err
		}
	}
	// A copy taken while the old server was busy can carry its locks.
	restic(ctx, s.ID, 5*time.Minute, log, "unlock")
	snaps, err := listSnapshots(ctx, s)
	if err != nil {
		return nil, fmt.Errorf("couldn't read the backups (is it the right recovery kit?): %w", err)
	}
	if len(snaps) == 0 {
		return nil, errors.New("there are no backups of this site in the offsite copy")
	}
	newest := recoveryPoint(snaps)
	log.Printf("Restoring the backup from %s", newest.Time.Local().Format("2 Jan 2006 15:04"))
	if err := restoreSnapshot(ctx, s, newest.ID, "all", dbs, log); err != nil {
		return nil, err
	}
	if err := adoptFiles(s); err != nil {
		return nil, fmt.Errorf("the files are back, but couldn't be given to the site's user: %w", err)
	}
	res := &RecoverResult{Snapshot: newest.ID, Time: newest.Time, Loads: siteResponds(ctx, s.Domain) == nil}
	if res.Loads {
		log.Printf("%s is back and loads", s.Domain)
	} else {
		log.Printf("%s is back, but doesn't load yet; its PHP version or settings may need a look", s.Domain)
	}
	return res, nil
}

// adoptFiles gives a restored site's files to this server's users. A backup
// made on another server carries that server's user and group numbers.
func adoptFiles(s ols.Site) error {
	uid, gid, err := lookupIDs(s.SysUser)
	if err != nil {
		return err
	}
	webG := webGID()
	nobodyUID, _, _ := lookupIDs(ols.WebUser)
	logs, tmp := filepath.Join(s.Root(), "logs"), filepath.Join(s.Root(), "tmp")
	within := func(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }
	return filepath.WalkDir(s.Root(), func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		switch {
		case within(p, logs):
			return os.Lchown(p, nobodyUID, webG)
		case within(p, tmp):
			return os.Lchown(p, uid, gid)
		default:
			return os.Lchown(p, uid, webG)
		}
	})
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// recoveryPoint picks the backup to bring a site or app back from: the
// newest regular one. A safety snapshot holds what a restore replaced, so
// it's only used when there's nothing else. snaps is newest first.
func recoveryPoint(snaps []Snapshot) Snapshot {
	for _, s := range snaps {
		if s.Kind != "safety" {
			return s
		}
	}
	return snaps[0]
}
