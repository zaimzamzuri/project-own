package panel

// The load balancer builder. Backends are probed from the server, where
// the web server will reach them from, before they're used; the site is
// made; then it's proved by sending requests through it and by taking each
// backend out in turn. Afterwards the backends are watched, and Doctor says
// when one stops answering, with what to do about it.

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/balancer"
	"github.com/projectownhq/own/internal/store"
)

// balancerWatch keeps the last probes of each balancer's backends.
type balancerWatch struct {
	mu     sync.Mutex
	probes map[string][]balancer.Probe // by site ID
	at     map[string]time.Time
	last   time.Time
}

func (w *balancerWatch) set(id string, p []balancer.Probe) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.probes == nil {
		w.probes, w.at = map[string][]balancer.Probe{}, map[string]time.Time{}
	}
	w.probes[id], w.at[id] = p, time.Now()
}

func (w *balancerWatch) get(id string) ([]balancer.Probe, time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.probes[id], w.at[id]
}

// probe asks the helper to probe backends from the server.
func (s *Server) probe(ctx context.Context, backends []balancer.Backend, path, domain string) ([]balancer.Probe, error) {
	ip := ""
	if si := s.sysInfo(ctx); len(si.IPs) > 0 {
		ip = si.IPs[0]
	}
	resp, err := s.call(ctx, nil, "balancer.probe", map[string]any{"backends": backends, "path": path, "host": domain, "serverIp": ip})
	if err != nil {
		return nil, err
	}
	var out []balancer.Probe
	json.Unmarshal(resp.Result, &out)
	return out, nil
}

// probeSummary is what the builder shows under the probes: whether they're
// ready, and anything that would go wrong behind a balancer.
type probeSummary struct {
	Probes   []balancer.Probe `json:"probes"`
	Ready    bool             `json:"ready"`
	Same     bool             `json:"same"`
	Sessions []string         `json:"sessions,omitempty"`
	Advice   []string         `json:"advice,omitempty"`
}

func summarize(probes []balancer.Probe, path string) probeSummary {
	sum := probeSummary{Probes: probes, Ready: len(probes) > 0, Same: true}
	hashes, sessions := map[string]bool{}, map[string]bool{}
	for _, p := range probes {
		if !p.OK {
			sum.Ready = false
			continue
		}
		hashes[p.Hash] = true
		for _, c := range p.Sessions {
			sessions[c] = true
		}
	}
	if !sum.Ready {
		sum.Advice = append(sum.Advice, "Fix the backends that didn't answer (each says how), or remove them, then test again.")
	}
	if len(hashes) > 1 {
		sum.Same = false
		sum.Advice = append(sum.Advice, fmt.Sprintf("The backends don't serve the same page at %s, so visitors would see different things depending on where they land. Put the same version of the site on every backend. (A page that changes on every visit, such as one with the time on it, also differs: then this is fine.)", path))
	}
	for c := range sessions {
		sum.Sessions = append(sum.Sessions, c)
	}
	sort.Strings(sum.Sessions)
	if len(sum.Sessions) > 0 {
		sum.Advice = append(sum.Advice, fmt.Sprintf("They set session cookies (%s): the app keeps logins on the server that answered. Behind a balancer the next request may land on another one and sign people out. Keep sessions somewhere all backends share (Valkey or Redis, or the database), and uploads in shared storage too.", strings.Join(sum.Sessions, ", ")))
	}
	return sum
}

