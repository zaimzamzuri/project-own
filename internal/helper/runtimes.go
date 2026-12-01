package helper

// Runtime versions for sites' apps: an official build, downloaded the first
// time a site needs it, checked against the SHA-256 pinned in package
// runtimes, and unpacked under /opt/own/runtimes where only root can change
// it. Sites read and run it; each site's app still runs as its own user.

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/runtimes"
	"github.com/projectownhq/own/internal/sysx"
)

var runtimeMu sync.Mutex

// siteRuntime is the build a site's app runs on, if it has one.
func siteRuntime(s ols.Site) (runtimes.Build, bool) {
	if !s.RunsApp() {
		return runtimes.Build{}, false
	}
	b, ok, err := runtimes.Parse(s.Kind, s.Runtime)
	return b, ok && err == nil
}

// ensureRuntime makes sure a build is unpacked, downloading it if needed.
func ensureRuntime(ctx context.Context, b runtimes.Build, log *logBuf) error {
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	marker := filepath.Join(b.Dir(), ".own-build")
	want := b.Version + " " + b.SHA256
	if got, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(got)) == want {
		return nil
	}
	if err := os.MkdirAll(runtimes.Root, 0o755); err != nil {
		return err
	}
	log.Printf("Downloading %s %s (once for every site that uses it)", b.Runtime, b.Version)
	tmp := b.Dir() + ".new"
	archive := b.Dir() + ".download"
	os.RemoveAll(tmp)
	defer os.RemoveAll(tmp)
	defer os.Remove(archive)
	if err := downloadChecked(ctx, b.URL, archive, b.SHA256); err != nil {
		return fmt.Errorf("couldn't download %s %s: %w", b.Runtime, b.Version, err)
	}
	if b.Format == "source" {
		if err := buildFromSource(ctx, b, archive, tmp, log); err != nil {
			return err
		}
	} else if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	switch b.Format {
	case "source":
	case "tar.gz", "tar.xz":
		if r, err := sysx.Run(ctx, 10*time.Minute, nil, "tar", "-xf", archive, "-C", tmp, "--no-same-owner",
			fmt.Sprintf("--strip-components=%d", b.Strip)); err != nil {
			return fmt.Errorf("couldn't unpack %s: %s", b.Runtime, sysx.Tail(r.Output, 3))
		}
	case "zip":
		if err := unzip(archive, tmp, b.Strip); err != nil {
			return fmt.Errorf("couldn't unpack %s: %w", b.Runtime, err)
		}
	default:
		return fmt.Errorf("unknown archive %s", b.Format)
	}
	if err := writeFileAtomic(filepath.Join(tmp, ".own-build"), []byte(want+"\n"), 0o644); err != nil {
		return err
	}
	// Readable and runnable by every site; changeable only by root.
	sysx.Run(ctx, 5*time.Minute, nil, "chmod", "-R", "u+rwX,go+rX,go-w", tmp)
	os.RemoveAll(b.Dir())
	if err := os.Rename(tmp, b.Dir()); err != nil {
		return err
	}
	if b.Format == "source" {
		// A library missing at build time leaves Ruby without the part that
		// needs it, quietly; sites need these.
		r, err := sysx.Run(ctx, time.Minute, nil, filepath.Join(b.BinDir(), "ruby"), "-e",
			`%w[openssl psych zlib socket digest fiddle].each { |l| require l }; puts RUBY_DESCRIPTION`)
		if err != nil {
			os.RemoveAll(b.Dir())
			return fmt.Errorf("Ruby %s was built, but is missing a part sites need: %s", b.Version, sysx.Tail(r.Output, 3))
		}
		log.Printf("Built %s", strings.TrimSpace(r.Output))
	}
	return nil
}

