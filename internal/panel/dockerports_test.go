package panel

import (
	"context"
	"strings"
	"testing"

	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

func TestDockerPorts(t *testing.T) {
	s, fh, _, _ := setup(t)
	find := func() *Check {
		for _, c := range s.runDoctor(context.Background()) {
			if c.ID == "docker-ports" {
				return &c
			}
		}
		return nil
	}
	if c := find(); c != nil {
		t.Fatalf("a check with no Docker: %+v", c)
	}
	fh.mu.Lock()
	fh.published = []helper.Published{
		{Container: "own-abc-web-1", Project: "own-abc", HostIP: "127.0.0.1", Port: 20000, Proto: "tcp", Inside: "3001/tcp"}, // an app of Project OWN's
		{Container: "mine", HostIP: "0.0.0.0", Port: 8080, Proto: "tcp", Inside: "80/tcp"},
		{Container: "mine", HostIP: "::", Port: 8080, Proto: "tcp", Inside: "80/tcp"}, // the same, on IPv6
		{Container: "dns", HostIP: "0.0.0.0", Port: 5353, Proto: "udp", Inside: "53/udp"},
		{Container: "site", HostIP: "0.0.0.0", Port: 80, Proto: "tcp", Inside: "80/tcp"}, // the web server's port: open anyway
		{Container: "local6", HostIP: "::1", Port: 9000, Proto: "tcp", Inside: "9000/tcp"},
	}
	fh.tweak = func(si *helper.SystemInfo) { si.Packages["docker"] = true }
	fh.mu.Unlock()
	c := find()
	if c == nil || c.Level != "warn" || !strings.HasPrefix(c.Title, "2 Docker ports are open to the internet") ||
		!strings.Contains(c.Detail, "mine: port 8080/tcp (to its 80/tcp)") || !strings.Contains(c.Detail, "dns: port 5353/udp") ||
		strings.Contains(c.Detail, "own-abc") || strings.Contains(c.Detail, "local6") || strings.Contains(c.Detail, "site:") {
		t.Fatalf("check = %+v", c)
	}
	// opened in the firewall: public on purpose
	s.store.Update(func(st *store.State) error { st.Settings.ExtraPorts = []string{"8080/tcp", "5353/udp"}; return nil })
	if c := find(); c == nil || c.Level != "ok" {
		t.Fatalf("with the ports opened: %+v", c)
	}
}
