package helper

// Email: Postfix, Dovecot and OpenDKIM from the system's packages, set up
// from a mail.Config the panel sends (see internal/mail).

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/mail"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

func init() {
	register("mail.apply", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var c mail.Config
		if err := decode(raw, &c); err != nil {
			return nil, err
		}
		return nil, mailApply(ctx, &c, log)
	})
	register("mail.dkim", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Domain string `json:"domain"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := validate.Domain(a.Domain); err != nil {
			return nil, err
		}
		if !haveMail() {
			return nil, mail.ErrNoMail
		}
		key, err := dkimKey(a.Domain)
		if err != nil {
			return nil, err
		}
		return map[string]string{"key": key}, nil
	})
	register("mail.forget", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Domain     string `json:"domain"`
			DeleteMail bool   `json:"deleteMail"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := validate.Domain(a.Domain); err != nil {
			return nil, err
		}
		os.RemoveAll(filepath.Join(mail.DKIMKeys, a.Domain))
		if a.DeleteMail {
			if err := os.RemoveAll(filepath.Join(mail.VmailRoot, a.Domain)); err != nil {
				return nil, err
			}
			log.Printf("Deleted the mail of %s", a.Domain)
		}
		return nil, nil
	})
	register("mail.mailbox.delete", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Address string `json:"address"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		addr, err := mail.Address(a.Address)
		if err != nil {
			return nil, err
		}
		local, domain, _ := strings.Cut(addr, "@")
		if err := os.RemoveAll(filepath.Join(mail.VmailRoot, domain, local)); err != nil {
			return nil, err
		}
		log.Printf("Deleted the mail of %s", addr)
		return nil, nil
	})
	register("mail.usage", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return mailUsage(ctx), nil
	})
	register("mail.log", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Domain string `json:"domain"`
			Lines  int    `json:"lines"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if a.Domain != "" {
			if err := validate.Domain(a.Domain); err != nil {
				return nil, err
			}
		}
		return map[string]string{"text": mailLog(ctx, a.Domain, a.Lines)}, nil
	})
}

func haveMail() bool {
	for _, f := range []string{"/usr/sbin/postfix", "/usr/sbin/dovecot", "/usr/sbin/opendkim"} {
		if _, err := os.Stat(f); err != nil {
			return false
		}
	}
	return true
}

// dovecot24 says whether the installed Dovecot speaks the 2.4 settings
// language (Debian 13).
func dovecot24(ctx context.Context) bool {
	r, _ := sysx.Run(ctx, 10*time.Second, nil, "dovecot", "--version")
	return strings.HasPrefix(strings.TrimSpace(r.Output), "2.4")
}

