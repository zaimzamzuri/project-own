package panel

// Preview addresses: a site can answer at an extra name, over plain HTTP,
// to try it before its domain points at the server. By default the name is
// at sslip.io, a public wildcard DNS service that answers SITEID.A-B-C-D.
// sslip.io with A.B.C.D (the server's public address); the owner can use
// their own wildcard domain instead (a *.preview.example.com record pointing
// here), and nothing at all goes outside then. Off unless turned on.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

func (s *Server) setPreview(r *http.Request, p *principal) (any, error) {
	if s.cfg.Desktop {
		return nil, errf(http.StatusBadRequest, "on Project OWN Desktop, sites already open at their .localhost name")
	}
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		On bool `json:"on"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	host := ""
	if a.On {
		if site.Worker {
			return nil, errf(http.StatusBadRequest, "a worker has no website to preview")
		}
		if host, err = s.previewHost(r.Context(), site.ID); err != nil {
			return nil, err
		}
	}
	if err := s.savePreviews(r.Context(), map[string]string{site.ID: host}); err != nil {
		return nil, err
	}
	s.audited(r, p, "site.preview", site.Domain, nil)
	return map[string]any{"preview": host}, nil
}

// previewHost is the site's preview address with the server's settings now.
func (s *Server) previewHost(ctx context.Context, siteID string) (string, error) {
	var base string
	s.store.View(func(st *store.State) { base = st.Settings.PreviewDomain })
	ip := ""
	if base == "" {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		resp, err := s.call(cctx, nil, "net.publicip", nil)
		if err != nil {
			return "", errf(http.StatusBadGateway, "couldn't find this server's public address for a preview address: "+err.Error())
		}
		json.Unmarshal(resp.Result, &ip)
	}
	host := ols.PreviewHost(siteID, base, ip)
	if host == "" {
		return "", errf(http.StatusBadGateway, "this server has no public IPv4 address for a preview address; use your own wildcard domain instead")
	}
	return host, nil
}

// savePreviews sets sites' preview addresses ("" for none) and applies them.
func (s *Server) savePreviews(ctx context.Context, hosts map[string]string) error {
	old := map[string]string{}
	set := func(m map[string]string, keep map[string]string) {
		s.store.Update(func(st *store.State) error {
			for id, h := range m {
				if x := st.SiteByID(id); x != nil {
					if keep != nil {
						keep[id] = x.Preview
					}
					x.Preview = h
				}
			}
			return nil
		})
	}
	set(hosts, old)
	if _, err := s.call(ctx, nil, "ols.apply", s.olsConfig(s.liveSites())); err != nil {
		set(old, nil)
		return err
	}
	return nil
}

// setPreviewDomain sets the owner's own wildcard domain for preview
// addresses ("" for sslip.io), and moves every site's preview to it.
func (s *Server) setPreviewDomain(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Domain string `json:"domain"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	d := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(a.Domain)), "*."), ".")
	if d != "" && validate.Domain(d) != nil {
		return nil, errf(http.StatusBadRequest, "that isn't a domain, such as preview.example.com")
	}
	var old string
	var ids []string
	s.store.Update(func(st *store.State) error {
		old, st.Settings.PreviewDomain = st.Settings.PreviewDomain, d
		for _, x := range st.LiveSites() {
			if x.Preview != "" {
				ids = append(ids, x.ID)
			}
		}
		return nil
	})
	hosts := map[string]string{}
	for _, id := range ids {
		h, err := s.previewHost(r.Context(), id)
		if err != nil {
			s.store.Update(func(st *store.State) error { st.Settings.PreviewDomain = old; return nil })
			return nil, err
		}
		hosts[id] = h
	}
	if len(hosts) > 0 {
		if err := s.savePreviews(r.Context(), hosts); err != nil {
			s.store.Update(func(st *store.State) error { st.Settings.PreviewDomain = old; return nil })
			return nil, err
		}
	}
	s.audited(r, p, "settings.preview", d, nil)
	return map[string]any{"domain": d}, nil
}

func (s *Server) getPreviewDomain(r *http.Request, p *principal) (any, error) {
	var d string
	s.store.View(func(st *store.State) { d = st.Settings.PreviewDomain })
	return map[string]any{"domain": d}, nil
}
