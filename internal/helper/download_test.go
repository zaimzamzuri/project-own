package helper

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDownloadCheckedTriesAgain(t *testing.T) {
	oldIdle, oldPause := downloadIdle, downloadPause
	downloadIdle, downloadPause = 200*time.Millisecond, 10*time.Millisecond
	defer func() { downloadIdle, downloadPause = oldIdle, oldPause }()
	body := strings.Repeat("WordPress ", 1000)
	sum := sha256.Sum256([]byte(body))
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1: // stalls halfway
			w.Write([]byte(body[:100]))
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		case 2: // busy
			http.Error(w, "busy", http.StatusServiceUnavailable)
		default:
			w.Write([]byte(body))
		}
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "wp.zip")
	start := time.Now()
	if err := downloadChecked(context.Background(), srv.URL, path, hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != body || calls.Load() != 3 {
		t.Errorf("after %d tries, got %d bytes", calls.Load(), len(b))
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("took %s", d)
	}

	// A file that doesn't match isn't fetched again.
	calls.Store(2)
	err := downloadChecked(context.Background(), srv.URL, path, strings.Repeat("0", 64))
	if err == nil || !strings.Contains(err.Error(), "SHA-256") || calls.Load() != 3 {
		t.Errorf("a mismatch: %v after %d tries", err, calls.Load()-2)
	}
	// Not found isn't tried again either.
	nf := httptest.NewServer(http.NotFoundHandler())
	defer nf.Close()
	if again, err := downloadOnce(context.Background(), nf.URL, path, ""); again || err == nil {
		t.Errorf("not found: again=%v err=%v", again, err)
	}
}

func TestDownloadStallSaysSo(t *testing.T) {
	old := downloadIdle
	downloadIdle = 100 * time.Millisecond
	defer func() { downloadIdle = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("x"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	again, err := downloadOnce(context.Background(), srv.URL, filepath.Join(t.TempDir(), "f"), "")
	if !again || err == nil || !strings.Contains(err.Error(), "nothing arrived") {
		t.Errorf("again=%v err=%v", again, err)
	}
}
