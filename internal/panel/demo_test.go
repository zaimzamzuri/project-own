package panel

import (
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/store"
)

// TestDemoServer runs the panel with the fake helper and a few made-up
// sites, to look at the interface without a server:
//
//	OWN_DEMO_ADDR=127.0.0.1:9443 go test ./internal/panel -run TestDemoServer -v -timeout 0
//
// It prints a line to paste into the browser's console that signs you in.
func TestDemoServer(t *testing.T) {
	addr := os.Getenv("OWN_DEMO_ADDR")
	if addr == "" {
		t.Skip("set OWN_DEMO_ADDR (such as 127.0.0.1:9443) to preview the panel with made-up data")
	}
	fh := &fakeHelper{}
	s, err := New(Config{DataDir: t.TempDir(), Listen: addr, Helper: fh, Version: "0.13.0"})
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := auth.HashPassword("correct horse battery")
	now := time.Now().UTC()
	s.store.Update(func(st *store.State) error {
		st.Users = append(st.Users,
			&store.User{ID: "owner1", Username: "alex", PasswordHash: hash, TOTPSecret: auth.NewTOTPSecret(), TOTPEnabled: true, Role: store.RoleOwner, CreatedAt: now},
			&store.User{ID: "member1", Username: "sam", PasswordHash: hash, Role: store.RoleMember, CreatedAt: now})
		st.Settings.SetupDone = true
		st.Settings.ServerName = "my-server"
		for i, d := range []string{"shop.example.com", "blog.example.com", "docs.example.com"} {
			id := auth.RandomID()
			kind, php := "php", "8.4"
			if i == 2 {
				kind, php = "static", ""
			}
			st.Sites = append(st.Sites, &store.Site{ID: id, Domain: d, Kind: kind, PHPVersion: php, SysUser: "own_" + id[:6],
				Root: "/srv/own/sites/" + d, SSL: "letsencrypt", CreatedAt: now.Add(-time.Duration(i+1) * 72 * time.Hour)})
		}
		return nil
	})
	cookie, _ := s.sessions.create("owner1", "127.0.0.1", false)
	t.Logf("Open http://%s/ and paste this in the browser's console, then reload:\n  document.cookie = '%s=%s; path=/'", addr, sessionCookie, cookie)
	srv := &http.Server{Addr: addr, Handler: s.Handler()}
	go srv.ListenAndServe()
	defer srv.Close()
	for {
		time.Sleep(time.Minute)
	}
}
