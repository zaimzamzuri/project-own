// Command own is Project OWN: the panel, its privileged helper and the
// command-line tool, in one program.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/projectownhq/own/internal/applist"
	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/panel"
)

// Version is set at build time with -ldflags "-X main.Version=...".
var Version = "0.1.0-dev"

const (
	dataDir   = "/var/lib/own"
	cliSocket = "/run/own/panel.sock"
)

func usage() {
	fmt.Fprint(os.Stderr, `Project OWN `+Version+`: own your whole stack, in one line.

Usage:
  sudo own status          show the panel's address and the server's health
  sudo own setup-link      print a new one-time link to finish setup in the browser
  sudo own reset-password NAME
                           a one-time link that sets a new password for NAME
                           (forgotten passwords and lost two-factor phones)
  sudo own update [vX.Y.Z] update Project OWN to the latest release (or the one given)
  sudo own desktop-link    Project OWN Desktop only: a one-time link that signs
                           you in (making the owner the first time)
  sudo own mcp             connect an AI assistant (MCP) through SSH: it can look
                           at everything and change nothing, unless you add
                           --allow-changes; --token-file FILE limits it to
                           that API token's access
  own version              print the version

Run by systemd:
  own panel                the web panel (as the "own" user)
  own helper               the privileged helper (as root)

Debugging:
  sudo own helper-run ACTION [JSON]   run one helper action directly
`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	helper.RunningVersion = Version
	applist.Program = Version // the app list has versions only a newer Project OWN can use
	var err error
	switch os.Args[1] {
	case "version", "--version", "-v":
		fmt.Println("Project OWN", Version)
	case "panel":
		err = runPanel(ctx)
	case "helper":
		err = helper.Serve(ctx, envOr("OWN_PANEL_USER", "own"))
	case "helper-run":
		err = helperRun(ctx, os.Args[2:])
	case "setup-link":
		err = setupLink()
	case "desktop-link":
		err = desktopLink(os.Args[2:])
	case "reset-password":
		err = resetPassword(os.Args[2:])
	case "update":
		err = update(ctx, os.Args[2:])
	case "update-watch": // run by Project OWN after an update, from the program it replaced
		if err = needRoot(); err == nil {
			err = helper.WatchUpdate(ctx, os.Args[2:])
		}
	case "status":
		err = status()
	case "mcp":
		err = mcpCommand(ctx, os.Args[2:])
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "own: unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "own:", err)
		os.Exit(1)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func panelPort() string { return envOr("OWN_PANEL_PORT", "8443") }

func runPanel(ctx context.Context) error {
	srv, err := panel.New(panel.Config{
		DataDir:   envOr("OWN_DATA_DIR", dataDir),
		Listen:    os.Getenv("OWN_PANEL_ADDR") + ":" + panelPort(),
		CLISocket: envOr("OWN_CLI_SOCKET", cliSocket),
		Version:   Version,
		Desktop:   os.Getenv("OWN_DESKTOP") == "1",
		Mac:       os.Getenv("OWN_DESKTOP_ON") == "mac",
	})
	if err != nil {
		return err
	}
	return srv.Run(ctx)
}

func needRoot() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("run this with sudo")
	}
	return nil
}

// serverAddresses lists this server's IPv4 addresses, skipping loopback
// interfaces (which can carry non-127 addresses, as on WSL).
func serverAddresses() []string {
	var out []string
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagLoopback != 0 || ifc.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() {
				out = append(out, ipn.IP.String())
			}
		}
	}
	if len(out) == 0 {
		out = []string{"SERVER-IP"}
	}
	return out
}

// setupLink writes a fresh one-time setup token, readable only by the panel.
func setupLink() error {
	if err := needRoot(); err != nil {
		return err
	}
	token := auth.RandomString(24)
	path := filepath.Join(envOr("OWN_DATA_DIR", dataDir), "setup-token")
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return err
	}
	if u, err := user.Lookup("own"); err == nil {
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		os.Chown(path, uid, gid)
	}
	fmt.Println("Open this link in your browser to finish setting up Project OWN (it works for 24 hours, once):")
	fmt.Println()
	for _, ip := range serverAddresses() {
		fmt.Printf("  https://%s:%s/#/setup/%s\n", ip, panelPort(), token)
	}
	fmt.Println()
	fmt.Println("Your browser will warn about the certificate the first time; that's expected for a new server.")
	return nil
}

// cliClient talks to the running panel over its root-only socket.
func cliClient() *http.Client {
	return &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", envOr("OWN_CLI_SOCKET", cliSocket))
		},
	}}
}

// desktopLink prints a one-time link that signs the owner in to Project OWN
// Desktop, making the owner the first time (named after args[0], if valid).
func desktopLink(args []string) error {
	if err := needRoot(); err != nil {
		return err
	}
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	body, _ := json.Marshal(map[string]string{"name": name})
	resp, err := cliClient().Post("http://own/api/desktop/link", "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("the panel isn't running (%v); try: sudo systemctl restart own-panel", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out struct {
		URL   string `json:"url"`
		Error string `json:"error"`
	}
	json.Unmarshal(b, &out)
	if resp.StatusCode != http.StatusOK || out.URL == "" {
		if out.Error == "" {
			out.Error = strings.TrimSpace(string(b))
		}
		return fmt.Errorf("%s", out.Error)
	}
	fmt.Println("Open this link in your browser to sign in (it works once, for 2 minutes):")
	fmt.Println()
	fmt.Println("  " + out.URL)
	return nil
}

