package helper

// Moving a site's database in and out of the server, for OWN DevKit's
// database sync and for anyone with the API: an export for a download, and
// an import of an uploaded dump. Both pass through the panel's uploads folder
// by ID, never by path.
//
// An import is untrusted SQL, and the mariadb client can also run shell
// commands written in it. So it runs as the site's own Linux user (which can
// already run anything as itself, through build commands), connected as a
// MariaDB account made for this one import, with rights on this one database
// only, and dropped after. The database as it was is dumped first, and the
// last three such dumps are kept.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

const (
	dbBeforeImportDir = "/var/backups/own/db-before-import"
	keepBeforeImport  = 3
)

func init() {
	register("db.export", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Name   string `json:"name"`
			ID     string `json:"id"`
			Engine string `json:"engine"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if isPG(a.Engine) {
			return pgExport(ctx, a.Name, a.ID, log)
		}
		return dbExport(ctx, a.Name, a.ID, log)
	})
	register("db.import", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Name   string   `json:"name"`
			ID     string   `json:"id"`
			Site   ols.Site `json:"site"`
			Engine string   `json:"engine"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if isPG(a.Engine) {
			return nil, pgImportUpload(ctx, a.Name, a.ID, a.Site, log)
		}
		return nil, dbImportUpload(ctx, a.Name, a.ID, a.Site, log)
	})
}

// dbExport dumps a database into the uploads folder for the panel to send:
// first into a folder only root can open, then copied into a file made
// fresh (it can't be a link planted there), owned by the panel's user.
func dbExport(ctx context.Context, name, id string, log *logBuf) (map[string]int64, error) {
	if err := validate.DBName(name); err != nil {
		return nil, err
	}
	if err := validate.ID(id); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("/var/tmp", "own-dbexport-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	dump := filepath.Join(tmp, "dump.sql")
	if err := dbDump(ctx, name, dump); err != nil {
		return nil, err
	}
	n, err := copyToUpload(dump, filepath.Join(uploadDir, id+".sql"))
	if err != nil {
		return nil, err
	}
	log.Printf("Exported %s (%d KB)", name, n/1024)
	return map[string]int64{"size": n}, nil
}

// copyToUpload copies a root-only file into a new file in the uploads
// folder, owned by the panel's user.
func copyToUpload(from, to string) (int64, error) {
	in, err := os.Open(from)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(to)
		return 0, err
	}
	if u, err := user.Lookup("own"); err == nil {
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		os.Chown(to, uid, gid)
	}
	return n, nil
}

// dbImportUpload replaces a database with an uploaded dump.
func dbImportUpload(ctx context.Context, name, id string, s ols.Site, log *logBuf) error {
	if err := validate.DBName(name); err != nil {
		return err
	}
	if err := validate.ID(id); err != nil {
		return err
	}
	if err := s.Validate(); err != nil {
		return err
	}
	uid, gid, err := lookupIDs(s.SysUser)
	if err != nil {
		return err
	}
	upload := filepath.Join(uploadDir, id+".sql")
	defer os.Remove(upload)

	// The upload, copied where only root (and, once handed over, the site's
	// user) can reach it: the panel's folder could hold a link.
	work, err := os.MkdirTemp("/var/tmp", "own-dbimport-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	os.Chmod(work, 0o711)
	in, err := os.OpenFile(upload, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return errors.New("upload the dump first")
	}
	st, err := in.Stat()
	if err != nil || !st.Mode().IsRegular() {
		in.Close()
		return errors.New("the upload isn't a file")
	}
	sqlPath := filepath.Join(work, "import.sql")
	out, err := os.OpenFile(sqlPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o400)
	if err != nil {
		in.Close()
		return err
	}
	_, err = io.Copy(out, in)
	in.Close()
	out.Close()
	if err != nil {
		return err
	}
	os.Chown(sqlPath, uid, gid)

	// The database as it is now, kept before anything changes.
	if err := os.MkdirAll(dbBeforeImportDir, 0o700); err != nil {
		return err
	}
	before := filepath.Join(dbBeforeImportDir, name+"-"+time.Now().UTC().Format("20060102-150405")+".sql")
	if err := dbDump(ctx, name, before); err != nil {
		return fmt.Errorf("the database couldn't be saved first, so nothing was changed: %w", err)
	}
	pruneBeforeImport(name)
	log.Printf("Saved %s as it was (%s)", name, before)

	// A MariaDB account for this import only, with rights on this database.
	tmpUser := "own_imp_" + randomHex(6)
	pw := randomHex(20)
	grant := ""
	for _, host := range []string{"localhost", "127.0.0.1"} {
		grant += fmt.Sprintf("CREATE USER '%s'@'%s' IDENTIFIED BY '%s';GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%s';", tmpUser, host, pw, name, tmpUser, host)
	}
	if _, err := mariadb(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS `%s`;CREATE DATABASE `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", name, name)+grant); err != nil {
		return err
	}
	defer mariadb(context.Background(), fmt.Sprintf("DROP USER IF EXISTS '%s'@'localhost';DROP USER IF EXISTS '%s'@'127.0.0.1';", tmpUser, tmpUser))
	// Its password in a file only the site's user can read.
	cnf := filepath.Join(work, "client.cnf")
	if err := os.WriteFile(cnf, []byte(fmt.Sprintf("[client]\nuser=%s\npassword=%s\n", tmpUser, pw)), 0o400); err != nil {
		return err
	}
	os.Chown(cnf, uid, gid)

	log.Printf("Loading the dump into %s (as %s)", name, s.SysUser)
	r, err := sysx.Run(ctx, 2*time.Hour, nil, "runuser", "-u", s.SysUser, "--", "/usr/bin/env", "-i", "PATH=/usr/bin:/bin", "HOME="+work,
		"/bin/sh", "-c", `exec mariadb --defaults-extra-file="$1" --batch "$4" "$2" < "$3"`, "sh", cnf, name, sqlPath, utf8Client)
	if err != nil {
		out := sysx.Tail(r.Output, 3)
		log.Printf("The dump didn't load; putting %s back as it was", name)
		if _, err2 := mariadb(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS `%s`;", name)); err2 == nil {
			if err3 := dbImport(ctx, name, before); err3 != nil {
				return fmt.Errorf("the dump didn't load (%s), and putting the database back failed too (%v): it's saved in %s", out, err3, before)
			}
		}
		if strings.Contains(out, "DEFINER") || strings.Contains(out, "SUPER") {
			out += " (the dump sets a DEFINER: dump it again without one, such as with --skip-definer)"
		}
		return fmt.Errorf("the dump didn't load, so the database is as it was: %s", out)
	}
	log.Printf("%s now holds the uploaded dump; the database as it was is kept in %s", name, before)
	return nil
}

// pruneBeforeImport keeps the newest few saved copies of a database.
func pruneBeforeImport(name string) {
	matches, _ := filepath.Glob(filepath.Join(dbBeforeImportDir, name+"-*.sql"))
	sort.Strings(matches)
	for len(matches) > keepBeforeImport {
		os.Remove(matches[0])
		matches = matches[1:]
	}
}
