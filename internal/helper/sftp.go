package helper

// SFTP for site files. Each site's own Linux user (the one its PHP runs as)
// can sign in over SFTP: files only, no shell, no tunnels. It reaches what
// that site's PHP code can already reach, so it adds no new access; other
// sites stay closed off by their folder permissions. Sign-in is by password
// (set through stdin, never on a command line) and/or SSH keys.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
)

const (
	sftpGroup = "own-sftp"
	sftpConf  = "/etc/ssh/sshd_config.d/own-sftp.conf"
)

// The Match block ends with "Match all", so settings that follow this file
// in the main sshd_config aren't pulled into it.
const sftpConfText = `# Written by Project OWN: SFTP for site users. Files only: no shell,
# no tunnels. Don't edit: the panel rewrites this file.
Match Group ` + sftpGroup + `
    ForceCommand internal-sftp -u 0027
    PasswordAuthentication yes
    PubkeyAuthentication yes
    AllowTcpForwarding no
    AllowAgentForwarding no
    AllowStreamLocalForwarding no
    X11Forwarding no
    PermitTunnel no
    PermitTTY no
Match all
`

var (
	sftpPasswordRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	sshKeyRe       = regexp.MustCompile(`^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp256|ecdsa-sha2-nistp384|ecdsa-sha2-nistp521|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com) [A-Za-z0-9+/=]{40,}( [ -~]{0,100})?$`)
)

// SFTPStatus says whether a site's user can use SFTP.
type SFTPStatus struct {
	Enabled bool     `json:"enabled"`
	User    string   `json:"user"`
	Port    int      `json:"port"`
	Keys    []string `json:"keys"` // public keys allowed, shortened for display
}

