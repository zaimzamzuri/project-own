package panel

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Over HTTP/2, a handler that ignores the request body must still wait for
// all of it before answering: otherwise the server resets the stream after
// the answer, and some clients (curl 7.88) drop the answer.
func TestAnswerWaitsForTheWholeBody(t *testing.T) {
	ts := httptest.NewUnstartedServer(open(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]string{"job": "x"}, nil // never reads r.Body
	}))
	ts.EnableHTTP2 = true
	ts.StartTLS()
	defer ts.Close()

	pr, pw := io.Pipe()
	const wait = 300 * time.Millisecond
	go func() {
		pw.Write([]byte("{"))
		time.Sleep(wait)
		pw.Write([]byte("}"))
		pw.Close()
	}()
	req, _ := http.NewRequest(http.MethodPost, ts.URL, pr)
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.ProtoMajor != 2 {
		t.Fatalf("not HTTP/2: %s", res.Proto)
	}
	if took := time.Since(start); took < wait-50*time.Millisecond {
		t.Fatalf("answered after %v, before the body had arrived", took)
	}
	if b, _ := io.ReadAll(res.Body); string(b) != "{\"job\":\"x\"}\n" {
		t.Fatalf("answer %q", b)
	}
}
