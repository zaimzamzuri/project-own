package helper

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// The release key is the same in the program, the installer and
// install/release-key.pem.
func TestReleaseKeyEverywhere(t *testing.T) {
	pem, err := os.ReadFile("../../install/release-key.pem")
	if err != nil || string(pem) != releaseKeyPEM {
		t.Fatalf("install/release-key.pem differs from the program's key (%v)", err)
	}
	sh, err := os.ReadFile("../../install/install.sh")
	if err != nil || !strings.Contains(string(sh), "OWN_RELEASE_KEY='"+strings.TrimSpace(releaseKeyPEM)+"'") {
		t.Fatalf("install/install.sh has a different release key (%v)", err)
	}
	if strings.Contains(string(sh), `FIRST_SIGNED="`+firstSigned+`"`) == false {
		t.Fatalf("install/install.sh's first signed release isn't %s", firstSigned)
	}
}

// A good signature passes; a wrong one, a tampered list or a missing
// signature are refused, except that a test build may install a release
// from before signing began.
func TestCheckSignature(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	old := releaseKey
	defer func() { releaseKey = old }()
	releaseKey = pub
	sums := []byte("abc  own-linux-amd64\n")
	var sig []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if sig == nil {
			http.NotFound(w, r)
			return
		}
		w.Write(sig)
	}))
	defer srv.Close()
	base := srv.URL + "/"
	ctx := context.Background()
	check := func(tag, running string) error {
		RunningVersion = running
		return checkSignature(ctx, base, tag, sums, &logBuf{})
	}
	defer func() { RunningVersion = "" }()

	sig = ed25519.Sign(priv, sums)
	if err := check("v0.21.1", "0.21.1"); err != nil {
		t.Errorf("a good signature was refused: %v", err)
	}
	_, other, _ := ed25519.GenerateKey(nil)
	sig = ed25519.Sign(other, sums)
	if check("v0.21.1", "0.21.1") == nil {
		t.Error("a signature by another key was accepted")
	}
	sig = ed25519.Sign(priv, []byte("tampered"))
	if check("v0.21.1", "0.21.1") == nil {
		t.Error("a signature over other contents was accepted")
	}
	sig = nil
	for _, c := range []struct {
		tag, running string
		ok           bool
	}{
		{"v0.21.1", "0.21.1", false},    // signed releases must be signed
		{"v0.22.0", "0.1.0-dev", false}, // even for a test build
		{"v0.21.0", "0.21.1", false},    // a real release never takes an unsigned one
		{"v0.21.0", "0.1.0-dev", true},  // a test build may, from before signing
	} {
		if err := check(c.tag, c.running); (err == nil) != c.ok {
			t.Errorf("unsigned %s on %s: %v", c.tag, c.running, err)
		}
	}
}

// When GitHub's API limits the server's address, the check reads the
// release page's redirect instead; a page that leads elsewhere is refused.
func TestLatestReleaseWhenLimited(t *testing.T) {
	to := "/" + ReleaseRepo + "/releases/tag/v0.19.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + ReleaseRepo + "/releases/latest":
			http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
		case "/" + ReleaseRepo + "/releases/latest":
			http.Redirect(w, r, githubWeb+to, http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	oldAPI, oldWeb := githubAPI, githubWeb
	defer func() { githubAPI, githubWeb = oldAPI, oldWeb }()
	githubAPI, githubWeb = srv.URL, srv.URL

	r, err := latestRelease(context.Background())
	if err != nil || r.Tag != "v0.19.0" || r.URL != srv.URL+to || r.Notes != "" {
		t.Fatalf("got %+v, %v", r, err)
	}
	for _, bad := range []string{"/someone/else/releases/tag/v9.9.9", "/" + ReleaseRepo + "/releases/tag/v1;rm"} {
		to = bad
		if r, err := latestRelease(context.Background()); err == nil {
			t.Errorf("a redirect to %s gave %+v", bad, r)
		}
	}
}

func TestReleaseTags(t *testing.T) {
	for _, ok := range []string{"v0.1.0", "v1.20.3", "v0.2.0-rc.1"} {
		if !tagRe.MatchString(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"0.1.0", "v0.1", "latest", "v0.1.0/../../x", "v0.1.0 ", "v0.1.0;rm"} {
		if tagRe.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