// mailBase prepares what every mail domain shares: the vmail user that owns
// all mailboxes, its folder, and a self-signed certificate for connections
// that name no domain.
func mailBase(ctx context.Context, log *logBuf) error {
	if _, err := user.Lookup(mail.VmailUser); err != nil {
		if r, err := sysx.Run(ctx, time.Minute, nil, "useradd", "--system", "--user-group", "--home-dir", mail.VmailRoot,
			"--no-create-home", "--shell", "/usr/sbin/nologin", mail.VmailUser); err != nil {
			return fmt.Errorf("couldn't add the vmail user: %s", sysx.Tail(r.Output, 2))
		}
	}
	uid, gid, err := lookupIDs(mail.VmailUser)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(mail.VmailRoot, 0o750); err != nil {
		return err
	}
	os.Chown(mail.VmailRoot, uid, gid)
	os.Chmod(mail.VmailRoot, 0o750)
	for _, d := range []string{mail.PostfixDir, mail.DKIMDir, filepath.Dir(mail.DefaultCert), filepath.Dir(mail.DKIMDropIn)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(mail.DKIMKeys, 0o750); err != nil {
		return err
	}
	chownTo(mail.DKIMKeys, "opendkim")
	if _, err := os.Stat(mail.DefaultCert); err != nil {
		host, _ := os.Hostname()
		if err := selfSignedRSA(host, mail.DefaultCert, mail.DefaultKey); err != nil {
			return err
		}
		log.Printf("Made a certificate for mail connections that name no domain")
	}
	return nil
}

// selfSignedRSA writes a self-signed certificate. RSA, so the oldest mail
// apps can use it too.
func selfSignedRSA(name, certPath, keyPath string) error {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name, Organization: []string{"Project OWN (mail)"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{name},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	if err := writeFileAtomic(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); err != nil {
		return err
	}
	return writeFileAtomic(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}

func chownTo(path, name string) {
	if uid, gid, err := lookupIDs(name); err == nil {
		os.Chown(path, uid, gid)
	}
}

// dkimKey returns the domain's DKIM public key (base64, for its DNS
// record), making the key pair first if there's none. The private key is
// readable only by OpenDKIM.
func dkimKey(domain string) (string, error) {
	dir := filepath.Join(mail.DKIMKeys, domain)
	path := filepath.Join(dir, mail.Selector+".private")
	var key *rsa.PrivateKey
	if b, err := os.ReadFile(path); err == nil {
		blk, _ := pem.Decode(b)
		if blk == nil {
			return "", errors.New("the DKIM key of " + domain + " can't be read")
		}
		if key, err = x509.ParsePKCS1PrivateKey(blk.Bytes); err != nil {
			return "", err
		}
	} else {
		if key, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			return "", err
		}
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return "", err
		}
		chownTo(dir, "opendkim")
		if err := writeFileAtomic(path, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); err != nil {
			return "", err
		}
		chownTo(path, "opendkim")
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(pub), nil
}

// mailFilePerms: who may read each settings file. The users file holds
// password hashes (Dovecot only); the SNI table, once compiled, holds the
// certificates' private keys (root only, read before Postfix drops root).
func mailFilePerms(path string) (os.FileMode, string) {
	switch path {
	case mail.UsersFile:
		return 0o640, "dovecot"
	case mail.PostfixDir + "/sni":
		return 0o600, ""
	}
	for _, p := range mail.LearnPrograms {
		if path == mail.LearnDir+"/"+p {
			return 0o755, ""
		}
	}
	return 0o644, ""
}

// mailApply writes the settings, compiles Postfix's tables, checks the
// result and reloads. If a check fails, the previous settings come back.
func mailApply(ctx context.Context, c *mail.Config, log *logBuf) error {
	if !haveMail() {
		return mail.ErrNoMail
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if err := mailBase(ctx, log); err != nil {
		return err
	}
	c.Dovecot24 = dovecot24(ctx)
	c.VmailUID, _, _ = lookupIDs(mail.VmailUser)
	c.Spam = !c.NoSpam && haveSpam()
	for i, d := range c.Domains {
		key, cert := ols.CertFiles(d.Name)
		if fileExists(key) && fileExists(cert) {
			c.Domains[i].Cert, c.Domains[i].Key = cert, key
		}
		if _, err := dkimKey(d.Name); err != nil {
			return fmt.Errorf("DKIM key for %s: %v", d.Name, err)
		}
	}
	files := c.Files()
	if c.Spam {
		for _, d := range []string{mail.LearnDir, mail.RspamdOverride} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return err
			}
		}
	}
	old := map[string][]byte{}
	changed := map[string]bool{}
	for path, text := range files {
		b, err := os.ReadFile(path)
		if err == nil && string(b) == text {
			continue
		}
		if err == nil {
			old[path] = b
		}
		mode, group := mailFilePerms(path)
		if err := writeFileAtomic(path, []byte(text), mode); err != nil {
			return err
		}
		if group != "" {
			if g, err := user.LookupGroup(group); err == nil {
				gid, _ := strconv.Atoi(g.Gid)
				os.Chown(path, 0, gid)
			}
		}
		changed[path] = true
	}
	undo := func() {
		for path := range changed {
			if b, ok := old[path]; ok {
				mode, _ := mailFilePerms(path)
				writeFileAtomic(path, b, mode)
			}
		}
		postmapAll(ctx)
	}
	if err := postmapAll(ctx); err != nil {
		undo()
		return err
	}
	args := append([]string{"-e"}, c.PostfixMain()...)
	if r, err := sysx.Run(ctx, time.Minute, nil, "postconf", args...); err != nil {
		undo()
		return fmt.Errorf("postfix settings: %s", sysx.Tail(r.Output, 3))
	}
	services, params := mail.PostfixServices()
	for _, s := range services {
		sysx.Run(ctx, time.Minute, nil, "postconf", "-M", s)
	}
	sysx.Run(ctx, time.Minute, nil, "postconf", append([]string{"-P"}, params...)...)
	if r, err := sysx.Run(ctx, time.Minute, nil, "postfix", "check"); err != nil {
		undo()
		return fmt.Errorf("postfix refused the settings: %s", sysx.Tail(r.Output, 3))
	}
	if r, err := sysx.Run(ctx, time.Minute, nil, "doveconf", "-n"); err != nil {
		undo()
		return fmt.Errorf("dovecot refused the settings: %s", sysx.Tail(r.Output, 3))
	}
	spamChanged := false
	if c.Spam {
		// Compiled ahead: Dovecot delivers as vmail, which can't write here.
		if _, err := os.Stat(strings.TrimSuffix(mail.SpamSieve, ".sieve") + ".svbin"); err != nil || changed[mail.SpamSieve] {
			if r, err := sysx.Run(ctx, time.Minute, nil, "sievec", mail.SpamSieve); err != nil {
				undo()
				return fmt.Errorf("the spam filter's Sieve script was refused: %s", sysx.Tail(r.Output, 3))
			}
		}
		// The scripts that report what people move into and out of Junk.
		for _, name := range []string{"report-spam", "report-ham"} {
			script := mail.LearnDir + "/" + name + ".sieve"
			if _, err := os.Stat(mail.LearnDir + "/" + name + ".svbin"); err != nil || changed[script] {
				// Its plugins and extensions are named here: sievec compiles
				// a script as a personal one, which may use neither.
				if r, err := sysx.Run(ctx, time.Minute, nil, "sievec", "-P", "sieve_imapsieve", "-P", "sieve_extprograms",
					"-x", "+vnd.dovecot.pipe +vnd.dovecot.environment +imapsieve", script); err != nil {
					undo()
					return fmt.Errorf("the spam filter's learning script was refused: %s", sysx.Tail(r.Output, 3))
				}
			}
		}
		for path := range changed {
			if strings.HasPrefix(path, mail.RspamdLocal+"/") || strings.HasPrefix(path, mail.RspamdOverride+"/") {
				spamChanged = true
			}
		}
		if r, err := sysx.Run(ctx, time.Minute, nil, "rspamadm", "configtest"); err != nil {
			undo()
			return fmt.Errorf("rspamd refused the settings: %s", sysx.Tail(r.Output, 3))
		}
		if err := ensureSpamStore(ctx, log); err != nil {
			return err
		}
	}
	if changed[mail.DKIMDropIn] {
		sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload")
	}
	restart := []string{}
	if changed[mail.DKIMConf] || changed[mail.DKIMDropIn] || changed[mail.DKIMDir+"/keytable"] || changed[mail.DKIMDir+"/signingtable"] {
		restart = append(restart, "opendkim")
	}
	if spamChanged {
		restart = append(restart, "rspamd")
	}
	for _, s := range restart {
		if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "restart", s); err != nil {
			return fmt.Errorf("%s didn't start: %s", s, sysx.Tail(r.Output, 3))
		}
	}
	for _, s := range []string{"dovecot", "postfix"} {
		how := "reload-or-restart"
		if s == "dovecot" && c.Spam && changed[mail.DovecotConf] {
			how = "restart" // its Sieve plugins load only on a full start
		}
		if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", how, s); err != nil {
			return fmt.Errorf("%s didn't reload: %s", s, sysx.Tail(r.Output, 3))
		}
	}
	spam := ""
	if c.Spam {
		spam = ", with the spam filter"
	}
	log.Printf("Email set up for %s: %s, %s%s",
		count(len(c.Domains), "domain", "domains"), count(len(c.Mailboxes), "mailbox", "mailboxes"), count(len(c.Aliases), "forward", "forwards"), spam)
	return nil
}

