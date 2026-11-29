package helper

// The security check-up (Lynis) and the malware scan (ClamAV). Both are
// optional packages that run only when asked, or weekly if the owner turns
// that on. Their raw output stays in a root-only folder; the panel only
// gets the summary.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/sysx"
)

const (
	securityDir   = "/var/lib/own/security"
	lynisReport   = securityDir + "/lynis-report.dat"
	lynisLog      = securityDir + "/lynis.log"
	malwareResult = securityDir + "/malware-scan.json"
	clamDB        = "/var/lib/clamav"
	// A scan loads ClamAV's definitions into memory: about 1 GB.
	scanNeedsMB = 1100
)

// Finding is one item from the security check-up.
type Finding struct {
	ID       string `json:"id"` // Lynis test ID, such as SSH-7408
	Text     string `json:"text"`
	Detail   string `json:"detail,omitempty"`
	Solution string `json:"solution,omitempty"`
}

// Audit is the last security check-up.
type Audit struct {
	Finished    string    `json:"finished"` // as Lynis wrote it, server time
	Score       int       `json:"score"`    // Lynis's hardening index, 0 to 100
	Version     string    `json:"version"`
	Warnings    []Finding `json:"warnings"`
	Suggestions []Finding `json:"suggestions"`
}

// MalwareHit is a file ClamAV recognised.
type MalwareHit struct {
	Path      string `json:"path"`
	Signature string `json:"signature"`
}

// MalwareScan is the last scan's result.
type MalwareScan struct {
	Finished time.Time    `json:"finished"`
	Seconds  int          `json:"seconds"`
	Files    int          `json:"files"`
	Found    []MalwareHit `json:"found"`
}

func init() {
	register("security.audit", func(ctx context.Context, _ json.RawMessage, log *logBuf) (any, error) {
		return runAudit(ctx, log)
	})
	register("security.scan", func(ctx context.Context, _ json.RawMessage, log *logBuf) (any, error) {
		return runMalwareScan(ctx, log)
	})
}

func haveLynis() bool  { _, err := exec.LookPath("lynis"); return err == nil }
func haveClamAV() bool { _, err := exec.LookPath("clamscan"); return err == nil }

func runAudit(ctx context.Context, log *logBuf) (*Audit, error) {
	if !haveLynis() {
		return nil, errors.New("install Lynis first, on the Packages page")
	}
	if err := os.MkdirAll(securityDir, 0o700); err != nil {
		return nil, err
	}
	log.Printf("Checking this server's security settings (a minute or two)")
	r, err := sysx.Run(ctx, 20*time.Minute, nil, "nice", "-n", "10", "lynis", "audit", "system", "--cronjob",
		"--report-file", lynisReport, "--logfile", lynisLog)
	if err != nil {
		log.Raw(sysx.Tail(r.Output, 5))
		return nil, fmt.Errorf("the check-up didn't finish: %s", sysx.Tail(r.Output, 2))
	}
	os.Chmod(lynisReport, 0o600)
	os.Chmod(lynisLog, 0o600)
	a := lastAudit()
	if a == nil {
		return nil, errors.New("the check-up finished but wrote no report")
	}
	log.Printf("Score %d of 100: %s, %s", a.Score, count(len(a.Warnings), "warning", "warnings"), count(len(a.Suggestions), "suggestion", "suggestions"))
	return a, nil
}

// lastAudit reads the last report, or nil if there's none.
func lastAudit() *Audit {
	f, err := os.Open(lynisReport)
	if err != nil {
		return nil
	}
	defer f.Close()
	return parseLynisReport(f)
}

func parseLynisReport(f io.Reader) *Audit {
	a := &Audit{Warnings: []Finding{}, Suggestions: []Finding{}}
	seen := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "hardening_index":
			a.Score, _ = strconv.Atoi(strings.TrimSpace(v))
			seen = true
		case "lynis_version":
			a.Version = v
		case "report_datetime_end":
			a.Finished = v
		case "warning[]", "suggestion[]":
			// TEST-ID|text|details|solution|
			parts := strings.Split(v, "|")
			for len(parts) < 4 {
				parts = append(parts, "")
			}
			fd := Finding{ID: parts[0], Text: parts[1], Detail: dash(parts[2]), Solution: dash(parts[3])}
			if k == "warning[]" {
				a.Warnings = append(a.Warnings, fd)
			} else {
				a.Suggestions = append(a.Suggestions, fd)
			}
		}
	}
	if !seen {
		return nil
	}
	return a
}

