package helper

// Offsite copies: each site's backup store, already encrypted by restic, is
// mirrored to one place off this server with rclone: S3-compatible storage
// (AWS, Backblaze B2, Cloudflare R2, Wasabi, MinIO...) or SFTP to another
// server, a NAS or a PC. The backup keys never go there; they're in the
// owner's recovery kit.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

const (
	offsiteConf       = "/etc/own/offsite.conf" // rclone's settings, with the secret key: root only
	offsiteKey        = "/etc/own/offsite-key"  // SSH key for SFTP destinations
	offsiteKnownHosts = "/etc/own/offsite-known-hosts"
	offsiteRemote     = "own-offsite"
)

var (
	bucketRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionRe    = regexp.MustCompile(`^[a-z0-9-]{0,32}$`)
	accessKeyRe = regexp.MustCompile(`^[A-Za-z0-9+/=._-]{3,128}$`)
	secretKeyRe = regexp.MustCompile(`^[A-Za-z0-9+/=._-]{8,128}$`)
	sftpUserRe  = regexp.MustCompile(`^[a-z_][a-z0-9_.-]{0,31}$`)
	offPathRe   = regexp.MustCompile(`^[A-Za-z0-9._/-]{0,200}$`)
	rcloneVerRe = regexp.MustCompile(`rclone v(\d+)\.(\d+)`)
)

// OffsiteConfig is where offsite copies go. SecretKey is only sent when
// it's set or changed, and never comes back.
type OffsiteConfig struct {
	Kind      string `json:"kind"` // s3, sftp, drive (Google Drive) or onedrive
	Endpoint  string `json:"endpoint,omitempty"`
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	AccessKey string `json:"accessKey,omitempty"`
	SecretKey string `json:"secretKey,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	User      string `json:"user,omitempty"`
	Path      string `json:"path"`
	// Token, for Google Drive and OneDrive, is what `rclone authorize`
	// prints; like SecretKey it's only sent when set, and never comes back.
	Token string `json:"token,omitempty"`
	// OneDrive's drive, found with its token.
	driveID, driveType string
}

// Check validates the settings strictly: they end up in rclone's settings
// file, so nothing may carry a line break or an option.
func (c *OffsiteConfig) Check() error {
	c.Path = strings.Trim(c.Path, "/")
	if !offPathRe.MatchString(c.Path) || strings.Contains("/"+c.Path+"/", "/../") || strings.HasPrefix(c.Path, "-") {
		return errors.New("the folder can have letters, digits, dots, dashes and slashes")
	}
	switch c.Kind {
	case "s3":
		if !bucketRe.MatchString(c.Bucket) {
			return errors.New("that isn't a valid bucket name")
		}
		if !regionRe.MatchString(c.Region) {
			return errors.New("that isn't a valid region")
		}
		if !accessKeyRe.MatchString(c.AccessKey) {
			return errors.New("that access key doesn't look right")
		}
		if c.SecretKey != "" && !secretKeyRe.MatchString(c.SecretKey) {
			return errors.New("that secret key doesn't look right")
		}
		if c.Endpoint != "" {
			u, err := url.Parse(c.Endpoint)
			if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
				return errors.New("the endpoint should look like https://s3.example.com")
			}
			// Plain http would send the keys in the clear; only allow it
			// inside the server or the local network.
			if u.Scheme != "https" && !(u.Scheme == "http" && localHost(u.Hostname())) {
				return errors.New("the endpoint must use https")
			}
			c.Endpoint = u.Scheme + "://" + u.Host
		}
		c.Host, c.Port, c.User = "", 0, ""
	case "sftp":
		if net.ParseIP(c.Host) == nil && validate.Domain(c.Host) != nil && c.Host != "localhost" {
			return errors.New("that isn't a valid host name or IP address")
		}
		if c.Port == 0 {
			c.Port = 22
		}
		if c.Port < 1 || c.Port > 65535 {
			return errors.New("the port must be between 1 and 65535")
		}
		if !sftpUserRe.MatchString(c.User) {
			return errors.New("that isn't a valid user name")
		}
		c.Endpoint, c.Region, c.Bucket, c.AccessKey, c.SecretKey = "", "", "", "", ""
	case "drive", "onedrive":
		if c.Path == "" {
			c.Path = "Project-OWN-backups"
		}
		if c.Token != "" {
			t, err := checkToken(c.Token)
			if err != nil {
				return err
			}
			c.Token = t
		}
		c.Endpoint, c.Region, c.Bucket, c.AccessKey, c.SecretKey, c.Host, c.Port, c.User = "", "", "", "", "", "", 0, ""
	default:
		return errors.New("choose S3-compatible storage, SFTP, Google Drive or OneDrive")
	}
	return nil
}

// checkToken reads what `rclone authorize` printed (it may come with the
// lines around it) and returns the token as one line of JSON.
func checkToken(text string) (string, error) {
	start, end := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if start < 0 || end < start {
		return "", errors.New("paste the token that rclone authorize printed: it starts with { and ends with }")
	}
	var t struct {
		AccessToken  string `json:"access_token"`
		TokenType    string `json:"token_type"`
		RefreshToken string `json:"refresh_token"`
		Expiry       string `json:"expiry"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &t); err != nil || t.AccessToken == "" || t.RefreshToken == "" {
		return "", errors.New("that token couldn't be read; run rclone authorize again and paste all of it")
	}
	out, _ := json.Marshal(t)
	if strings.ContainsAny(string(out), "\r\n") {
		return "", errors.New("that token couldn't be read")
	}
	return string(out), nil
}

func localHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// target is where copies go, as rclone names it.
func (c OffsiteConfig) target() string {
	if c.Kind == "drive" || c.Kind == "onedrive" {
		return offsiteRemote + ":" + c.Path
	}
	if c.Kind == "s3" {
		return strings.TrimSuffix(offsiteRemote+":"+c.Bucket+"/"+c.Path, "/")
	}
	return offsiteRemote + ":" + c.Path
}

// rcloneConf is rclone's settings file for this destination.
func (c OffsiteConfig) rcloneConf(secret string, knownHosts bool) string {
	var b strings.Builder
	b.WriteString("# Written by Project OWN: where offsite copies of backups go.\n[" + offsiteRemote + "]\n")
	if c.Kind == "s3" {
		provider := "Other"
		if c.Endpoint == "" {
			provider = "AWS"
		}
		fmt.Fprintf(&b, "type = s3\nprovider = %s\naccess_key_id = %s\nsecret_access_key = %s\n", provider, c.AccessKey, secret)
		if c.Endpoint != "" {
			fmt.Fprintf(&b, "endpoint = %s\n", c.Endpoint)
		}
		// the region given, else the one in a Backblaze or Wasabi
		// endpoint, else us-east-1 (what rclone signs with anyway)
		fmt.Fprintf(&b, "region = %s\n", s3Region(c))
		b.WriteString("no_check_bucket = true\n")
	} else if c.Kind == "drive" {
		// drive.file: Project OWN only sees the files it made, never the rest of the Drive.
		fmt.Fprintf(&b, "type = drive\nscope = drive.file\ntoken = %s\n", secret)
	} else if c.Kind == "onedrive" {
		fmt.Fprintf(&b, "type = onedrive\ntoken = %s\ndrive_id = %s\ndrive_type = %s\n", secret, c.driveID, c.driveType)
	} else {
		fmt.Fprintf(&b, "type = sftp\nhost = %s\nuser = %s\nport = %d\nkey_file = %s\n", c.Host, c.User, c.Port, offsiteKey)
		if knownHosts {
			fmt.Fprintf(&b, "known_hosts_file = %s\n", offsiteKnownHosts)
		}
	}
	return b.String()
}