// buildFromSource builds a runtime that has no official builds for Linux
// (Ruby) from its official source, already checked against its SHA-256, into
// tmp, set up to live at b.Dir(). The compiler runs as nobody in a folder of
// its own; only the install step runs as root.
func buildFromSource(ctx context.Context, b runtimes.Build, archive, tmp string, log *logBuf) error {
	if b.Runtime != "ruby" {
		return fmt.Errorf("there's no way to build %s here", b.Runtime)
	}
	log.Printf("Installing what building Ruby needs: a C compiler and the libraries Ruby uses")
	deps := []string{"install", "-y", "-q", "--no-install-recommends", "build-essential", "pkg-config",
		"libssl-dev", "libyaml-dev", "zlib1g-dev", "libffi-dev", "libgmp-dev", "libreadline-dev"}
	if _, err := aptGet(ctx, 20*time.Minute, log, deps...); err != nil {
		if err := aptUpdate(ctx, log); err != nil {
			return errors.New("couldn't refresh the package lists to install what building Ruby needs")
		}
		if r, err := aptGet(ctx, 20*time.Minute, log, deps...); err != nil {
			return fmt.Errorf("couldn't install what building Ruby needs: %s", sysx.Tail(r.Output, 3))
		}
	}
	work := b.Dir() + ".build"
	stage := b.Dir() + ".stage"
	for _, d := range []string{work, stage} {
		os.RemoveAll(d)
		defer os.RemoveAll(d)
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		return err
	}
	if r, err := sysx.Run(ctx, time.Minute, nil, "chown", "nobody:nogroup", work); err != nil {
		return fmt.Errorf("couldn't prepare the build folder: %s", sysx.Tail(r.Output, 2))
	}
	os.Chmod(runtimes.Root, 0o755)
	os.Chmod(archive, 0o644) // checked already; nobody unpacks it
	nobody := func(timeout time.Duration, args ...string) (sysx.Result, error) {
		full := append([]string{"-u", "nobody", "--", "/usr/bin/env", "-i", "PATH=/usr/local/bin:/usr/bin:/bin",
			"HOME=" + work, "LANG=C.UTF-8", "/bin/sh", "-c", `cd "$0" && exec "$@"`, work}, args...)
		return sysx.Run(ctx, timeout, nil, "runuser", full...)
	}
	if r, err := nobody(5*time.Minute, "tar", "-xzf", archive, "--strip-components=1", "--no-same-owner"); err != nil {
		return fmt.Errorf("couldn't unpack Ruby's source: %s", sysx.Tail(r.Output, 3))
	}
	log.Printf("Building Ruby %s from its official source: once for every site that uses it, about 5 to 15 minutes", b.Version)
	if r, err := nobody(15*time.Minute, "./configure", "--prefix="+b.Dir(), "--disable-install-doc"); err != nil {
		return fmt.Errorf("Ruby's build setup failed: %s", sysx.Tail(r.Output, 5))
	}
	if r, err := nobody(90*time.Minute, "make", "-j", strconv.Itoa(buildJobs())); err != nil {
		return fmt.Errorf("building Ruby failed: %s", sysx.Tail(r.Output, 5))
	}
	if r, err := sysx.Run(ctx, 15*time.Minute, nil, "make", "-C", work, "install", "DESTDIR="+stage); err != nil {
		return fmt.Errorf("installing Ruby failed: %s", sysx.Tail(r.Output, 5))
	}
	os.RemoveAll(tmp)
	return os.Rename(filepath.Join(stage, b.Dir()), tmp)
}

// buildJobs is how many compilers to run at once: one per processor, but
// no more than memory allows (about 1 GB each, to be safe on small servers).
func buildJobs() int {
	n := runtime.NumCPU()
	if byMem := meminfo()["MemTotal"] / 1024 / 1000; byMem < n {
		n = byMem
	}
	return max(n, 1)
}

// downloadIdle is how long a download may go without receiving anything
// before it's dropped and started again.
var downloadIdle = time.Minute

// downloadPause is the wait before the second try (twice that before the
// third).
var downloadPause = 5 * time.Second

// downloadTryMax is the longest one try may take, as long as something
// keeps arriving: a slow route (some download servers are far from some
// servers, at tens of KB/s) still gets there.
var downloadTryMax = 3 * time.Hour

// downloadChecked fetches url to path and checks its SHA-256. A download
// that stalls, breaks off or meets a busy server is tried again, carrying
// on from what already arrived where the server allows it; it gives up
// after three tries that bring nothing new (or twenty in all). One that
// doesn't match its SHA-256 isn't tried again.
func downloadChecked(ctx context.Context, url, path, sum string) error {
	os.Remove(path) // a file left there is never taken as the start of this one
	var err error
	fruitless := 0
	for try := 1; ; try++ {
		var again, progress bool
		again, progress, err = downloadTry(ctx, url, path, sum)
		if !progress {
			fruitless++
		}
		if err == nil || !again || fruitless == 3 || try == 20 || ctx.Err() != nil {
			if err != nil {
				os.Remove(path)
			}
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(min(try, 6)) * downloadPause):
		}
	}
}

