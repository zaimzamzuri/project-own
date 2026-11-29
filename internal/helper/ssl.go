package helper

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/sysx"
	"github.com/projectownhq/own/internal/validate"
)

// Free certificates from Let's Encrypt, proved with the HTTP-01 challenge:
// the web server already serves /.well-known/acme-challenge/ for every site
// from /var/lib/own/acme/DOMAIN/, so no downtime and no extra port.

const (
	letsEncrypt        = "https://acme-v02.api.letsencrypt.org/directory"
	letsEncryptStaging = "https://acme-staging-v02.api.letsencrypt.org/directory"
	acmeDir            = "/etc/own/acme"
)

type sslArgs struct {
	Site    ols.Site `json:"site"`
	Domains []string `json:"domains"`
	Email   string   `json:"email,omitempty"`
	Staging bool     `json:"staging,omitempty"`
}

func init() {
	register("ssl.issue", func(ctx context.Context, raw json.RawMessage, log *logBuf) (any, error) {
		var a sslArgs
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		notAfter, err := issueCert(ctx, a, log)
		if err != nil {
			return nil, err
		}
		return map[string]time.Time{"notAfter": notAfter}, nil
	})
}

// directory picks the ACME server; tests point it at a local Pebble with
// OWN_ACME_DIRECTORY (and trust its certificate with OWN_ACME_CA).
func directory(staging bool) string {
	if d := os.Getenv("OWN_ACME_DIRECTORY"); d != "" {
		return d
	}
	if staging {
		return letsEncryptStaging
	}
	return letsEncrypt
}

func acmeHTTPClient() (*http.Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if ca := os.Getenv("OWN_ACME_CA"); ca != "" {
		pemBytes, err := os.ReadFile(ca)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(pemBytes)
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Transport: tr, Timeout: 60 * time.Second}, nil
}

// accountKey loads or makes the ACME account key for a directory.
func accountKey(dir string) (crypto.Signer, error) {
	sum := sha256.Sum256([]byte(dir))
	path := filepath.Join(acmeDir, "account-"+hex.EncodeToString(sum[:6])+".pem")
	if b, err := os.ReadFile(path); err == nil {
		if blk, _ := pem.Decode(b); blk != nil {
			return x509.ParseECPrivateKey(blk.Bytes)
		}
	}
	if err := os.MkdirAll(acmeDir, 0o700); err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, _ := x509.MarshalECPrivateKey(key)
	if err := writeFileAtomic(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func issueCert(ctx context.Context, a sslArgs, log *logBuf) (time.Time, error) {
	if err := a.Site.Validate(); err != nil {
		return time.Time{}, err
	}
	allowed := map[string]bool{a.Site.Domain: true}
	for _, al := range a.Site.Aliases {
		allowed[al] = true
	}
	if len(a.Domains) == 0 {
		return time.Time{}, errors.New("no names to put on the certificate")
	}
	for _, d := range a.Domains {
		if err := validate.Domain(d); err != nil {
			return time.Time{}, err
		}
		if !allowed[d] {
			return time.Time{}, fmt.Errorf("%s doesn't belong to this site", d)
		}
	}
	if a.Email != "" && (len(a.Email) > 254 || !strings.Contains(a.Email, "@") || strings.ContainsAny(a.Email, " \n,<>")) {
		return time.Time{}, errors.New("that email address doesn't look right")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	dir := directory(a.Staging)
	key, err := accountKey(dir)
	if err != nil {
		return time.Time{}, err
	}
	hc, err := acmeHTTPClient()
	if err != nil {
		return time.Time{}, err
	}
	client := &acme.Client{Key: key, DirectoryURL: dir, HTTPClient: hc, UserAgent: "ProjectOWN"}
	acct := &acme.Account{}
	if a.Email != "" {
		acct.Contact = []string{"mailto:" + a.Email}
	}
	if _, err := client.Register(ctx, acct, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return time.Time{}, fmt.Errorf("couldn't register with the certificate authority: %w", err)
	}
	log.Printf("Asking for a certificate for %s", strings.Join(a.Domains, ", "))
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(a.Domains...))
	if err != nil {
		return time.Time{}, fmt.Errorf("the certificate authority refused the request: %w", err)
	}
	challengeDir := filepath.Join(ols.ACMERoot, a.Site.Domain)
	if err := os.MkdirAll(challengeDir, 0o755); err != nil {
		return time.Time{}, err
	}
	for _, zurl := range order.AuthzURLs {
		z, err := client.GetAuthorization(ctx, zurl)
		if err != nil {
			return time.Time{}, err
		}
		if z.Status == acme.StatusValid {
			continue
		}
		var chal *acme.Challenge
		for _, c := range z.Challenges {
			if c.Type == "http-01" {
				chal = c
			}
		}
		if chal == nil {
			return time.Time{}, fmt.Errorf("no HTTP challenge offered for %s", z.Identifier.Value)
		}
		body, err := client.HTTP01ChallengeResponse(chal.Token)
		if err != nil {
			return time.Time{}, err
		}
		tokenFile := filepath.Join(challengeDir, filepath.Base(chal.Token))
		if err := os.WriteFile(tokenFile, []byte(body), 0o644); err != nil {
			return time.Time{}, err
		}
		_, aerr := client.Accept(ctx, chal)
		if aerr == nil {
			_, aerr = client.WaitAuthorization(ctx, z.URI)
		}
		os.Remove(tokenFile)
		if aerr != nil {
			return time.Time{}, fmt.Errorf("%s couldn't be checked from the internet. Make sure its DNS points to this server and port 80 is open. (%v)", z.Identifier.Value, aerr)
		}
		log.Printf("Proved control of %s", z.Identifier.Value)
	}
	ready, err := client.WaitOrder(ctx, order.URI)
	if err != nil {
		return time.Time{}, err
	}
	if ready.FinalizeURL != "" {
		order = ready
	}
	if order.FinalizeURL == "" {
		return time.Time{}, errors.New("the certificate authority didn't say where to finish the order")
	}
	certKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return time.Time{}, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: a.Domains[0]}, DNSNames: a.Domains,
	}, certKey)
	if err != nil {
		return time.Time{}, err
	}
	if order.URI == "" {
		order.URI = ready.URI
	}
	ders, _, err := client.CreateCertFromOrder(ctx, order, csr, true)
	if err != nil {
		return time.Time{}, fmt.Errorf("the certificate couldn't be issued: %w", err)
	}
	leaf, err := x509.ParseCertificate(ders[0])
	if err != nil {
		return time.Time{}, err
	}
	var chain []byte
	for _, d := range ders {
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d})...)
	}
	kb, _ := x509.MarshalECPrivateKey(certKey)
	keyPath, certPath := ols.CertFiles(a.Site.Domain)
	if err := os.MkdirAll(filepath.Dir(keyPath), 0o750); err != nil {
		return time.Time{}, err
	}
	if err := writeFileAtomic(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o640); err != nil {
		return time.Time{}, err
	}
	chownWeb(keyPath)
	if err := writeFileAtomic(certPath, chain, 0o644); err != nil {
		return time.Time{}, err
	}
	if olsInstalled() {
		if _, err := sysx.Run(ctx, 2*time.Minute, nil, olsCtl, "restart"); err != nil {
			return time.Time{}, fmt.Errorf("certificate saved, but the web server didn't reload: %w", err)
		}
		waitRunning(ctx)
	}
	log.Printf("Certificate installed for %s, valid until %s", strings.Join(a.Domains, ", "), leaf.NotAfter.Format("2 Jan 2006"))
	return leaf.NotAfter, nil
}