func init() {
	register("offsite.key", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		pub, err := offsiteSSHKey(ctx)
		return map[string]string{"publicKey": pub}, err
	})
	register("offsite.configure", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var c OffsiteConfig
		if err := decode(raw, &c); err != nil {
			return nil, err
		}
		return nil, offsiteConfigure(ctx, c, log)
	})
	register("offsite.remove", func(ctx context.Context, _ json.RawMessage, log *logBuf) (any, error) {
		os.Remove(offsiteConf)
		os.Remove(offsiteConf + ".json")
		log.Printf("Offsite copies are off. What's already there stays there.")
		return nil, nil
	})
	register("offsite.copy", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			SiteID string `json:"siteId"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, offsiteCopy(ctx, a.SiteID, log)
	})
	register("offsite.list", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return offsiteList(ctx)
	})
}

func haveRclone() bool { _, err := exec.LookPath("rclone"); return err == nil }

// rcloneAtLeast says whether the installed rclone is at least major.minor.
func rcloneAtLeast(ctx context.Context, major, minor int) bool {
	r, err := sysx.Run(ctx, 20*time.Second, nil, "rclone", "version")
	if err != nil {
		return false
	}
	m := rcloneVerRe.FindStringSubmatch(r.Output)
	if m == nil {
		return false
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	return a > major || (a == major && b >= minor)
}

// offsiteSSHKey makes (once) and returns the key this server uses to sign in
// to an SFTP destination.
func offsiteSSHKey(ctx context.Context) (string, error) {
	if !fileExists(offsiteKey) {
		os.MkdirAll(filepath.Dir(offsiteKey), 0o755)
		host, _ := os.Hostname()
		r, err := sysx.Run(ctx, 30*time.Second, nil, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "project-own backups "+host, "-f", offsiteKey)
		if err != nil {
			return "", fmt.Errorf("couldn't make a key: %s", sysx.Tail(r.Output, 2))
		}
	}
	os.Chmod(offsiteKey, 0o600)
	b, err := os.ReadFile(offsiteKey + ".pub")
	return strings.TrimSpace(string(b)), err
}

// offsiteConfigure checks it can write to the destination before saving it.
func offsiteConfigure(ctx context.Context, c OffsiteConfig, log *logBuf) error {
	if err := c.Check(); err != nil {
		return err
	}
	if !haveRclone() {
		if err := installPackages(ctx, []string{"rclone"}, log); err != nil {
			return fmt.Errorf("couldn't install rclone: %w", err)
		}
	}
	secret := c.SecretKey
	if c.Kind == "s3" && secret == "" {
		secret = savedSecret()
		if secret == "" {
			return errors.New("enter the secret key")
		}
	}
	if c.Kind == "drive" || c.Kind == "onedrive" {
		secret = c.Token
		if secret == "" {
			secret = savedLine("token = ") // rclone keeps it fresh in its settings
			if secret == "" {
				return errors.New("paste the token that rclone authorize printed")
			}
		}
		if c.Kind == "onedrive" {
			id, kind, err := oneDriveOf(ctx, secret)
			if err != nil {
				return err
			}
			c.driveID, c.driveType = id, kind
		}
	}
	knownHosts := false
	if c.Kind == "sftp" {
		if _, err := offsiteSSHKey(ctx); err != nil {
			return err
		}
		// Trust the destination's host key the first time, then insist on it
		// (rclone 1.55 and later; older ones can't check it).
		if rcloneAtLeast(ctx, 1, 55) {
			r, err := sysx.Run(ctx, 30*time.Second, nil, "ssh-keyscan", "-p", strconv.Itoa(c.Port), "-T", "10", c.Host)
			if err == nil && strings.TrimSpace(r.Output) != "" {
				if err := writeFileAtomic(offsiteKnownHosts, []byte(r.Output), 0o600); err == nil {
					knownHosts = true
				}
			}
		}
	}
	tmp := offsiteConf + ".new"
	if err := writeFileAtomic(tmp, []byte(c.rcloneConf(secret, knownHosts)), 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	log.Printf("Checking that this server can write there")
	test := c.target() + "/.project-own-check"
	if r, err := rclone(ctx, tmp, time.Minute, "mkdir", c.target()); err != nil {
		return fmt.Errorf("couldn't reach it: %s", rcloneError(r.Output))
	}
	if r, err := sysx.RunInput(ctx, time.Minute, "Project OWN can write here.\n", "rclone", "--config", tmp, "rcat", test); err != nil {
		return fmt.Errorf("couldn't write there: %s", rcloneError(r.Output))
	}
	if r, err := rclone(ctx, tmp, time.Minute, "deletefile", test); err != nil {
		return fmt.Errorf("could write but not delete there (deleting is needed to clear out old backups): %s", rcloneError(r.Output))
	}
	c.SecretKey = "" // only rclone's settings hold it
	plain, _ := json.Marshal(c)
	if err := writeFileAtomic(offsiteConf+".json", plain, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, offsiteConf); err != nil {
		return err
	}
	log.Printf("Connected. Backups will be copied there after each one is taken.")
	return nil
}

// savedSecret is the secret key from the current settings, so changing
// other settings doesn't mean typing it again.
func savedSecret() string { return savedLine("secret_access_key = ") }

// savedLine is a setting from rclone's saved settings file.
func savedLine(prefix string) string {
	b, err := os.ReadFile(offsiteConf)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, prefix); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

var driveIDRe = regexp.MustCompile(`^[A-Za-z0-9!_.-]{1,200}$`)

// oneDriveOf finds the OneDrive a token opens, as rclone needs it named.
func oneDriveOf(ctx context.Context, token string) (id, kind string, err error) {
	var t struct {
		AccessToken string `json:"access_token"`
	}
	json.Unmarshal([]byte(token), &t)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://graph.microsoft.com/v1.0/me/drive", nil)
	req.Header.Set("Authorization", "Bearer "+t.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("couldn't reach OneDrive: %v", err)
	}
	defer resp.Body.Close()
	var d struct {
		ID        string `json:"id"`
		DriveType string `json:"driveType"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d) != nil {
		return "", "", fmt.Errorf("OneDrive didn't accept the token (%s): run rclone authorize \"onedrive\" again", resp.Status)
	}
	if !driveIDRe.MatchString(d.ID) || (d.DriveType != "personal" && d.DriveType != "business" && d.DriveType != "documentLibrary") {
		return "", "", errors.New("OneDrive answered with a drive that couldn't be used")
	}
	return d.ID, d.DriveType, nil
}