// probeBackends tests backends for the builder, before a balancer exists.
func (s *Server) probeBackends(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Backends   []balancer.Backend `json:"backends"`
		HealthPath string             `json:"healthPath"`
		Domain     string             `json:"domain"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if a.HealthPath == "" {
		a.HealthPath = "/"
	}
	a.Domain = trimLower(a.Domain)
	if err := balancer.Check(a.Backends, a.HealthPath, s.panelPort()); err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	probes, err := s.probe(ctx, a.Backends, a.HealthPath, a.Domain)
	if err != nil {
		return nil, err
	}
	return summarize(probes, a.HealthPath), nil
}

func (s *Server) balancerFor(r *http.Request, p *principal, level store.Level) (*store.Site, error) {
	site, err := s.siteFor(r, p, level)
	if err != nil {
		return nil, err
	}
	if site.Kind != "balancer" {
		return nil, errf(http.StatusBadRequest, "this site isn't a load balancer")
	}
	return site, nil
}

func (s *Server) getBalancer(r *http.Request, p *principal) (any, error) {
	site, err := s.balancerFor(r, p, store.LevelView)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	probes, err := s.probe(ctx, site.Backends, healthPath(site), site.Domain)
	if err != nil {
		return nil, err
	}
	s.lbWatch.set(site.ID, probes)
	return map[string]any{"backends": site.Backends, "healthPath": healthPath(site), "check": summarize(probes, healthPath(site))}, nil
}

func healthPath(site *store.Site) string {
	if site.HealthPath == "" {
		return "/"
	}
	return site.HealthPath
}

// setBalancer changes a balancer's backends or health check page.
func (s *Server) setBalancer(r *http.Request, p *principal) (any, error) {
	site, err := s.balancerFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		Backends   []balancer.Backend `json:"backends"`
		HealthPath string             `json:"healthPath"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	if a.HealthPath == "" {
		a.HealthPath = "/"
	}
	if err := balancer.Check(a.Backends, a.HealthPath, s.panelPort()); err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	j := s.startJob("Change "+site.Domain+"'s backends", p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		var old []balancer.Backend
		var oldPath string
		set := func(b []balancer.Backend, path string) {
			s.store.Update(func(st *store.State) error {
				if x := st.SiteByID(site.ID); x != nil {
					x.Backends, x.HealthPath = b, path
				}
				return nil
			})
		}
		s.store.View(func(st *store.State) {
			if x := st.SiteByID(site.ID); x != nil {
				old, oldPath = x.Backends, x.HealthPath
			}
		})
		set(a.Backends, a.HealthPath)
		if _, err := s.call(ctx, j, "ols.apply", s.olsConfig(s.liveSites())); err != nil {
			set(old, oldPath)
			s.audited(r, p, "balancer.update", site.Domain, err)
			return nil, err
		}
		s.audited(r, p, "balancer.update", fmt.Sprintf("%s: %d backends", site.Domain, len(a.Backends)), nil)
		j.logf("%s now sends visitors to %s", site.Domain, backendList(a.Backends))
		return nil, nil
	})
	return map[string]string{"job": j.ID}, nil
}

func backendList(b []balancer.Backend) string {
	var out []string
	for _, x := range b {
		out = append(out, x.Address)
	}
	return strings.Join(out, ", ")
}