// haveSpam says whether the spam filter's software is installed: Rspamd,
// and Dovecot's Sieve plugin (and its compiler).
func haveSpam() bool {
	for _, f := range []string{"/usr/bin/rspamd", "/usr/bin/rspamadm", "/usr/bin/sievec"} {
		if _, err := os.Stat(f); err != nil {
			return false
		}
	}
	return true
}

// postmapAll compiles Postfix's lookup tables. The SNI table is compiled
// with -F, which reads each certificate and key into it, so the result is
// readable by root only.
func postmapAll(ctx context.Context) error {
	for _, m := range mail.Maps {
		path := filepath.Join(mail.PostfixDir, m)
		args := []string{"hash:" + path}
		if m == "sni" {
			args = []string{"-F", "hash:" + path}
		}
		if r, err := sysx.Run(ctx, time.Minute, nil, "postmap", args...); err != nil {
			return fmt.Errorf("postmap %s: %s", m, sysx.Tail(r.Output, 3))
		}
		if m == "sni" {
			os.Chmod(path+".db", 0o600)
		}
	}
	return nil
}

// MailboxUsage is how full a mailbox is.
type MailboxUsage struct {
	UsedMB  int `json:"usedMb"`
	LimitMB int `json:"limitMb,omitempty"`
}

// mailUsage asks Dovecot how much each mailbox holds.
func mailUsage(ctx context.Context) map[string]MailboxUsage {
	out := map[string]MailboxUsage{}
	if !haveMail() {
		return out
	}
	r, err := sysx.Run(ctx, time.Minute, nil, "doveadm", "-f", "tab", "quota", "get", "-A")
	if err != nil {
		return out
	}
	sc := bufio.NewScanner(strings.NewReader(r.Output))
	for sc.Scan() {
		// username, quota name, type, value, limit, percent
		f := strings.Split(sc.Text(), "\t")
		if len(f) < 5 || f[2] != "STORAGE" {
			continue
		}
		used, err := strconv.Atoi(f[3])
		if err != nil {
			continue
		}
		u := MailboxUsage{UsedMB: (used + 1023) / 1024}
		if limit, err := strconv.Atoi(f[4]); err == nil {
			u.LimitMB = limit / 1024
		}
		out[strings.ToLower(f[0])] = u
	}
	return out
}

// mailLog is the end of the mail servers' log, only the lines naming the
// domain if one is given.
func mailLog(ctx context.Context, domain string, lines int) string {
	if lines <= 0 || lines > 1000 {
		lines = 200
	}
	r, _ := sysx.Run(ctx, 30*time.Second, nil, "journalctl", "--no-pager", "--quiet", "--no-hostname", "--output", "short-iso",
		"--lines", "5000", "--unit", "postfix", "--unit", "postfix@*", "--unit", "dovecot", "--unit", "opendkim")
	all := strings.Split(strings.TrimSpace(r.Output), "\n")
	var keep []string
	for _, l := range all {
		if l == "" || (domain != "" && !strings.Contains(strings.ToLower(l), "@"+domain) && !strings.Contains(strings.ToLower(l), " "+domain)) {
			continue
		}
		keep = append(keep, l)
	}
	return strings.Join(keep[max(0, len(keep)-lines):], "\n")
}
