package store

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"time"
)

// Entry is one line of the audit log: who did what, when, and how.
type Entry struct {
	Time   time.Time `json:"time"`
	Actor  string    `json:"actor"`            // username, or "system"
	Via    string    `json:"via"`              // panel, token:<name>, cli, ai
	Action string    `json:"action"`           // site.create, login.fail, ...
	Target string    `json:"target,omitempty"` // domain, username, ...
	IP     string    `json:"ip,omitempty"`
	OK     bool      `json:"ok"`
	Detail string    `json:"detail,omitempty"`
}

// Audit appends entries to a JSON-lines file that is only ever added to.
type Audit struct {
	mu   sync.Mutex
	path string
}

func NewAudit(path string) *Audit { return &Audit{path: path} }

func (a *Audit) Add(e Entry) {
	if e.Time.IsZero() {
		e.Time = time.Now().UTC()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.OpenFile(a.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(b, '\n'))
	if underSystemd {
		// into the system journal as well, where a log server (syslog) can
		// collect it with the rest of the server's logs
		fmt.Fprintln(os.Stderr, "activity", string(b))
	}
}

// underSystemd is true when the panel runs as a systemd service (not in tests).
var underSystemd = os.Getenv("INVOCATION_ID") != ""

// Recent returns up to n of the newest entries, newest first.
func (a *Audit) Recent(n int) []Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.Open(a.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var all []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			all = append(all, e)
			if len(all) > 5*n {
				all = all[len(all)-n:]
			}
		}
	}
	if len(all) > n {
		all = all[len(all)-n:]
	}
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	return all
}