// proveStep is one part of the proof, for the builder's last page.
type proveStep struct {
	Title  string `json:"title"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// proveBalancer shows a balancer works: every backend answers; visitors
// get through the balancer itself; and with each backend taken out in
// turn (up to four), the others still carry the site.
func (s *Server) proveBalancer(r *http.Request, p *principal) (any, error) {
	site, err := s.balancerFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	j := s.startJob("Check "+site.Domain, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		path := healthPath(site)
		var steps []proveStep
		ok := true
		add := func(st proveStep) {
			steps = append(steps, st)
			mark := "OK"
			if !st.OK {
				mark, ok = "NOT OK", false
			}
			j.logf("%s: %s. %s", mark, st.Title, st.Detail)
		}
		// 1. each backend, directly
		probes, err := s.probe(ctx, site.Backends, path, site.Domain)
		if err != nil {
			return nil, err
		}
		s.lbWatch.set(site.ID, probes)
		for _, pr := range probes {
			if pr.OK {
				add(proveStep{Title: pr.Address + " answers", OK: true, Detail: fmt.Sprintf("%d in %d ms", pr.Status, pr.Millis)})
			} else {
				add(proveStep{Title: pr.Address + " answers", Detail: pr.Problem + ". " + pr.Advice})
			}
		}
		sum := summarize(probes, path)
		advice := sum.Advice
		if !sum.Ready && len(advice) > 0 {
			advice = advice[1:] // each backend's own step already says what to fix
		}
		for _, a := range advice {
			add(proveStep{Title: "Worth knowing", OK: true, Detail: a})
		}
		// 2. through the balancer
		got, ms := s.through(ctx, site.Domain, path, 30)
		add(proveStep{Title: "Visitors get through the balancer", OK: got == 30,
			Detail: fmt.Sprintf("%d of 30 requests answered, %d at a time (typical time %d ms)", got, 10, ms)})
		// 3. a failover drill
		if len(site.Backends) > 1 && got == 30 {
			for i := 1; i <= min(len(site.Backends), 4); i++ {
				cfg := s.olsConfig(s.liveSites())
				for k := range cfg.Sites {
					if cfg.Sites[k].ID == site.ID {
						cfg.Sites[k].Drain = i
					}
				}
				if _, err := s.call(ctx, nil, "ols.apply", cfg); err != nil {
					add(proveStep{Title: "Failover drill", Detail: err.Error()})
					break
				}
				n, _ := s.through(ctx, site.Domain, path, 10)
				add(proveStep{Title: fmt.Sprintf("Without %s, the others carry the site", site.Backends[i-1].Address), OK: n == 10,
					Detail: fmt.Sprintf("%d of 10 requests answered while it was taken out", n)})
			}
			if _, err := s.call(ctx, nil, "ols.apply", s.olsConfig(s.liveSites())); err != nil {
				add(proveStep{Title: "Every backend put back", Detail: err.Error()})
			} else {
				add(proveStep{Title: "Every backend put back", OK: true})
			}
		}
		s.audited(r, p, "balancer.check", site.Domain, nil)
		if ok {
			j.logf("%s works: visitors are shared between %d backends, and one that stops answering is skipped", site.Domain, len(site.Backends))
		}
		return map[string]any{"ok": ok, "steps": steps}, nil
	})
	return map[string]string{"job": j.ID}, nil
}

// through sends n requests, 10 at a time, to the balancer on this server
// and says how many were answered (any status below 500) and the median time.
func (s *Server) through(ctx context.Context, domain, path string, n int) (int, int) {
	client := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			// The site's own certificate may still be the self-signed one.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: domain}, //nolint:gosec
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:443")
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	var mu sync.Mutex
	var times []int
	okCount := 0
	sem := make(chan struct{}, 10)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+domain+path, nil)
			if err != nil {
				return
			}
			start := time.Now()
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			if resp.StatusCode < 500 {
				mu.Lock()
				okCount++
				times = append(times, int(time.Since(start).Milliseconds()))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sort.Ints(times)
	med := 0
	if len(times) > 0 {
		med = times[len(times)/2]
	}
	return okCount, med
}

// watchBalancers probes every balancer's backends, every two minutes.
func (s *Server) watchBalancers(ctx context.Context) {
	if time.Since(s.lbWatch.last) < 2*time.Minute {
		return
	}
	s.lbWatch.last = time.Now()
	for _, site := range s.liveSites() {
		if site.Kind != "balancer" {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if probes, err := s.probe(cctx, site.Backends, healthPath(site), site.Domain); err == nil {
			s.lbWatch.set(site.ID, probes)
		}
		cancel()
	}
}

// balancerChecks are Doctor's findings about balancers' backends.
func (s *Server) balancerChecks() []Check {
	var out []Check
	for _, site := range s.liveSites() {
		if site.Kind != "balancer" {
			continue
		}
		probes, _ := s.lbWatch.get(site.ID)
		var down []balancer.Probe
		for _, p := range probes {
			if !p.OK {
				down = append(down, p)
			}
		}
		if len(down) == 0 {
			continue
		}
		level := "warn"
		title := fmt.Sprintf("%s: %d of %d backends not answering", site.Domain, len(down), len(probes))
		if len(down) == len(probes) {
			level, title = "bad", site.Domain+": no backend is answering, so the site is down"
		}
		out = append(out, Check{ID: "balancer-" + site.ID, Level: level, Title: title,
			Detail: down[0].Address + ": " + down[0].Problem, Fix: down[0].Advice})
	}
	return out
}
