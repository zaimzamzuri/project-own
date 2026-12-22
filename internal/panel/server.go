// Package panel is the web panel and its JSON API. It runs as an ordinary
// user with no administrator rights; everything that changes the system goes
// through the helper's fixed list of actions.
package panel

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

// HelperClient talks to the privileged helper (a fake in tests).
type HelperClient interface {
	Call(ctx context.Context, action string, args any) (helper.Response, error)
}

type socketHelper struct{}

func (socketHelper) Call(ctx context.Context, action string, args any) (helper.Response, error) {
	return helper.Call(ctx, action, args)
}

// Config sets where the panel keeps its data and where it listens.
type Config struct {
	DataDir   string // /var/lib/own
	Listen    string // :8443
	CLISocket string // /run/own/panel.sock ("" to disable)
	Helper    HelperClient
	Version   string
	// Desktop is Project OWN Desktop: the panel on your own PC, listening
	// only on localhost, signed in to with one-time links (see desktop.go).
	Desktop bool
	// Mac says the desktop is a Mac (its texts say so), not a Windows PC.
	Mac bool
	// CommunityIndex is where the community app catalogue is read from
	// (community.go); empty means the usual place.
	CommunityIndex string
}

// Server is the running panel.
type Server struct {
	cfg       Config
	store     *store.Store
	audit     *store.Audit
	helper    HelperClient
	mux       *http.ServeMux
	sessions  *sessionStore
	limiter   *loginLimiter
	jobs      *jobStore
	updates   updateCache
	community communityCache
	lbWatch   balancerWatch // the last probes of load balancers' backends
	alerts    alertWatch    // when alerts last looked
	siteUp    sync.Map      // site ID -> answered Doctor since the panel started
	usage     usageWatch    // what each site used lately
	setupMu   sync.Mutex
	setups    map[string]time.Time // setup cookie hash -> expiry
	// desktopLinks: one-time sign-in link hash -> expiry (desktop only)
	desktopLinks map[string]time.Time
	// resetLinks: one-time password reset link hash -> whose, until when
	resetLinks map[string]resetLink
	appMu      sync.Mutex
	appsBusy   map[int]string // port -> domain of app installs still running
}

// New opens the state and builds the HTTP handler.
func New(cfg Config) (*Server, error) {
	if cfg.Helper == nil {
		cfg.Helper = socketHelper{}
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "state.json"))
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:      cfg,
		store:    st,
		audit:    store.NewAudit(filepath.Join(cfg.DataDir, "audit.log")),
		helper:   cfg.Helper,
		sessions: newSessionStore(filepath.Join(cfg.DataDir, "sessions.json")),
		limiter:  newLoginLimiter(),
		jobs:     newJobStore(),
		setups:   map[string]time.Time{},
	}
	s.routes()
	return s, nil
}

// Handler returns the panel's HTTP handler (for tests).
func (s *Server) Handler() http.Handler { return s.withSecurityHeaders(s.onlyFrom(s.mux)) }

// Run serves HTTPS on cfg.Listen and the root-only CLI socket until ctx ends.
func (s *Server) Run(ctx context.Context) error {
	cert, err := s.panelCert()
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              s.cfg.Listen,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		ErrorLog:          log.New(os.Stderr, "panel: ", 0),
	}
	errs := make(chan error, 2)
	if s.plainHTTP() {
		go func() { errs <- srv.ListenAndServe() }()
	} else {
		go func() { errs <- srv.ListenAndServeTLS("", "") }()
	}
	if s.cfg.CLISocket != "" {
		go func() { errs <- s.serveCLI(ctx) }()
	}
	s.noteUndoneUpdate()
	go s.scheduler(ctx)
	go s.refreshWebConfig(ctx)
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.sessions.flush()
			}
		}
	}()
	defer s.sessions.flush()
	log.Printf("Project OWN panel %s listening on %s://%s", s.cfg.Version, s.scheme(), s.cfg.Listen)
	select {
	case <-ctx.Done():
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shut)
	case err := <-errs:
		return err
	}
}