// dash drops Lynis's "-" for "nothing here".
func dash(s string) string {
	if s = strings.TrimSpace(s); s == "-" {
		return ""
	}
	return s
}

func haveDefinitions() bool {
	for _, p := range []string{"main", "daily"} {
		found := false
		for _, ext := range []string{".cvd", ".cld"} {
			if _, err := os.Stat(filepath.Join(clamDB, p+ext)); err == nil {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// definitionsUpdated is when ClamAV's daily definitions last changed.
func definitionsUpdated() time.Time {
	var newest time.Time
	for _, n := range []string{"daily.cld", "daily.cvd"} {
		if st, err := os.Stat(filepath.Join(clamDB, n)); err == nil && st.ModTime().After(newest) {
			newest = st.ModTime()
		}
	}
	return newest
}

func runMalwareScan(ctx context.Context, log *logBuf) (*MalwareScan, error) {
	if !haveClamAV() {
		return nil, errors.New("install ClamAV first, on the Packages page")
	}
	if !haveDefinitions() {
		return nil, errors.New("ClamAV is still downloading its virus definitions; try again in a few minutes")
	}
	if avail := meminfo()["MemAvailable"] / 1024; avail > 0 && avail < scanNeedsMB {
		return nil, fmt.Errorf("a scan needs about %d MB of free memory, and %d MB is free right now", scanNeedsMB, avail)
	}
	if err := os.MkdirAll(securityDir, 0o700); err != nil {
		return nil, err
	}
	log.Printf("Scanning the sites' files for malware (this can take a while)")
	start := time.Now()
	r, err := sysx.Run(ctx, 4*time.Hour, nil, "nice", "-n", "19", "ionice", "-c", "3",
		"clamscan", "--recursive", "--infected", "--stdout", "--max-filesize=25M", "--max-scansize=100M",
		// Logs record attacks, not malware, and would only raise false alarms.
		`--exclude-dir=^`+siteAccessLogDir+`/[^/]+/logs$`, siteAccessLogDir)
	// clamscan exits 1 when it found something, 2 on errors.
	if err != nil && r.Code != 1 {
		log.Raw(sysx.Tail(r.Output, 5))
		return nil, fmt.Errorf("the scan didn't finish: %s", sysx.Tail(r.Output, 2))
	}
	res := parseClamscan(r.Output)
	res.Finished, res.Seconds = time.Now().UTC(), int(time.Since(start).Seconds())
	b, _ := json.MarshalIndent(res, "", "  ")
	if err := writeFileAtomic(malwareResult, b, 0o600); err != nil {
		return nil, err
	}
	if len(res.Found) == 0 {
		log.Printf("Scanned %s: nothing found", count(res.Files, "file", "files"))
	} else {
		log.Printf("Scanned %s: %s", count(res.Files, "file", "files"), count(len(res.Found), "looks like malware", "look like malware"))
	}
	return res, nil
}

func parseClamscan(out string) *MalwareScan {
	res := &MalwareScan{Found: []MalwareHit{}}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasSuffix(line, " FOUND"):
			i := strings.LastIndex(line, ": ")
			if i > 0 {
				res.Found = append(res.Found, MalwareHit{Path: line[:i], Signature: strings.TrimSuffix(line[i+2:], " FOUND")})
			}
		case strings.HasPrefix(line, "Scanned files:"):
			res.Files, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "Scanned files:")))
		}
	}
	return res
}

// lastMalwareScan reads the last scan's result, or nil if there's none.
func lastMalwareScan() *MalwareScan {
	b, err := os.ReadFile(malwareResult)
	if err != nil {
		return nil
	}
	var res MalwareScan
	if json.Unmarshal(b, &res) != nil {
		return nil
	}
	return &res
}

// count writes a number with its words: "1 warning", "3 warnings".
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}
