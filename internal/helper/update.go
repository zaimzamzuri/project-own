package helper

// Updating Project OWN itself: download a release from GitHub, check it
// against the release's SHA-256 list (the same check the installer makes),
// swap the program in place and restart the panel and helper. Nothing is
// contacted unless someone asks to check or update.

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/sysx"
)

// ReleaseRepo is where releases are published.
const ReleaseRepo = "zaimzamzuri/project-own"

// ownBinary is the program; tests point it elsewhere.
var ownBinary = "/usr/local/bin/own"

var tagRe = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$`)

// Release is the newest published version.
type Release struct {
	Tag   string `json:"tag"`
	URL   string `json:"url"`
	Notes string `json:"notes"`
	Date  string `json:"date"`
}

func init() {
	register("self.check", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return latestRelease(ctx)
	})
	register("self.update", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a struct {
			Tag string `json:"tag"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		return nil, selfUpdate(ctx, a.Tag, log)
	})
}

var httpClient = &http.Client{Timeout: 5 * time.Minute}

// Where GitHub is asked; tests point these at a server of their own.
var (
	githubAPI = "https://api.github.com"
	githubWeb = "https://github.com"
)

func latestRelease(ctx context.Context) (Release, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, githubAPI+"/repos/"+ReleaseRepo+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return Release{}, fmt.Errorf("couldn't reach GitHub to check for updates: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		// GitHub's API answers only 60 questions an hour from one address,
		// and servers that share an address (behind a cloud's or a mobile
		// carrier's NAT) can use them up between them. The release page
		// isn't limited that way.
		r, perr := latestFromPage(ctx)
		if perr != nil {
			return Release{}, fmt.Errorf("GitHub is limiting questions from this server's address (%d), and its release page didn't help either: %w", resp.StatusCode, perr)
		}
		return r, nil
	}
	if resp.StatusCode != 200 {
		return Release{}, fmt.Errorf("GitHub answered %d when asked for the latest release", resp.StatusCode)
	}
	var r struct {
		Tag     string `json:"tag_name"`
		URL     string `json:"html_url"`
		Body    string `json:"body"`
		Date    string `json:"published_at"`
		Draft   bool   `json:"draft"`
		PreRels bool   `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&r); err != nil {
		return Release{}, err
	}
	if !tagRe.MatchString(r.Tag) {
		return Release{}, fmt.Errorf("the latest release has an unexpected name %q", r.Tag)
	}
	if len(r.Body) > 4000 {
		r.Body = r.Body[:4000] + "..."
	}
	return Release{Tag: r.Tag, URL: r.URL, Notes: r.Body, Date: r.Date}, nil
}

// latestFromPage reads the latest release's name from where GitHub's
// "latest release" page redirects (…/releases/tag/vX.Y.Z). It has no notes:
// the panel links to the release instead.
func latestFromPage(ctx context.Context) (Release, error) {
	c := &http.Client{
		Timeout:       time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, githubWeb+"/"+ReleaseRepo+"/releases/latest", nil)
	resp, err := c.Do(req)
	if err != nil {
		return Release{}, err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	prefix := githubWeb + "/" + ReleaseRepo + "/releases/tag/"
	loc := resp.Header.Get("Location")
	if resp.StatusCode/100 != 3 || !strings.HasPrefix(loc, prefix) {
		return Release{}, fmt.Errorf("the release page answered %d", resp.StatusCode)
	}
	tag := strings.TrimPrefix(loc, prefix)
	if !tagRe.MatchString(tag) {
		return Release{}, fmt.Errorf("the latest release has an unexpected name %q", tag)
	}
	return Release{Tag: tag, URL: loc}, nil
}

// Releases from v0.21.1 on are signed: SHA256SUMS.sig is an Ed25519
// signature over SHA256SUMS, made by the release workflow with a key only
// it holds. This is the public half, the same as in install/install.sh and
// install/release-key.pem.
const releaseKeyPEM = `-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAsCNPufe4G7JEZIKKMgHQuczsHUUqMan48y3Ni6LP94o=
-----END PUBLIC KEY-----
`

// firstSigned is the first signed release.
const firstSigned = "v0.21.1"

var releaseKey = mustKey(releaseKeyPEM)

// RunningVersion is this program's version (main sets it).
var RunningVersion = ""

func mustKey(p string) ed25519.PublicKey {
	block, _ := pem.Decode([]byte(p))
	if block == nil {
		panic("release key: not PEM")
	}
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		panic("release key: " + err.Error())
	}
	return k.(ed25519.PublicKey)
}

// checkSignature refuses a checksum list that isn't signed by the release
// key. Only a test build (a version with a dash, such as 0.1.0-dev) may
// install one of the releases from before signing began, unsigned, so the
// update can be tested against them; a real release never does.
func checkSignature(ctx context.Context, base, tag string, sums []byte, log *logBuf) error {
	sig, err := download(ctx, base+"SHA256SUMS.sig", 4<<10)
	if err == nil {
		if len(sig) != ed25519.SignatureSize || !ed25519.Verify(releaseKey, sums, sig) {
			return errors.New("the release's signature doesn't match Project OWN's release key, so nothing was changed")
		}
		log.Printf("Signature checked")
		return nil
	}
	if olderRelease(tag, firstSigned) && strings.Contains(RunningVersion, "-") {
		log.Printf("%s was made before releases were signed: checked against its checksum list only (allowed for test builds)", tag)
		return nil
	}
	return fmt.Errorf("couldn't get the release's signature, so nothing was changed: %w", err)
}

// olderRelease reports whether release a (v0.21.0) is older than b (v0.21.1).
func olderRelease(a, b string) bool {
	pa, pb := releaseParts(a), releaseParts(b)
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return false
}

func releaseParts(v string) [3]int {
	var out [3]int
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "-")
	for i, p := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

func download(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d for %s", resp.StatusCode, url)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func selfUpdate(ctx context.Context, tag string, log *logBuf) error {
	if !tagRe.MatchString(tag) {
		return errors.New("pick a release such as v0.2.0")
	}
	if watching(ctx) {
		return errors.New("the last update is still being checked; try again in a few minutes")
	}
	arch := runtime.GOARCH
	base := "https://github.com/" + ReleaseRepo + "/releases/download/" + tag + "/"
	log.Printf("Downloading Project OWN %s (%s)", tag, arch)
	sums, err := download(ctx, base+"SHA256SUMS", 64<<10)
	if err != nil {
		return fmt.Errorf("couldn't download the checksum list: %w", err)
	}
	if err := checkSignature(ctx, base, tag, sums, log); err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[1] == "own-linux-"+arch {
			want = f[0]
		}
	}
	if len(want) != 64 {
		return fmt.Errorf("the release has no checksum for own-linux-%s", arch)
	}
	bin, err := download(ctx, base+"own-linux-"+arch, 100<<20)
	if err != nil {
		return fmt.Errorf("couldn't download the program: %w", err)
	}
	sum := sha256.Sum256(bin)
	if hex.EncodeToString(sum[:]) != want {
		return errors.New("the download didn't match its checksum, so nothing was changed")
	}
	log.Printf("Download checked")
	tmp := ownBinary + ".new"
	if err := os.WriteFile(tmp, bin, 0o755); err != nil {
		return err
	}
	if r, err := sysx.Run(ctx, 30*time.Second, nil, tmp, "version"); err != nil || !strings.Contains(r.Output, strings.TrimPrefix(tag, "v")) {
		os.Remove(tmp)
		return fmt.Errorf("the new program didn't start properly, so nothing was changed: %s", sysx.Tail(r.Output, 2))
	}
	os.Rename(ownBinary, ownBinary+".previous") // it checks the new one, and comes back if that doesn't work
	if err := os.Rename(tmp, ownBinary); err != nil {
		os.Rename(ownBinary+".previous", ownBinary)
		return err
	}
	log.Printf("Installed %s; restarting the panel and helper in a few seconds (you stay signed in)", tag)
	startWatch(ctx, tag, log)
	// Restart after this answer has gone back to the panel.
	r, err := sysx.Run(ctx, 30*time.Second, nil, "systemd-run", "--unit=own-update-restart-"+strconv.FormatInt(time.Now().Unix(), 10),
		"--on-active=3", "--timer-property=AccuracySec=1s", "--timer-property=RemainAfterElapse=no", "--collect",
		"--description=Project OWN: restart after an update",
		"/bin/systemctl", "restart", "own-helper.service", "own-panel.service")
	if err != nil {
		log.Raw(r.Output)
		return errors.New("updated, but couldn't schedule the restart; run: sudo systemctl restart own-helper own-panel")
	}
	return nil
}
