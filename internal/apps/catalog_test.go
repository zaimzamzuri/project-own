package apps

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/projectownhq/own/riftline"
)

func TestEveryAppRenders(t *testing.T) {
	for _, a := range All() {
		sec := map[string]string{}
		for _, n := range a.SecretNames() {
			sec[n] = "Secret_value_0123456789"
		}
		in := Install{ID: "abcdef123456", Port: 20001, Domain: "app.example.com", Data: "/srv/own/apps/abcdef123456", Secrets: sec, TZ: "Asia/Kuala_Lumpur"}
		if a.Game != nil {
			opts, err := a.Game.CheckOptions(nil)
			if err != nil {
				t.Fatalf("%s: its defaults don't pass its own checks: %v", a.Name, err)
			}
			in.Port, in.Options, in.MemoryMB = 25565, opts, 1024
		}
		out, err := a.Compose(in)
		if err != nil {
			t.Fatalf("%s: %v", a.Name, err)
		}
		y := string(out)
		for _, line := range strings.Split(y, "\n") {
			if strings.Contains(line, "ports:") {
				if a.Game == nil && !strings.Contains(line, "127.0.0.1:") {
					t.Errorf("%s publishes a port to everyone: %s", a.Name, line)
				}
				// a game server publishes its one game port, nothing else
				if a.Game != nil && strings.TrimSpace(line) != `ports: ["25565:`+strconv.Itoa(a.Game.Port)+"/"+a.Game.Protocol+`"]` {
					t.Errorf("%s publishes more than its game port: %s", a.Name, line)
				}
			}
			if strings.Contains(line, "image:") && (strings.HasSuffix(strings.TrimSpace(line), ":latest") || !strings.Contains(strings.SplitN(line, "image:", 2)[1], ":")) {
				t.Errorf("%s uses an unpinned image: %s", a.Name, line)
			}
		}
		if a.Game != nil && (a.Game.Service == "" || !strings.Contains(y, "  "+a.Game.Service+":")) {
			t.Errorf("%s: the panel watches service %q while it starts, which its compose file doesn't have", a.Name, a.Game.Service)
		}
		if a.Game == nil && !strings.Contains(y, `"127.0.0.1:20001:`) {
			t.Errorf("%s doesn't publish on 127.0.0.1:20001", a.Name)
		}
		if a.MinMemoryMB < a.MemoryMB || a.Version == "" || a.After == "" {
			t.Errorf("%s: incomplete catalogue entry", a.Name)
		}
		if len(a.SecretNames()) > 0 {
			if _, err := a.Compose(Install{ID: "x", Port: 20001, Domain: "a.b", Secrets: map[string]string{}, Options: in.Options}); err == nil {
				t.Errorf("%s rendered without its secrets", a.Name)
			}
		}
	}
	if len(All()) < 8 {
		t.Error("catalogue unexpectedly small")
	}
}