// resetPassword prints a one-time link that sets a new password for
// someone (and clears their two-factor sign-in, set up again at the next
// sign-in): the way back in for whoever forgot, the only owner included.
func resetPassword(args []string) error {
	if err := needRoot(); err != nil {
		return err
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("say whose password: sudo own reset-password NAME")
	}
	body, _ := json.Marshal(map[string]string{"username": args[0]})
	resp, err := cliClient().Post("http://own/api/cli/reset-link", "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("the panel isn't running (%v); try: sudo systemctl restart own-panel", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var out struct {
		Token    string `json:"token"`
		Minutes  int    `json:"minutes"`
		Disabled bool   `json:"disabled"`
		Desktop  bool   `json:"desktop"`
		Scheme   string `json:"scheme"`
		Port     int    `json:"port"`
		Error    string `json:"error"`
	}
	json.Unmarshal(b, &out)
	if resp.StatusCode != http.StatusOK || out.Token == "" {
		if out.Error == "" {
			out.Error = strings.TrimSpace(string(b))
		}
		return fmt.Errorf("%s", out.Error)
	}
	fmt.Printf("Open this link to set a new password for %s (it works once, for %d minutes).\n", args[0], out.Minutes)
	fmt.Println("Their two-factor sign-in is cleared too: owners and admins set it up again as they sign in.")
	fmt.Println()
	if out.Desktop {
		fmt.Printf("  %s://localhost:%d/#/reset/%s\n", out.Scheme, out.Port, out.Token)
	} else {
		for _, ip := range serverAddresses() {
			fmt.Printf("  https://%s:%d/#/reset/%s\n", ip, out.Port, out.Token)
		}
		fmt.Println()
		fmt.Printf("If the panel only answers through an SSH tunnel or Tailscale, open it that way, with /#/reset/%s at the end.\n", out.Token)
	}
	if out.Disabled {
		fmt.Println()
		fmt.Println("Note: this person is disabled, so they still can't sign in until an owner or admin enables them.")
	}
	return nil
}

func cliGet(path string, v any) error {
	resp, err := cliClient().Get("http://own" + path)
	if err != nil {
		return fmt.Errorf("the panel isn't running (%v); try: sudo systemctl restart own-panel", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s", strings.TrimSpace(string(b)))
	}
	return json.Unmarshal(b, v)
}

func status() error {
	if err := needRoot(); err != nil {
		return err
	}
	var health map[string]string
	if err := cliGet("/api/health", &health); err != nil {
		return err
	}
	var si helper.SystemInfo
	if err := cliGet("/api/system", &si); err != nil {
		return err
	}
	var checks []panel.Check
	cliGet("/api/doctor", &checks)
	fmt.Printf("Project OWN %s on %s (%s)\n", health["version"], si.Hostname, si.OS)
	if _, err := os.Stat("/etc/own/desktop"); err == nil {
		fmt.Printf("  Panel: http://localhost:%s (Project OWN Desktop: this computer only)\n", panelPort())
	} else {
		for _, ip := range serverAddresses() {
			fmt.Printf("  Panel: https://%s:%s\n", ip, panelPort())
		}
	}
	fmt.Printf("  Memory: %d MB free of %d MB    Disk: %d MB free of %d MB\n", si.MemAvailMB, si.MemTotalMB, si.DiskFreeMB, si.DiskTotalMB)
	bad := 0
	for _, c := range checks {
		if c.Level == "ok" {
			continue
		}
		if c.Level != "info" {
			bad++
		}
		fmt.Printf("  [%s] %s\n", strings.ToUpper(c.Level), c.Title)
	}
	if bad == 0 {
		fmt.Println("  Nothing needs attention.")
	}
	return nil
}

func helperRun(ctx context.Context, args []string) error {
	if err := needRoot(); err != nil {
		return err
	}
	if len(args) == 0 {
		fmt.Println("Actions:")
		for _, a := range helper.Actions() {
			fmt.Println(" ", a)
		}
		return nil
	}
	req := helper.Request{Action: args[0]}
	if len(args) > 1 {
		req.Args = json.RawMessage(args[1])
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Minute)
	defer cancel()
	resp := helper.Dispatch(ctx, req)
	if resp.Log != "" {
		fmt.Print(resp.Log)
	}
	if len(resp.Result) > 0 {
		var v any
		json.Unmarshal(resp.Result, &v)
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(b))
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}

// update installs the latest release (or the one given) from the server's
// own command line, the same way the panel's Update button does.
func update(ctx context.Context, args []string) error {
	if err := needRoot(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	tag := ""
	if len(args) > 0 {
		tag = args[0]
		if !strings.HasPrefix(tag, "v") {
			tag = "v" + tag
		}
	} else {
		resp := helper.Dispatch(ctx, helper.Request{Action: "self.check"})
		if !resp.OK {
			return fmt.Errorf("%s", resp.Error)
		}
		var rel helper.Release
		json.Unmarshal(resp.Result, &rel)
		if strings.TrimPrefix(rel.Tag, "v") == Version {
			fmt.Println("Project OWN", Version, "is the latest release.")
			return nil
		}
		tag = rel.Tag
		fmt.Printf("Updating Project OWN %s to %s\n", Version, tag)
	}
	b, _ := json.Marshal(map[string]string{"tag": tag})
	resp := helper.Dispatch(ctx, helper.Request{Action: "self.update", Args: b})
	fmt.Print(resp.Log)
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}
