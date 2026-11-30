package panel

// Choosing the web server: OpenLiteSpeed (the default), Nginx or Apache.
// Switching moves every site at once, and goes back by itself if the new
// one doesn't work.

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/pkgs"
)

// webChoiceReady turns on switching web servers (on the Packages page and
// POST /api/webserver) once it has been proved on every system.
const webChoiceReady = false

// webServerOf is the web server in use, as the helper reports it.
func webServerOf(si helper.SystemInfo) string {
	if pkgs.IsWebServer(si.WebServer) {
		return si.WebServer
	}
	return pkgs.OpenLiteSpeed
}

func (s *Server) webServer() string {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return webServerOf(s.sysInfo(ctx))
}

func (s *Server) switchWebServer(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	if !webChoiceReady {
		return nil, errf(http.StatusNotFound, "choosing the web server isn't available yet")
	}
	var a struct {
		To string `json:"to"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if !slices.Contains(ols.WebServers, a.To) {
		return nil, errf(http.StatusBadRequest, "choose OpenLiteSpeed, Nginx or Apache")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	si := s.sysInfo(ctx)
	cancel()
	if a.To == webServerOf(si) {
		return nil, errf(http.StatusConflict, pkgs.Title(a.To)+" is already the web server")
	}
	if si.WebBlocked != "" && a.To != pkgs.OpenLiteSpeed {
		return nil, errf(http.StatusConflict, si.WebBlocked)
	}
	j := s.startJob("Switching the web server to "+pkgs.Title(a.To), p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		_, err := s.call(ctx, j, "web.switch", map[string]any{"to": a.To, "config": s.olsConfig(s.liveSites())})
		s.audited(r, p, "web.switch", a.To, err)
		return nil, err
	})
	return map[string]string{"job": j.ID}, nil
}