func TestGameOptions(t *testing.T) {
	g := catalog["minecraft-java"].Game
	opts, err := g.CheckOptions(map[string]string{"type": "FABRIC", "version": "1.21.4", "motd": "Family server!", "whitelist": "off"})
	if err != nil || opts["type"] != "FABRIC" || opts["mode"] != "survival" || opts["whitelist"] != "off" {
		t.Fatalf("opts %v, %v", opts, err)
	}
	for _, bad := range []map[string]string{
		{"type": "FORGE"}, // not offered
		{"version": "1.21\"\n    privileged: true"}, // compose injection
		{"motd": "costs $HOME"},                     // compose interpolation
		{"motd": `say "hi"`},                        // breaks the quotes
		{"maxPlayers": "1000"},                      // too many
		{"secret": "x"},                             // not a setting
	} {
		if _, err := g.CheckOptions(bad); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	out, _ := catalog["minecraft-java"].Compose(Install{ID: "a", Port: 25570, Data: "/d", Secrets: map[string]string{"rcon_password": "Secret_value_0123456789"}, MemoryMB: 2048, Options: opts})
	for _, want := range []string{`"25570:25565/tcp"`, `MAX_MEMORY: "2048M"`, `TYPE: "FABRIC"`, `ENABLE_WHITELIST: "false"`, `EULA: "TRUE"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %s in\n%s", want, out)
		}
	}
}

func TestBackupSpecs(t *testing.T) {
	for _, a := range All() {
		for _, ex := range a.Backup.Exclude {
			top := strings.SplitN(ex, "/", 2)[0]
			if !strings.Contains(a.compose, "{{.Data}}/"+top+":") || strings.Contains(ex, "..") || strings.HasPrefix(ex, "/") {
				t.Errorf("%s leaves out %q, which isn't one of its folders", a.Name, ex)
			}
		}
		if a.Backup.Live() && (a.Game == nil || len(a.Game.Console) == 0 || len(a.Backup.After) == 0) {
			t.Errorf("%s keeps running during backups but has no console to pause and resume saving", a.Name)
		}
		if len(a.Backup.Exclude) > 0 && a.Backup.Note == "" && a.Name != "onlyoffice" {
			t.Errorf("%s leaves folders out of backups without saying so", a.Name)
		}
	}
}

func TestWebmail(t *testing.T) {
	a, err := Get("roundcube")
	if err != nil {
		t.Fatal(err)
	}
	out, err := a.Compose(Install{ID: "abcdef123456", Port: 20001, Domain: "mail.example.com", Data: "/srv/own/apps/abcdef123456",
		Secrets: map[string]string{"des_key": "Secret_value_0123456789"}, TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	y := string(out)
	// Docker Compose reads $ as a variable: PHP's must be written $$.
	for _, line := range strings.Split(y, "\n") {
		if i := strings.Index(line, "$"); i >= 0 && !strings.Contains(line, "$$config") {
			t.Errorf("an unescaped $: %s", line)
		}
	}
	for _, want := range []string{"subnet: " + WebmailNet, "ssl://" + WebmailHost, "'Secret_value_0123456789'", `ROUNDCUBEMAIL_SMTP_PORT: "465"`} {
		if !strings.Contains(y, want) {
			t.Errorf("webmail compose lacks %q", want)
		}
	}
	if !a.Single || len(a.Needs) != 1 || a.Needs[0] != "mail" {
		t.Error("webmail must need email and be one per server (its network is fixed)")
	}
}

func TestRelay(t *testing.T) {
	a, err := Get("riftline-relay")
	if err != nil {
		t.Fatal(err)
	}
	if a.Game == nil || a.Game.EULA != "" || a.Game.RelayKey == "" || a.Game.Protocol != "udp" {
		t.Fatalf("game = %+v", a.Game)
	}
	out, err := a.Compose(Install{ID: "abcdef123456", Port: 29871, Data: "/srv/own/apps/abcdef123456",
		Secrets: map[string]string{"relay_key": "Secret_value_0123456789"}, TZ: "UTC", Options: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	y := string(out)
	for _, want := range []string{`ports: ["29871:29870/udp"]`, `GR_KEY: "Secret_value_0123456789"`, `user: "65534:65534"`,
		"cap_drop: [ALL]", `security_opt: ["no-new-privileges:true"]`, "target: /relay/relay.py", "    content: |\n      #!/usr/bin/env python3\n"} {
		if !strings.Contains(y, want) {
			t.Errorf("relay compose lacks %q", want)
		}
	}
	// The whole program is in the config, each line indented under it.
	_, block, _ := strings.Cut(y, "    content: |\n")
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(block, "\n"), "\n") {
		if line != "" && !strings.HasPrefix(line, "      ") {
			t.Fatalf("a line of the relay isn't inside the config: %q", line)
		}
		lines = append(lines, strings.TrimPrefix(line, "      "))
	}
	if got := strings.Join(lines, "\n") + "\n"; got != strings.ReplaceAll(riftline.Relay, "$", "$$") {
		t.Error("the relay in the compose file differs from relay.py")
	}
}

func TestRenamedApps(t *testing.T) {
	// Relays installed as game-route-relay (Project OWN 0.15.0) are Riftline relays.
	a, err := Get("game-route-relay")
	if err != nil || a.Name != "riftline-relay" {
		t.Fatalf("Get(game-route-relay) = %v, %v", a, err)
	}
	for old, now := range renamed {
		if _, ok := catalog[now]; !ok {
			t.Errorf("%s was renamed to %s, which isn't in the catalogue", old, now)
		}
		if _, ok := catalog[old]; ok {
			t.Errorf("%s is still in the catalogue under its old name", old)
		}
	}
}

func TestLinuxGSMGames(t *testing.T) {
	a, err := Get("game-server")
	if err != nil {
		t.Fatal(err)
	}
	if !a.Game.Discover || a.Game.Port != 0 || len(lgsmGames) < 100 {
		t.Fatalf("game = %+v, %d games", a.Game, len(lgsmGames))
	}
	digest := regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	for _, g := range lgsmGames {
		opts, err := a.Game.CheckOptions(map[string]string{"game": g.Short})
		if err != nil {
			t.Fatalf("%s: %v", g.Short, err)
		}
		out, err := a.Compose(Install{ID: "abcdef123456", Data: "/srv/own/apps/abcdef123456", TZ: "UTC", Options: opts})
		if err != nil {
			t.Fatalf("%s: %v", g.Short, err)
		}
		y := string(out)
		if !digest.MatchString(g.Digest) || !strings.Contains(y, "gameservermanagers/gameserver:"+g.Short+"@"+g.Digest+"\n") {
			t.Errorf("%s: the image isn't pinned: %s", g.Short, y)
		}
		if a.Game.Options[0].Labels[g.Short] != g.Name || !strings.HasSuffix(g.Server, "server") {
			t.Errorf("%s: name %q, server %q", g.Short, a.Game.Options[0].Labels[g.Short], g.Server)
		}
		if args := a.ConsoleArgs(opts); len(args) != 2 || args[0] != "./"+g.Server || args[1] != "send" {
			t.Errorf("%s: console %v", g.Short, args)
		}
	}
	// Only games that find their own ports share the server's network.
	for _, x := range All() {
		y := x.compose
		if strings.Contains(y, "network_mode: host") != (x.Game != nil && x.Game.Discover) {
			t.Errorf("%s: network_mode host only for games that find their own ports", x.Name)
		}
		if strings.Contains(y, "privileged") || strings.Contains(y, "/var/run/docker.sock") {
			t.Errorf("%s asks for too much", x.Name)
		}
	}
	if _, err := a.Game.CheckOptions(map[string]string{"game": "mc"}); err == nil {
		t.Error("Minecraft through LinuxGSM (it has apps of its own)")
	}
	if _, err := a.Game.CheckOptions(map[string]string{"game": "vh; rm -rf /"}); err == nil {
		t.Error("a game that isn't on the list")
	}
}

func TestLGSMPorts(t *testing.T) {
	b, err := os.ReadFile("testdata/lgsm-details-luanti.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := LGSMPorts(string(b)); strings.Join(got, " ") != "30000/udp" {
		t.Errorf("luanti ports = %v", got)
	}
	cs := `Ports
================================================================================
DESCRIPTION  PORT   PROTOCOL  LISTEN
Game         27015  udp       1
Game         27015  tcp       1
Query        27015  udp       1
SourceTV     27020  udp       0
Client       27005  udp       0

Status:	STARTED
`
	if got := LGSMPorts("Server IP: 0.0.0.0:27015\n" + cs); strings.Join(got, " ") != "27015/udp 27015/tcp 27020/udp 27005/udp" {
		t.Errorf("cs2 ports = %v", got)
	}
	if LGSMPorts("no table here 27015 udp") != nil {
		t.Error("ports without a table")
	}
}

// On your own computer an app opens at http://NAME.localhost, so nothing in
// its settings may send people to https there; on a server, everything does.
func TestAddresses(t *testing.T) {
	for name, a := range catalog {
		if a.Game != nil {
			continue
		}
		in := Install{ID: "abcdef123456", Port: 20001, Data: "/srv/own/apps/abcdef123456", TZ: "UTC", Secrets: map[string]string{}}
		for _, n := range a.SecretNames() {
			in.Secrets[n] = "Secret_value_0123456789"
		}
		for domain, wrong := range map[string][]string{
			"app.localhost":   {"https://app.localhost", "PROTOCOL: https", `PROTOCOL: "https"`},
			"app.example.com": {"http://app.example.com", "PROTOCOL: http\n", `PROTOCOL: "http"`, `SECURE_COOKIE: "false"`},
		} {
			in.Domain = domain
			out, err := a.Compose(in)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			for _, w := range wrong {
				if strings.Contains(string(out), w) {
					t.Errorf("%s at %s has %q in its settings", name, domain, w)
				}
			}
		}
	}
}
