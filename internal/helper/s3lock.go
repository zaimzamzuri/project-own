package helper

// Whether an S3 destination keeps backups a hacked server can't delete:
// the bucket keeps old versions of every file (versioning), and Object Lock
// holds each version for a while after it's written. A server with its key
// can then only hide files (a delete adds a marker); the versions stay
// until the lock runs out, and a site can be brought back as it was before
// the trouble (rclone's --s3-version-at). Two signed GETs read the bucket's
// settings; rclone has no command for them.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// OffsiteProtection is what the destination does about deletes.
type OffsiteProtection struct {
	Checked    bool   `json:"checked"`              // an S3 destination whose settings could be read
	Versioning string `json:"versioning,omitempty"` // Enabled, Suspended or ""
	Locked     bool   `json:"locked"`               // Object Lock is on
	Mode       string `json:"mode,omitempty"`       // COMPLIANCE or GOVERNANCE: the default lock on new files
	Days       int    `json:"days,omitempty"`       // how long each file is held
	Protected  bool   `json:"protected"`            // versions kept and held for Days in compliance mode
	Partly     bool   `json:"partly,omitempty"`     // held in governance mode: a key allowed to bypass it can still delete
	RestoreAt  bool   `json:"restoreAt"`            // this server's rclone can fetch backups as they were at a time
	Problem    string `json:"problem,omitempty"`
}

func init() {
	register("offsite.protection", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return offsiteProtection(ctx), nil
	})
}

func offsiteProtection(ctx context.Context) OffsiteProtection {
	var p OffsiteProtection
	var c OffsiteConfig
	b, err := os.ReadFile(offsiteConf + ".json")
	if err != nil || json.Unmarshal(b, &c) != nil || c.Kind != "s3" {
		return p
	}
	p.RestoreAt = rcloneAtLeast(ctx, 1, 59)
	secret := savedSecret()
	var ver struct {
		Status string `xml:"Status"`
	}
	body, code, err := s3Get(ctx, c, secret, "versioning")
	if err != nil || code != http.StatusOK || xml.Unmarshal(body, &ver) != nil {
		p.Problem = "couldn't read the bucket's settings: " + s3Problem(body, code, err)
		return p
	}
	p.Checked, p.Versioning = true, ver.Status
	var lock struct {
		Enabled string `xml:"ObjectLockEnabled"`
		Rule    struct {
			Default struct {
				Mode  string `xml:"Mode"`
				Days  int    `xml:"Days"`
				Years int    `xml:"Years"`
			} `xml:"DefaultRetention"`
		} `xml:"Rule"`
	}
	body, code, err = s3Get(ctx, c, secret, "object-lock")
	if err == nil && code == http.StatusOK && xml.Unmarshal(body, &lock) == nil {
		d := lock.Rule.Default
		p.Locked, p.Mode, p.Days = lock.Enabled == "Enabled", strings.ToUpper(d.Mode), d.Days+365*d.Years
	}
	held := p.Versioning == "Enabled" && p.Locked && p.Days > 0
	p.Protected = held && p.Mode == "COMPLIANCE"
	p.Partly = held && p.Mode == "GOVERNANCE"
	return p
}

// setAsideFor moves a backup store that's already here out of the way when
// it's to be fetched as it was at a time (the store here may be what went
// wrong). Nothing is deleted: it waits beside, with the time in its name.
func setAsideFor(id string, at time.Time, log *logBuf) {
	if at.IsZero() || !fileExists(filepath.Join(repoPath(id), "config")) {
		return
	}
	aside := repoPath(id) + ".before-" + time.Now().UTC().Format("20060102-150405")
	if os.Rename(repoPath(id), aside) == nil {
		log.Printf("The backups already on this server were set aside in %s", aside)
	}
}

// versionAt is rclone's flag for reading the destination as it was at a
// time: only S3 storage keeps the versions, and only rclone 1.59 and
// newer reads them (not Ubuntu 22.04's 1.53).
func versionAt(ctx context.Context, at time.Time) ([]string, error) {
	var c OffsiteConfig
	if b, err := os.ReadFile(offsiteConf + ".json"); err != nil || json.Unmarshal(b, &c) != nil || c.Kind != "s3" {
		return nil, errors.New("only S3-compatible storage keeps earlier versions to go back to")
	}
	ago := time.Since(at)
	if ago <= 0 {
		return nil, errors.New("pick a time in the past")
	}
	if !rcloneAtLeast(ctx, 1, 59) {
		return nil, errors.New("going back to a time needs rclone 1.59 or newer, and this system's is older (as on Ubuntu 22.04): bring the site back on a newer system, such as Ubuntu 24.04 or Debian 12")
	}
	// a duration, so the server's time zone doesn't matter
	return []string{"--s3-version-at", fmt.Sprintf("%ds", int(ago.Seconds())+1)}, nil
}

func s3Problem(body []byte, code int, err error) string {
	if err != nil {
		return err.Error()
	}
	var e struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if xml.Unmarshal(body, &e) == nil && e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("the storage answered %d", code)
}

var regionInHost = regexp.MustCompile(`^s3\.([a-z0-9-]+)\.(backblazeb2\.com|wasabisys\.com)$`)

// s3Region is the region a request is signed for: the one given, or the
// one in a Backblaze or Wasabi endpoint, or us-east-1.
func s3Region(c OffsiteConfig) string {
	if c.Region != "" {
		return c.Region
	}
	if u, err := url.Parse(c.Endpoint); err == nil {
		if m := regionInHost.FindStringSubmatch(u.Hostname()); m != nil {
			return m[1]
		}
	}
	return "us-east-1"
}

// s3Get asks for one of the bucket's settings (?versioning, ?object-lock),
// signed with AWS Signature Version 4.
func s3Get(ctx context.Context, c OffsiteConfig, secret, sub string) ([]byte, int, error) {
	region := s3Region(c)
	scheme, host, path := "https", "", "/"
	if c.Endpoint == "" {
		host = c.Bucket + ".s3." + region + ".amazonaws.com"
	} else {
		u, err := url.Parse(c.Endpoint)
		if err != nil {
			return nil, 0, err
		}
		scheme, host, path = u.Scheme, u.Host, "/"+c.Bucket
	}
	now := time.Now().UTC()
	stamp, day := now.Format("20060102T150405Z"), now.Format("20060102")
	empty := sha256.Sum256(nil)
	payload := hex.EncodeToString(empty[:])
	canonical := strings.Join([]string{http.MethodGet, path, sub + "=",
		"host:" + host, "x-amz-content-sha256:" + payload, "x-amz-date:" + stamp, "",
		"host;x-amz-content-sha256;x-amz-date", payload}, "\n")
	scope := day + "/" + region + "/s3/aws4_request"
	sum := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	key := []byte("AWS4" + secret)
	for _, part := range []string{day, region, "s3", "aws4_request"} {
		key = hmacSHA256(key, part)
	}
	sig := hex.EncodeToString(hmacSHA256(key, toSign))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+host+path+"?"+sub+"=", nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("x-amz-date", stamp)
	req.Header.Set("x-amz-content-sha256", payload)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKey+"/"+scope+", SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature="+sig)
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("the storage redirected") }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return body, resp.StatusCode, err
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}
