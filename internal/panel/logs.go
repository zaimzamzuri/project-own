package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/projectownhq/own/internal/store"
)

// siteLogs shows the end of one of a site's logs: the web server's error or
// access log, its PHP errors, or the output of its Node.js or Python app.
// Logs hold visitors' addresses and the site's errors, so they need manage
// access.
func (s *Server) siteLogs(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	kind := r.URL.Query().Get("log")
	if kind == "" {
		kind = "error"
	}
	lines, _ := strconv.Atoi(r.URL.Query().Get("lines"))
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if kind == "app" {
		if !toOLS(site).RunsApp() {
			return nil, errf(http.StatusBadRequest, "only Node.js and Python sites have an app log")
		}
		resp, err := s.call(ctx, nil, "runtime.logs", map[string]any{"site": toOLS(site)})
		if err != nil {
			return nil, err
		}
		var out map[string]string
		json.Unmarshal(resp.Result, &out)
		return map[string]string{"log": "app", "text": out["logs"]}, nil
	}
	resp, err := s.call(ctx, nil, "site.logs", map[string]any{"site": toOLS(site), "log": kind, "lines": lines})
	if err != nil {
		return nil, err
	}
	return resp.Result, nil
}
