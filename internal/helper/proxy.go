package helper

// Servers that reach the internet only through an HTTP proxy (install.sh
// --proxy=URL, kept in /etc/own/proxy). The installer gives the proxy to
// apt and to the panel's and helper's own services, so their downloads,
// update checks and offsite copies use it; Docker, installed later, pulls
// its images through the proxy too, given here.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/sysx"
)

const (
	proxyFile         = "/etc/own/proxy"
	dockerProxyDropIn = "/etc/systemd/system/docker.service.d/90-own-proxy.conf"
)

// serverProxy is the proxy the installer was given, or "".
func serverProxy() string {
	b, err := os.ReadFile(proxyFile)
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(string(b))
	if (!strings.HasPrefix(p, "http://") && !strings.HasPrefix(p, "https://")) || strings.ContainsAny(p, " \t\n\"'\\") {
		return ""
	}
	return p
}

// dockerProxyConf is Docker's drop-in for a proxy.
func dockerProxyConf(p string) string {
	return "# Written by Project OWN: Docker pulls images through this server's proxy.\n[Service]\n" +
		"Environment=HTTP_PROXY=" + p + "\nEnvironment=HTTPS_PROXY=" + p + "\nEnvironment=NO_PROXY=localhost,127.0.0.1,::1\n"
}

// dockerProxy gives Docker the server's proxy (or takes it away).
func dockerProxy(ctx context.Context, log *logBuf) {
	p := serverProxy()
	cur, _ := os.ReadFile(dockerProxyDropIn)
	want := ""
	if p != "" {
		want = dockerProxyConf(p)
	}
	if string(cur) == want {
		return
	}
	if want == "" {
		os.Remove(dockerProxyDropIn)
	} else {
		os.MkdirAll(filepath.Dir(dockerProxyDropIn), 0o755)
		if writeFileAtomic(dockerProxyDropIn, []byte(want), 0o644) != nil {
			return
		}
		log.Printf("Docker pulls images through the proxy")
	}
	sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload")
	sysx.Run(ctx, 2*time.Minute, nil, "systemctl", "try-restart", "docker") // only if it runs
}

func init() {
	// the installer runs it (own helper-run proxy.apply) when the proxy changes
	register("proxy.apply", func(ctx context.Context, _ json.RawMessage, log *logBuf) (any, error) {
		dockerProxy(ctx, log)
		return nil, nil
	})
}