func init() {
	register("sftp.status", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		return sftpStatus(ctx, a.Site), nil
	})
	register("sftp.enable", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site     ols.Site `json:"site"`
			Password string   `json:"password"` // "" keeps the current one
			Key      string   `json:"key"`      // a public key to add, or ""
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, sftpEnable(ctx, a.Site, a.Password, strings.TrimSpace(a.Key), log)
	})
	register("sftp.disable", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Site ols.Site `json:"site"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		return nil, sftpDisable(ctx, a.Site, log)
	})
}

func sftpStatus(ctx context.Context, s ols.Site) SFTPStatus {
	st := SFTPStatus{User: s.SysUser, Keys: []string{}}
	if ports := sshPorts(); len(ports) > 0 {
		st.Port = ports[0]
	}
	st.Enabled = inGroup(ctx, s.SysUser, sftpGroup)
	if b, err := os.ReadFile(filepath.Join(s.Root(), ".ssh", "authorized_keys")); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				short := f[0] + " ..." + f[1][max(0, len(f[1])-12):]
				if len(f) > 2 {
					short += " " + strings.Join(f[2:], " ")
				}
				st.Keys = append(st.Keys, short)
			}
		}
	}
	return st
}

func inGroup(ctx context.Context, userName, group string) bool {
	r, err := sysx.Run(ctx, 10*time.Second, nil, "id", "-nG", userName)
	if err != nil {
		return false
	}
	for _, g := range strings.Fields(r.Output) {
		if g == group {
			return true
		}
	}
	return false
}

// ensureSFTPConfig adds the sshd settings and group, checking sshd accepts
// them before reloading it (a broken sshd config could lock everyone out).
func ensureSFTPConfig(ctx context.Context, log *logBuf) error {
	if _, err := exec.LookPath("sshd"); err != nil {
		return errors.New("this server has no SSH server, so SFTP can't work here. Install one with: sudo apt install openssh-server")
	}
	if _, err := user.LookupGroup(sftpGroup); err != nil {
		if r, err := sysx.Run(ctx, 30*time.Second, nil, "groupadd", "--system", sftpGroup); err != nil {
			return fmt.Errorf("couldn't create the %s group: %s", sftpGroup, sysx.Tail(r.Output, 2))
		}
	}
	if b, err := os.ReadFile(sftpConf); err == nil && string(b) == sftpConfText {
		return nil
	}
	if _, err := os.Stat(filepath.Dir(sftpConf)); err != nil {
		return errors.New("this server's SSH doesn't read /etc/ssh/sshd_config.d, so SFTP can't be set up here")
	}
	old, readErr := os.ReadFile(sftpConf)
	if err := writeFileAtomic(sftpConf, []byte(sftpConfText), 0o644); err != nil {
		return err
	}
	// Ubuntu 24.04 starts SSH on demand; until then this folder is missing
	// and sshd -t refuses to check anything.
	os.MkdirAll("/run/sshd", 0o755)
	if r, err := sysx.Run(ctx, 30*time.Second, nil, "sshd", "-t"); err != nil {
		if readErr == nil { // put the previous file back
			writeFileAtomic(sftpConf, old, 0o644)
		} else {
			os.Remove(sftpConf)
		}
		return fmt.Errorf("SSH refused the SFTP settings, so nothing changed: %s", sysx.Tail(r.Output, 2))
	}
	// reload keeps open SSH sessions; ssh.service on Debian and Ubuntu
	for _, unit := range []string{"ssh", "sshd"} {
		if _, err := sysx.Run(ctx, 30*time.Second, nil, "systemctl", "reload", unit); err == nil {
			break
		}
	}
	log.Printf("SFTP turned on in SSH (files only, no shell)")
	return nil
}

func sftpEnable(ctx context.Context, s ols.Site, password, key string, log *logBuf) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if _, err := user.Lookup(s.SysUser); err != nil {
		return fmt.Errorf("the site's user %s doesn't exist", s.SysUser)
	}
	if password != "" && !sftpPasswordRe.MatchString(password) {
		return errors.New("the SFTP password must be one the panel made")
	}
	if key != "" && (len(key) > 4096 || !sshKeyRe.MatchString(key)) {
		return errors.New("that doesn't look like an SSH public key (it starts with ssh-ed25519 or ssh-rsa)")
	}
	if err := ensureSFTPConfig(ctx, log); err != nil {
		return err
	}
	if r, err := sysx.Run(ctx, 30*time.Second, nil, "usermod", "-a", "-G", sftpGroup, s.SysUser); err != nil {
		return fmt.Errorf("couldn't allow SFTP for %s: %s", s.SysUser, sysx.Tail(r.Output, 2))
	}
	if password != "" {
		if r, err := sysx.RunInput(ctx, 30*time.Second, s.SysUser+":"+password+"\n", "chpasswd"); err != nil {
			return fmt.Errorf("couldn't set the password: %s", sysx.Tail(r.Output, 2))
		}
		log.Printf("SFTP password set for %s", s.Domain)
	}
	if key != "" {
		if err := addAuthorizedKey(s, key); err != nil {
			return err
		}
		log.Printf("SSH key added for %s", s.Domain)
	}
	return nil
}

func addAuthorizedKey(s ols.Site, key string) error {
	uid, gid, err := lookupIDs(s.SysUser)
	if err != nil {
		return err
	}
	dir := filepath.Join(s.Root(), ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	os.Chown(dir, uid, gid)
	os.Chmod(dir, 0o700)
	path := filepath.Join(dir, "authorized_keys")
	b, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(b), "\n") {
		if f, g := strings.Fields(line), strings.Fields(key); len(f) >= 2 && f[1] == g[1] {
			return nil // already there
		}
	}
	text := strings.TrimRight(string(b), "\n")
	if text != "" {
		text += "\n"
	}
	text += key + "\n"
	if err := writeFileAtomic(path, []byte(text), 0o600); err != nil {
		return err
	}
	return os.Chown(path, uid, gid)
}

func sftpDisable(ctx context.Context, s ols.Site, log *logBuf) error {
	if _, err := user.Lookup(s.SysUser); err != nil {
		return nil
	}
	sysx.Run(ctx, 30*time.Second, nil, "gpasswd", "-d", s.SysUser, sftpGroup)
	sysx.Run(ctx, 30*time.Second, nil, "usermod", "-L", s.SysUser) // lock the password
	os.Remove(filepath.Join(s.Root(), ".ssh", "authorized_keys"))
	log.Printf("SFTP turned off for %s", s.Domain)
	return nil
}
