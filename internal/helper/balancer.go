package helper

// Probing a load balancer's backends from the server itself, which is
// where the web server will reach them from: whether each answers, how
// fast, with what page, and whether it keeps sessions of its own.

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/balancer"
	"github.com/projectownhq/own/internal/validate"
)

func init() {
	register("balancer.probe", func(ctx context.Context, raw json.RawMessage, _ *logBuf) (any, error) {
		var a struct {
			Backends []balancer.Backend `json:"backends"`
			Path     string             `json:"path"`
			Host     string             `json:"host"`     // the balancer's domain, sent as Host
			ServerIP string             `json:"serverIp"` // for advice about firewalls
		}
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		if err := balancer.Check(a.Backends, a.Path, 0); err != nil {
			return nil, err
		}
		if a.Host != "" {
			if err := validate.Domain(a.Host); err != nil {
				return nil, err
			}
		}
		return probeBackends(ctx, a.Backends, a.Path, a.Host, a.ServerIP), nil
	})
}

// probeBackends asks every backend for the health check page at once.
func probeBackends(ctx context.Context, backends []balancer.Backend, path, host, serverIP string) []balancer.Probe {
	out := make([]balancer.Probe, len(backends))
	var wg sync.WaitGroup
	for i, b := range backends {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = probeBackend(ctx, b, path, host, serverIP)
		}()
	}
	wg.Wait()
	return out
}

func probeBackend(ctx context.Context, b balancer.Backend, path, host, serverIP string) balancer.Probe {
	p := balancer.Probe{Address: b.Address}
	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
			// OpenLiteSpeed doesn't check a backend's certificate either:
			// HTTPS to a backend keeps the traffic private on the way, and
			// the builder says to use a private network for trust.
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true, ServerName: host}, //nolint:gosec
			DisableKeepAlives: true,
		},
		// A redirect is an answer: a healthy app may send / elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.URL(path), nil)
	if err != nil {
		p.Problem, p.Advice = balancer.Explain(b, err, serverIP)
		return p
	}
	if host != "" {
		req.Host = host
	}
	req.Header.Set("User-Agent", "Project-OWN-balancer-check")
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		p.Problem, p.Advice = balancer.Explain(b, err, serverIP)
		return p
	}
	defer resp.Body.Close()
	h := sha256.New()
	io.Copy(h, io.LimitReader(resp.Body, 1<<20))
	p.Millis = int(time.Since(start).Milliseconds())
	p.Status = resp.StatusCode
	p.Hash = hex.EncodeToString(h.Sum(nil))[:16]
	var names []string
	for _, c := range resp.Cookies() {
		names = append(names, c.Name)
	}
	p.Sessions = balancer.SessionCookies(names)
	p.Problem, p.Advice = balancer.ExplainStatus(resp.StatusCode, path)
	p.OK = p.Problem == ""
	return p
}
