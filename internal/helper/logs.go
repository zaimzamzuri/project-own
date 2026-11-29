package helper

// A site's logs, for the panel and for AI assistants: the web server's error
// and access logs for the site, and its PHP errors.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
)

// SiteLog is the end of one of a site's logs.
type SiteLog struct {
	Log  string `json:"log"` // error, access or php
	Text string `json:"text"`
	Note string `json:"note,omitempty"`
}

const (
	defaultLogLines = 100
	maxLogLines     = 1000
	logReadBytes    = 1 << 20 // read at most this much from a log's end
)

func init() {
	register("site.logs", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Site  ols.Site `json:"site"`
			Log   string   `json:"log"`
			Lines int      `json:"lines"`
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := a.Site.Validate(); err != nil {
			return nil, err
		}
		n := a.Lines
		if n <= 0 {
			n = defaultLogLines
		}
		n = min(n, maxLogLines)
		out := SiteLog{Log: a.Log}
		var err error
		switch a.Log {
		case "error", "access":
			web, _, _ := lookupIDs(ols.WebUser)
			out.Text, err = siteLogTail(a.Site.Root(), a.Log+".log", web, n)
		case "php":
			out.Text, err = phpErrors(ctx, a.Site, n)
		default:
			return nil, errors.New("the logs are error, access and php")
		}
		if errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
		if err != nil {
			return nil, err
		}
		if out.Text == "" {
			out.Note = "Nothing logged yet."
		}
		return out, nil
	})
}

// siteLogTail reads the end of a log in the site's logs folder. The site's
// own user owns the folder above it, so it could swap "logs" for a link to
// somewhere else: each step is opened without following links, and the logs
// folder must still be the web server's, as Project OWN made it.
func siteLogTail(root, name string, webUID, lines int) (string, error) {
	const dirFlags = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	rootFD, err := syscall.Open(root, dirFlags, 0)
	if err != nil {
		return "", &fs.PathError{Op: "open", Path: root, Err: err}
	}
	defer syscall.Close(rootFD)
	logsFD, err := syscall.Openat(rootFD, "logs", dirFlags, 0)
	if err != nil {
		if err == syscall.ELOOP || err == syscall.ENOTDIR {
			return "", errors.New("this site's logs folder has been replaced, so it isn't read")
		}
		return "", &fs.PathError{Op: "open", Path: "logs", Err: err}
	}
	defer syscall.Close(logsFD)
	var st syscall.Stat_t
	if err := syscall.Fstat(logsFD, &st); err != nil {
		return "", err
	}
	if int(st.Uid) != webUID {
		return "", errors.New("this site's logs folder has been replaced, so it isn't read")
	}
	fd, err := syscall.Openat(logsFD, name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", &fs.PathError{Op: "open", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), filepath.Join(root, "logs", name))
	defer f.Close()
	if err := syscall.Fstat(fd, &st); err != nil {
		return "", err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || (int(st.Uid) != webUID && st.Uid != 0) {
		return "", errors.New("that log isn't a file the web server wrote, so it isn't read")
	}
	return tailLines(f, st.Size, lines), nil
}

// phpErrors reads the site's PHP errors from the system journal. PHP sends
// them there (error_log = syslog), and runs as the site's own user, whose
// user ID the journal records itself, so no other site's lines, or lines
// claiming to be this site's, can get in.
func phpErrors(ctx context.Context, s ols.Site, lines int) (string, error) {
	uid, _, err := lookupIDs(s.SysUser)
	if err != nil {
		return "", err
	}
	r, err := sysx.Run(ctx, 30*time.Second, nil, "journalctl", "_UID="+strconv.Itoa(uid), "SYSLOG_IDENTIFIER=php",
		"--lines", strconv.Itoa(lines), "--no-pager", "--quiet", "--no-hostname", "--output", "short-iso")
	if err != nil {
		return "", errors.New("couldn't read the system journal: " + sysx.Tail(r.Output, 2))
	}
	return strings.TrimSpace(r.Output), nil
}

// tailLines returns the last n lines of f (of the given size), reading at
// most logReadBytes from its end.
func tailLines(f *os.File, size int64, n int) string {
	start := max(0, size-logReadBytes)
	buf := make([]byte, size-start)
	m, _ := f.ReadAt(buf, start)
	buf = buf[:m]
	if start > 0 { // the first line was cut: skip it
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		}
	}
	all := strings.Split(strings.TrimRight(string(buf), "\n"), "\n")
	return strings.Join(all[max(0, len(all)-n):], "\n")
}