func rclone(ctx context.Context, conf string, timeout time.Duration, args ...string) (sysx.Result, error) {
	return sysx.Run(ctx, timeout, nil, "rclone", append([]string{"--config", conf}, args...)...)
}

// rcloneError picks the useful line out of rclone's output.
func rcloneError(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := lines[i]; strings.Contains(l, "ERROR") || strings.Contains(l, "Failed") {
			if j := strings.Index(l, ": "); j > 0 && strings.Contains(l[:j], "/") {
				l = l[j+2:]
			}
			return strings.TrimSpace(l)
		}
	}
	return sysx.Tail(out, 2)
}

// offsiteTarget reads where copies go from rclone's settings.
func offsiteTarget() (string, error) {
	var c OffsiteConfig
	b, err := os.ReadFile(offsiteConf + ".json")
	if err != nil || json.Unmarshal(b, &c) != nil {
		return "", errors.New("offsite copies aren't set up")
	}
	return c.target(), nil
}

// offsiteCopy mirrors one site's backup store to the destination: what
// the keep rule removed here is removed there too.
func offsiteCopy(ctx context.Context, siteID string, log *logBuf) error {
	if err := validate.ID(siteID); err != nil {
		return err
	}
	target, err := offsiteTarget()
	if err != nil {
		return err
	}
	if !fileExists(filepath.Join(repoPath(siteID), "config")) {
		return nil // no backups yet
	}
	defer lockSite(siteID)()
	start := time.Now()
	r, err := sysx.Run(ctx, 6*time.Hour, nil, "nice", "-n", "10", "rclone", "--config", offsiteConf, "sync",
		repoPath(siteID), target+"/"+siteID, "--transfers", "4", "--retries", "3", "--low-level-retries", "10")
	if err != nil {
		return fmt.Errorf("the offsite copy failed: %s", rcloneError(r.Output))
	}
	log.Printf("Copied offsite in %s", time.Since(start).Round(time.Second))
	return nil
}

// offsiteFetch copies a site's backup store back from the destination: as
// it is, or (S3 storage that keeps versions) as it was at a time, before a
// hacked server deleted or spoiled it.
func offsiteFetch(ctx context.Context, siteID string, at time.Time, log *logBuf) error {
	target, err := offsiteTarget()
	if err != nil {
		return errors.New("set up offsite copies first, with the same place the old server used")
	}
	if err := os.MkdirAll(backupRoot, 0o700); err != nil {
		return err
	}
	args := []string{"--config", offsiteConf, "copy", target + "/" + siteID, repoPath(siteID), "--transfers", "4", "--retries", "3"}
	if !at.IsZero() {
		flag, err := versionAt(ctx, at)
		if err != nil {
			return err
		}
		args = append(args, flag...)
		log.Printf("Fetching the backups as they were at %s UTC", at.UTC().Format("2 Jan 2006 15:04"))
	}
	r, err := sysx.Run(ctx, 6*time.Hour, nil, "rclone", args...)
	if err != nil {
		return fmt.Errorf("couldn't fetch the backups: %s", rcloneError(r.Output))
	}
	if !fileExists(filepath.Join(repoPath(siteID), "config")) {
		os.RemoveAll(repoPath(siteID))
		return errors.New("there are no backups of this site in the offsite copy")
	}
	return nil
}

// offsiteList returns the IDs of the sites with backups at the destination.
func offsiteList(ctx context.Context) ([]string, error) {
	target, err := offsiteTarget()
	if err != nil {
		return nil, err
	}
	r, err := sysx.Run(ctx, 2*time.Minute, nil, "rclone", "--config", offsiteConf, "lsf", "--dirs-only", target)
	if err != nil {
		return nil, fmt.Errorf("couldn't list the offsite copy: %s", rcloneError(r.Output))
	}
	ids := []string{}
	for _, l := range strings.Split(r.Output, "\n") {
		if id := strings.TrimSuffix(strings.TrimSpace(l), "/"); validate.ID(id) == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}