// downloadOnce is one try from the start; again says whether another try
// might work.
func downloadOnce(parent context.Context, url, path, sum string) (again bool, err error) {
	os.Remove(path)
	again, _, err = downloadTry(parent, url, path, sum)
	return again, err
}

// downloadTry is one try, carrying on from a part already in path when
// the server sends the rest (206); progress says whether anything arrived.
func downloadTry(parent context.Context, url, path, sum string) (again, progress bool, err error) {
	ctx, cancel := context.WithTimeout(parent, downloadTryMax)
	defer cancel()
	var stalled atomic.Bool
	idle := time.AfterFunc(downloadIdle, func() { stalled.Store(true); cancel() })
	defer idle.Stop()
	defer func() {
		if err != nil && stalled.Load() && parent.Err() == nil {
			err = fmt.Errorf("nothing arrived from %s for %s", url, downloadIdle)
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false, false, err
	}
	// Some download servers (Wikimedia's among them) ask clients to say
	// who they are.
	req.Header.Set("User-Agent", "Project-OWN (+https://github.com/zaimzamzuri/project-own)")
	var have int64
	if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
		have = st.Size()
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return true, false, err
	}
	defer resp.Body.Close()
	h := sha256.New()
	var f *os.File
	switch {
	case have > 0 && resp.StatusCode == http.StatusPartialContent &&
		strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", have)):
		// the rest of it: what's here goes into the checksum first
		if f, err = os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0); err != nil {
			return false, false, err
		}
		if n, err := io.Copy(h, io.LimitReader(f, have)); err != nil || n != have {
			f.Close()
			os.Remove(path)
			return true, false, fmt.Errorf("the part already downloaded couldn't be read again: %v", err)
		}
		if _, err := f.Seek(have, io.SeekStart); err != nil {
			f.Close()
			return false, false, err
		}
	case resp.StatusCode == http.StatusOK:
		have = 0 // the server sent it all again
		if f, err = os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600); err != nil {
			return false, false, err
		}
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable || resp.StatusCode == http.StatusPartialContent:
		os.Remove(path) // the part here doesn't fit: from the start next time
		return true, false, fmt.Errorf("%s answered %s", url, resp.Status)
	default:
		busy := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return busy, false, fmt.Errorf("%s answered %s", url, resp.Status)
	}
	n, err := io.Copy(io.MultiWriter(f, h), &idleReader{r: io.LimitReader(resp.Body, 1<<30-have), t: idle})
	progress = n > 0
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return true, progress, err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sum {
		os.Remove(path)
		return false, progress, fmt.Errorf("it doesn't match its SHA-256 (got %s), so it wasn't used", got)
	}
	return false, progress, nil
}

// idleReader puts off a timer each time something arrives.
type idleReader struct {
	r io.Reader
	t *time.Timer
}

func (i *idleReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	if n > 0 {
		i.t.Reset(downloadIdle)
	}
	return n, err
}

// unzip unpacks a zip file into dir, dropping strip leading folders, and
// refusing any name that would land outside dir.
func unzip(archive, dir string, strip int) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, f := range z.File {
		parts := strings.Split(strings.Trim(filepath.ToSlash(f.Name), "/"), "/")
		if len(parts) <= strip {
			continue
		}
		rel := filepath.Join(parts[strip:]...)
		dest := filepath.Join(dir, rel)
		if !strings.HasPrefix(dest, filepath.Clean(dir)+string(os.PathSeparator)) {
			return errors.New("a file in it would land outside its folder")
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if f.Mode()&0o111 != 0 || !strings.Contains(filepath.Base(rel), ".") {
			mode = 0o755 // programs such as bun and deno
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err == nil {
			_, err = io.Copy(out, io.LimitReader(rc, 1<<30))
			out.Close()
		}
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// sha256File is a file's SHA-256, or "" if it can't be read.
func sha256File(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}
