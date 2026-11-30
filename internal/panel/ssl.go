package panel

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/store"
)

// namesWithDNS returns the site's names that resolve at all. Let's Encrypt
// checks the rest itself; names with no DNS would only make it fail.
func namesWithDNS(ctx context.Context, site *store.Site) []string {
	var out []string
	for _, d := range append([]string{site.Domain}, site.Aliases...) {
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		addrs, err := net.DefaultResolver.LookupHost(lctx, d)
		cancel()
		if err == nil && len(addrs) > 0 {
			out = append(out, d)
		}
	}
	return out
}

func (s *Server) issueSSL(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		Email   string `json:"email"`
		Staging bool   `json:"staging"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if isLocalOnly(site.Domain) {
		return nil, errf(http.StatusConflict, site.Domain+" only exists on this computer, so Let's Encrypt can't reach it. It keeps its self-signed certificate; share it with a share link or a tunnel instead.")
	}
	names := namesWithDNS(r.Context(), site)
	if len(names) == 0 || names[0] != site.Domain {
		return nil, errf(http.StatusConflict, site.Domain+" doesn't point anywhere yet. Add an A record for it with this server's public IP address, wait a few minutes, then try again.")
	}
	j := s.startJob("Get a certificate for "+site.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		until, err := s.renewCert(ctx, j, site, names, a.Email, a.Staging)
		s.audited(r, p, "ssl.issue", strings.Join(names, ","), err)
		return map[string]any{"until": until, "names": names}, err
	})
	return map[string]string{"job": j.ID}, nil
}

// renewCert asks the helper for a certificate and records the result.
func (s *Server) renewCert(ctx context.Context, j *Job, site *store.Site, names []string, email string, staging bool) (time.Time, error) {
	resp, err := s.call(ctx, j, "ssl.issue", map[string]any{"site": toOLS(site), "domains": names, "email": email, "staging": staging})
	var res struct {
		NotAfter time.Time `json:"notAfter"`
	}
	if err == nil {
		json.Unmarshal(resp.Result, &res)
	}
	s.store.Update(func(st *store.State) error {
		x := st.SiteByID(site.ID)
		if x == nil {
			return nil
		}
		if err != nil {
			x.CertErr = err.Error()
			return nil
		}
		x.SSL, x.CertNames, x.CertErr = "letsencrypt", names, ""
		if staging {
			x.SSL = "staging"
		}
		until := res.NotAfter
		x.CertUntil = &until
		return nil
	})
	if err == nil {
		s.refreshMail(ctx, j) // mail apps connect with the site's certificate too
	}
	return res.NotAfter, err
}

// renewCerts renews Let's Encrypt certificates that expire within 30 days.
func (s *Server) renewCerts(ctx context.Context) {
	var todo []*store.Site
	s.store.View(func(st *store.State) {
		for _, x := range st.LiveSites() {
			if x.SSL == "letsencrypt" && x.CertUntil != nil && time.Until(*x.CertUntil) < 30*24*time.Hour {
				c := *x
				todo = append(todo, &c)
			}
		}
	})
	for _, site := range todo {
		names := site.CertNames
		if len(names) == 0 {
			names = []string{site.Domain}
		}
		s.jobs.busy.Lock()
		_, err := s.renewCert(ctx, nil, site, names, "", false)
		s.jobs.busy.Unlock()
		s.audit.Add(store.Entry{Actor: "system", Via: "schedule", Action: "ssl.renew", Target: site.Domain, OK: err == nil, Detail: errText(err)})
	}
}
