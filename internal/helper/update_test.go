package helper

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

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
