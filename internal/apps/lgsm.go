package apps

// Game servers from LinuxGSM (linuxgsm.com): over a hundred dedicated
// servers, from Valheim and Counter-Strike 2 to Rust, Palworld and Project
// Zomboid, each in LinuxGSM's own Docker image. LinuxGSM downloads the game
// (with SteamCMD for most) and keeps it up to date; Project OWN pins each
// image to a digest, runs it with the server's own network (each game has
// its own set of ports), asks it which ports it uses once it runs, and
// opens exactly those in the firewall.
//
// The list in lgsm_games.go is made by tools/lgsm-gen.

import (
	"regexp"
	"strings"
)

type lgsmGame struct {
	Short  string // the image tag, such as vh
	Server string // LinuxGSM's script for it, such as vhserver
	Name   string // the game, such as Valheim
	Digest string // the image's digest for this release
	Ports  string // its usual ports, before it runs ("2456")
}

var lgsmByShort = func() map[string]lgsmGame {
	m := map[string]lgsmGame{}
	for _, g := range lgsmGames {
		m[g.Short] = g
	}
	return m
}()

// LGSMGame returns a LinuxGSM game by its short name.
func LGSMGame(short string) (name, server string, ok bool) {
	g, ok := lgsmByShort[short]
	return g.Name, g.Server, ok
}

var composeFuncs = map[string]any{
	"lgsmDigest": func(short string) string { return lgsmByShort[short].Digest },
	"lgsmServer": func(short string) string { return lgsmByShort[short].Server },
}

// ConsoleArgs is the command inside the app's container that takes a
// console command, with {server} filled in from the game chosen.
func (a *App) ConsoleArgs(opts map[string]string) []string {
	if a.Game == nil {
		return nil
	}
	out := make([]string, len(a.Game.Console))
	for i, c := range a.Game.Console {
		out[i] = strings.ReplaceAll(c, "{server}", lgsmByShort[opts["game"]].Server)
	}
	return out
}

// lgsmPortRe reads the rows of the Ports table that LinuxGSM's details
// command prints: DESCRIPTION, PORT, PROTOCOL, LISTEN.
var lgsmPortRe = regexp.MustCompile(`(?m)^\s*([A-Za-z][A-Za-z0-9 /()-]*?)\s+(\d{2,5})\s+(tcp|udp)\b`)

// LGSMPorts reads the ports a LinuxGSM game uses from its details, such as
// ["2456/udp", "2457/udp"], each once, in the order given.
func LGSMPorts(details string) []string {
	at := strings.LastIndex(details, "DESCRIPTION")
	if at < 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, m := range lgsmPortRe.FindAllStringSubmatch(details[at:], -1) {
		p := m[2] + "/" + m[3]
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

func lgsmApp() *App {
	choices := make([]string, 0, len(lgsmGames))
	labels := map[string]string{}
	for _, g := range lgsmGames {
		choices = append(choices, g.Short)
		labels[g.Short] = g.Name
	}
	return &App{
		Name: "game-server", Title: "Game server (LinuxGSM)", Category: "Games",
		Purpose:  "Over a hundred dedicated game servers: Valheim, Counter-Strike 2, Rust, Palworld, Project Zomboid, Satisfactory, Factorio, ARK, Garry's Mod, Team Fortress 2 and more. LinuxGSM downloads the game and keeps it up to date.",
		MemoryMB: 1024, MinMemoryMB: 2048, DiskMB: 8192, Version: lgsmRelease, Homepage: "https://linuxgsm.com",
		Backup: BackupSpec{Exclude: []string{"data/serverfiles", "data/.steam", "data/Steam", "data/lgsm/backup"},
			Note: "The game's own files are left out (LinuxGSM downloads them again); its worlds, saves and settings are backed up. It stops for the moment of each backup."},
		After:   "The first start downloads the game: a few minutes for small ones, up to an hour for big ones. Players connect to this server's address and the game's port shown here. Change the game's settings in its folder on the server (data/config-lgsm and data/serverfiles), then restart it; Console sends commands to games that take them.",
		Folders: map[string]int{"data": 1000},
		Game: &Game{Protocol: "udp", Service: "game", Discover: true, ExecUser: "linuxgsm", StartMinutes: 90,
			Console: []string{"./{server}", "send"},
			Options: []Option{{Key: "game", Label: "Game", Choices: choices, Labels: labels, Default: "vh",
				Hint: "Big games (ARK, Rust, Palworld, Satisfactory and others) want 8 to 16 GB of memory and tens of GB of disk."}}},
		compose: `services:
  game:
    image: docker.io/gameservermanagers/gameserver:{{index .Options "game"}}@{{lgsmDigest (index .Options "game")}}
    restart: unless-stopped
    network_mode: host
    volumes: ["{{.Data}}/data:/data"]
    stop_grace_period: 1m
    environment:
      UPDATE_CHECK: "60"
      TZ: "{{.TZ}}"
    logging:
      options: {max-size: "10m", max-file: "3"}
`,
	}
}

func init() { catalog["game-server"] = lgsmApp() }