// serveCLI answers the `own` command run as root on the server itself.
func (s *Server) serveCLI(ctx context.Context) error {
	os.Remove(s.cfg.CLISocket)
	ln, err := net.Listen("unix", s.cfg.CLISocket)
	if err != nil {
		return err
	}
	os.Chmod(s.cfg.CLISocket, 0o666) // anyone may connect; only root is let in (checked per connection)
	srv := &http.Server{
		Handler:     s.Handler(),
		ConnContext: cliConnContext,
	}
	go func() { <-ctx.Done(); srv.Close() }()
	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// panelCert loads or creates the panel's own TLS certificate.
func (s *Server) panelCert() (tls.Certificate, error) {
	dir := filepath.Join(s.cfg.DataDir, "tls")
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if c, err := tls.LoadX509KeyPair(certFile, keyFile); err == nil {
		return c, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return tls.Certificate{}, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	host, _ := os.Hostname()
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host, Organization: []string{"Project OWN panel"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(2, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{host, "localhost"},
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				tmpl.IPAddresses = append(tmpl.IPAddresses, ipn.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return tls.Certificate{}, err
	}
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return tls.Certificate{}, err
	}
	return tls.LoadX509KeyPair(certFile, keyFile)
}

// call runs a helper action, adding its log to the job (if any).
func (s *Server) call(ctx context.Context, j *Job, action string, args any) (helper.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Minute)
	defer cancel()
	resp, err := s.helper.Call(ctx, action, args)
	if j != nil && resp.Log != "" {
		j.appendLog(resp.Log)
	}
	if err != nil {
		return resp, fmt.Errorf("%v", err)
	}
	return resp, nil
}

// refreshWebConfig writes the web server's settings for every site once
// after an update, so sites made by an older version get what's new (such
// as PHP errors going to the system journal). The helper may still be
// starting, so it tries a few times.
func (s *Server) refreshWebConfig(ctx context.Context) {
	done := false
	s.store.View(func(st *store.State) { done = st.Settings.WebConfigFor == s.cfg.Version })
	if done {
		return
	}
	for try := 0; try < 6; try++ {
		if sites := s.liveSites(); len(sites) > 0 {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			_, err := s.call(cctx, nil, "ols.apply", s.olsConfig(sites))
			cancel()
			if err != nil {
				log.Printf("couldn't refresh the web server's settings yet: %v", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(10 * time.Second):
				}
				continue
			}
		}
		// The server-wide tuning (OPcache, MariaDB, Valkey) may be newer too.
		cctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
		if _, err := s.call(cctx, nil, "tune.server", nil); err != nil {
			log.Printf("couldn't tune the server: %v", err)
		}
		// And the mail settings, so an existing spam filter starts learning.
		s.refreshMail(cctx, nil)
		s.healWordPress(cctx)
		cancel()
		s.store.Update(func(st *store.State) error {
			st.Settings.WebConfigFor = s.cfg.Version
			return nil
		})
		return
	}
}

// healWordPress fixes the address of WordPress sites installed with one
// click that older versions got wrong: ending in /public, or https on a
// NAME.localhost (see the helper's wpHealURL). It changes nothing on any
// other site.
func (s *Server) healWordPress(ctx context.Context) {
	var sites []*store.Site
	s.store.View(func(st *store.State) {
		for _, x := range st.LiveSites() {
			if x.Kind == "php" && strings.HasPrefix(x.PHPApp, "WordPress") {
				c := *x
				sites = append(sites, &c)
			}
		}
	})
	for _, site := range sites {
		resp, err := s.call(ctx, nil, "wordpress.healurl", map[string]any{"site": toOLS(site)})
		if err != nil {
			log.Printf("couldn't check %s's WordPress address: %v", site.Domain, err)
			continue
		}
		var r struct {
			Fixed    bool
			From, To string
		}
		json.Unmarshal(resp.Result, &r)
		if r.Fixed {
			s.audit.Add(store.Entry{Actor: "system", Via: "update", Action: "wordpress.healurl", Target: site.Domain, OK: true, Detail: "its address was " + r.From + "; now " + r.To})
		}
	}
}
