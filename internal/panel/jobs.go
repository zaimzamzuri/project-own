package panel

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/auth"
)

// Job is a long task (installing packages, creating a site, a backup) that
// the panel's pages follow until it ends.
type Job struct {
	mu       sync.Mutex
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Status   string    `json:"status"` // running, done, failed
	Log      string    `json:"log"`
	Error    string    `json:"error,omitempty"`
	Result   any       `json:"result,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitempty"`
	userID   string
}

func (j *Job) appendLog(s string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.Log) > 200_000 {
		return
	}
	j.Log += s
	if !strings.HasSuffix(s, "\n") {
		j.Log += "\n"
	}
}

func (j *Job) logf(format string, a ...any) {
	j.appendLog(sprintf(format, a...))
}

func (j *Job) snapshot() map[string]any {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := map[string]any{"id": j.ID, "title": j.Title, "status": j.Status, "log": j.Log, "started": j.Started}
	if j.Error != "" {
		out["error"] = j.Error
	}
	if j.Result != nil {
		out["result"] = j.Result
	}
	if !j.Finished.IsZero() {
		out["finished"] = j.Finished
	}
	return out
}

type jobStore struct {
	mu   sync.Mutex
	m    map[string]*Job
	busy sync.Mutex // one changing job at a time keeps the server's state simple
}

func newJobStore() *jobStore { return &jobStore{m: map[string]*Job{}} }

// startJob runs fn in the background and returns the job to follow.
func (s *Server) startJob(title, userID string, fn func(ctx context.Context, j *Job) (any, error)) *Job {
	j := &Job{ID: auth.RandomID(), Title: title, Status: "running", Started: time.Now().UTC(), userID: userID}
	s.jobs.mu.Lock()
	s.jobs.m[j.ID] = j
	if len(s.jobs.m) > 200 { // forget the oldest finished jobs
		var oldest *Job
		for _, x := range s.jobs.m {
			if x.Status != "running" && (oldest == nil || x.Started.Before(oldest.Started)) {
				oldest = x
			}
		}
		if oldest != nil {
			delete(s.jobs.m, oldest.ID)
		}
	}
	s.jobs.mu.Unlock()
	go func() {
		s.jobs.busy.Lock()
		defer s.jobs.busy.Unlock()
		res, err := fn(context.Background(), j)
		j.mu.Lock()
		defer j.mu.Unlock()
		j.Finished = time.Now().UTC()
		j.Result = res
		if err != nil {
			j.Status, j.Error = "failed", err.Error()
		} else {
			j.Status = "done"
		}
	}()
	return j
}

func (s *Server) getJob(r *http.Request, p *principal) (any, error) {
	s.jobs.mu.Lock()
	j := s.jobs.m[r.PathValue("id")]
	s.jobs.mu.Unlock()
	if j == nil {
		return nil, errNotFound
	}
	if j.userID != p.user.ID && !p.isAdmin() {
		return nil, errNotFound
	}
	return j.snapshot(), nil
}

// waitJob blocks until a job ends (tests and the CLI).
func (s *Server) waitJob(j *Job, timeout time.Duration) map[string]any {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snap := j.snapshot()
		if snap["status"] != "running" {
			return snap
		}
		time.Sleep(20 * time.Millisecond)
	}
	return j.snapshot()
}
