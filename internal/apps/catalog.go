// Package apps is the app catalogue: popular open-source apps installed with
// one click. Each app runs in Docker from images pinned to a version and its
// digest by the app list (package applist), so it only changes when someone
// clicks Update; it listens only on 127.0.0.1, and is reached through its own
// site in the web server, with HTTPS.
package apps

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/template"

	"github.com/projectownhq/own/internal/applist"
	"github.com/projectownhq/own/internal/validate"
	"github.com/projectownhq/own/riftline"
)

// App is one entry in the catalogue.
type App struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Purpose  string `json:"purpose"`
	Category string `json:"category"`
	// MemoryMB is roughly what the app uses running; MinMemoryMB is the
	// server memory below which installing it isn't offered.
	MemoryMB    int `json:"memoryMb"`
	MinMemoryMB int `json:"minMemoryMb"`
	DiskMB      int `json:"diskMb"`
	// Version is the app list's (see at), except for the few apps whose
	// version is Project OWN's own to decide.
	Version  string            `json:"version"`
	images   map[string]string // each image's tag and digest at that version
	Homepage string            `json:"homepage"`
	// After says what to do once it's running, in plain words.
	After string `json:"after"`
	// Login names generated credentials shown once ("admin user", ...).
	Login   []string `json:"login,omitempty"`
	secrets []string // names of secrets the compose file needs
	compose string
	// Writable folders and the user ID that must own them, for images
	// that don't run as root.
	Folders map[string]int `json:"-"`
	// Game is set for game servers: they have no site; players connect
	// straight to a public port.
	Game *Game `json:"game,omitempty"`
	// Backup says how the app is backed up.
	Backup BackupSpec `json:"backup"`
	// Needs lists packages that must be installed first, such as email
	// for webmail.
	Needs []string `json:"needs,omitempty"`
	// Single apps can be installed only once on a server.
	Single bool `json:"single,omitempty"`
	custom bool // one of yours: its compose file is used as it is
}

// Webmail reaches the server's own mail through a Docker network of its
// own, always this one, so fail2ban can tell its connections apart: a
// wrong password typed into webmail must ban the person typing it (seen
// in the web server's log), not the webmail itself.
const (
	WebmailNet  = "172.31.250.0/24"
	WebmailHost = "172.31.250.1" // the server, as the webmail sees it
)

// BackupSpec is how an app is backed up. Unless it has console commands to
// pause its saving, it stops for the moment of the backup and starts again
// straight after, so its databases are copied at rest and a restore is a
// plain copy of files.
type BackupSpec struct {
	// Exclude lists folders under the app's folder that backups leave out:
	// caches, and big libraries that are made again or kept elsewhere.
	Exclude []string `json:"exclude,omitempty"`
	// Before and After are console commands for apps that keep running:
	// flush and pause saving, then resume it.
	Before []string `json:"-"`
	After  []string `json:"-"`
	// Note says, in plain words, what's left out or how it's done.
	Note string `json:"note,omitempty"`
}

// Live says whether the app keeps running while it's backed up.
func (b BackupSpec) Live() bool { return len(b.Before) > 0 }

// Game describes a game server's public side.
type Game struct {
	Port     int      `json:"port"`     // the usual port, such as 25565
	Protocol string   `json:"protocol"` // tcp or udp
	EULA     string   `json:"eula"`     // terms the owner must accept first, if any
	Service  string   `json:"-"`        // its compose service: watched while starting, and sent commands
	Console  []string `json:"-"`        // the command inside it that takes a server command
	Options  []Option `json:"options"`
	// MinHeapMB and the default heap are for Java servers' MEMORY setting;
	// zero means the game sizes itself.
	MinHeapMB int `json:"minHeapMb,omitempty"`
	// RelayKey, for a Riftline relay, names the secret that is its key: the
	// panel shows the relay code players paste into Riftline.
	RelayKey string `json:"relayKey,omitempty"`
	// Discover is set for games that use the server's own network and
	// whose ports are only known once they run: the helper asks the game
	// for them, and the firewall opens those.
	Discover bool `json:"discover,omitempty"`
	// ExecUser runs console commands as this user inside the container.
	ExecUser string `json:"-"`
	// StartMinutes is how long the first start may take (15 if unset).
	StartMinutes int `json:"-"`
}

// Option is one choice when installing a game server.
type Option struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Hint    string   `json:"hint,omitempty"`
	Choices []string `json:"choices,omitempty"` // a fixed list, or free text matching pattern
	// Labels names choices for people, such as "vh": "Valheim".
	Labels  map[string]string `json:"labels,omitempty"`
	Default string            `json:"default"`
	pattern *regexp.Regexp
}

// Check validates a chosen value. Values end up in a compose file, inside
// double quotes, so free text is limited to plain characters.
func (o Option) Check(v string) error {
	if len(o.Choices) > 0 {
		for _, c := range o.Choices {
			if v == c {
				return nil
			}
		}
		return fmt.Errorf("%s: choose one of %v", o.Label, o.Choices)
	}
	if o.pattern != nil && !o.pattern.MatchString(v) {
		return fmt.Errorf("%s: %s", o.Label, o.Hint)
	}
	return nil
}

// Options fills in defaults and checks every value; it returns the options
// to install with.
func (g *Game) CheckOptions(in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for _, o := range g.Options {
		v, ok := in[o.Key]
		if !ok || v == "" {
			v = o.Default
		}
		if err := o.Check(v); err != nil {
			return nil, err
		}
		out[o.Key] = v
	}
	for k := range in {
		if _, ok := out[k]; !ok {
			return nil, fmt.Errorf("unknown setting %q", k)
		}
	}
	return out, nil
}

// Install is what the compose template is filled with.
type Install struct {
	ID      string            // the app's ID, also its Docker project name
	Port    int               // the port on 127.0.0.1 the site forwards to, or a game's public port
	Domain  string            // where it's reached
	Data    string            // its folder: /srv/own/apps/ID
	Secrets map[string]string // generated passwords and keys
	TZ      string
	// Game servers only.
	MemoryMB int               // a Java server's heap
	Options  map[string]string // checked with CheckOptions
}

// URL is where the app is opened, and Scheme its http or https (plain http
// only for a NAME.localhost on your own computer).
func (in Install) URL() string    { return validate.SiteURL(in.Domain) }
func (in Install) Scheme() string { return validate.Scheme(in.Domain) }

var secretRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// Compose returns the app's Docker Compose file for an install.
func (a *App) Compose(in Install) ([]byte, error) {
	if a.custom {
		return []byte(a.compose), nil // checked when it was installed; no template
	}
	for _, n := range a.secrets {
		if !secretRe.MatchString(in.Secrets[n]) {
			return nil, fmt.Errorf("missing or bad secret %q", n)
		}
	}
	t, err := template.New(a.Name).Option("missingkey=error").Funcs(composeFuncs).
		Funcs(template.FuncMap{"image": a.image}).Parse(a.compose)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = t.Execute(&b, in)
	return b.Bytes(), err
}

// SecretNames lists the secrets an install needs generated.
func (a *App) SecretNames() []string { return append([]string(nil), a.secrets...) }

// renamed maps names apps had before to their names now, so apps installed
// under an old name keep working.
var renamed = map[string]string{
	"game-route-relay": "riftline-relay", // Riftline was called Game Route in Project OWN 0.15.0
}

// entry is a catalogue app without a version, by its name now or a name it
// had before.
func entry(name string) (*App, error) {
	if now, ok := renamed[name]; ok {
		name = now
	}
	a, ok := catalog[name]
	if !ok {
		return nil, fmt.Errorf("there's no app called %q", name)
	}
	return a, nil
}

// at is the app at a version of the app list.
func (a *App) at(b applist.DockerBuild) *App {
	c := *a
	c.Version, c.images = b.Version, b.Images
	return &c
}

// image is an image of the app at its version, for its compose file.
func (a *App) image(name string) (string, error) {
	tag, ok := a.images[name]
	if !ok {
		return "", fmt.Errorf("%s has no version of %s pinned", a.Title, name)
	}
	return name + ":" + tag, nil
}

// Get returns a catalogue app at the version it's installed in now.
func Get(name string) (*App, error) {
	a, err := entry(name)
	if err != nil || len(applist.DockerImages(a.Name)) == 0 {
		return a, err
	}
	b, ok := applist.Current().DockerBuild(a.Name)
	if !ok {
		return nil, fmt.Errorf("%s has no version pinned", a.Title)
	}
	return a.at(b), nil
}

// Next returns a catalogue app at the version one that's installed in
// version have updates to, and whether that's a newer one. It's the newest,
// but for an app that can't skip a major version.
func Next(name, have string) (*App, bool, error) {
	a, err := entry(name)
	if err != nil {
		return nil, false, err
	}
	if len(applist.DockerImages(a.Name)) == 0 {
		return a, a.Version != have, nil
	}
	b, newer := applist.Current().DockerNext(a.Name, have)
	if b.Version == "" {
		return nil, false, fmt.Errorf("%s %s has no version it can go to", a.Title, have)
	}
	return a.at(b), newer, nil
}

var imageRe = regexp.MustCompile(`(?m)^\s+image:\s*"?([^\s"@]+):([A-Za-z0-9_][A-Za-z0-9._-]*)(@sha256:[0-9a-f]{64})?"?\s*$`)

// inCompose reads an app's version and images back from the compose file it
// was given.
func (a *App) inCompose(compose []byte) applist.DockerBuild {
	b := applist.DockerBuild{Images: map[string]string{}}
	want := applist.DockerImages(a.Name)
	for _, m := range imageRe.FindAllSubmatch(compose, -1) {
		name, tag := string(m[1]), string(m[2])+string(m[3])
		if !slices.Contains(want, name) {
			continue
		}
		b.Images[name] = tag
		if name == want[0] {
			b.Version, _, _ = strings.Cut(strings.TrimPrefix(string(m[2]), "v"), "-") // v3.4.2, 1.7.7-apache
		}
	}
	return b
}

// VersionIn is the version of a catalogue app in the compose file it was
// given: what's there, also after a restore brought an older one back. It's
// "" for an app whose version isn't the app list's to decide.
func VersionIn(name string, compose []byte) string {
	a, err := entry(name)
	if err != nil {
		return ""
	}
	return a.inCompose(compose).Version
}

// NextFor is Next for an app with this compose file: at a newer version if
// there's one it can go to, and else as it is, never at an older one, which
// couldn't read its data.
func NextFor(name string, compose []byte) (a *App, newer bool, err error) {
	if a, err = entry(name); err != nil {
		return nil, false, err
	}
	has := a.inCompose(compose)
	if has.Version == "" {
		a, err = Get(name)
		return a, true, err
	}
	if b, newer := applist.Current().DockerNext(a.Name, has.Version); newer {
		return a.at(b), true, nil
	}
	return a.at(has), false, nil
}

// All returns the catalogue by category, then title.
func All() []*App {
	out := make([]*App, 0, len(catalog))
	for name := range catalog {
		if a, err := Get(name); err == nil {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Title < out[j].Title
	})
	return out
}

// Choices shared by the Minecraft servers.
var (
	mcMode       = Option{Key: "mode", Label: "Game mode", Choices: []string{"survival", "creative", "adventure"}, Default: "survival"}
	mcDifficulty = Option{Key: "difficulty", Label: "Difficulty", Choices: []string{"peaceful", "easy", "normal", "hard"}, Default: "normal"}
	mcPlayers    = Option{Key: "maxPlayers", Label: "Most players at once", Default: "10", Hint: "a number from 1 to 100",
		pattern: regexp.MustCompile(`^([1-9]|[1-9][0-9]|100)$`)}
	mcName = Option{Key: "motd", Label: "Server name", Default: "A Project OWN server", Hint: "letters, digits, spaces and . , ! ? ' & ( ) - _, up to 59",
		pattern: regexp.MustCompile(`^[A-Za-z0-9 .,!?'&()_-]{1,59}$`)}
	mcAllow = Option{Key: "whitelist", Label: "Only invited players", Choices: []string{"on", "off"}, Default: "on",
		Hint: "On: add players by name from the server's console first. Off: anyone who knows the address can join."}
)

// Every web app's service binds to 127.0.0.1 only: Docker's published ports
// would otherwise skip the server's firewall. Game servers publish their
// one game port, which the firewall opens on purpose.
var catalog = map[string]*App{
	"roundcube": {
		Name: "roundcube", Title: "Roundcube webmail", Category: "Email",
		Purpose:  "Read and send your email in the browser, from any computer. Uses the mailboxes on this server's Email page.",
		MemoryMB: 50, MinMemoryMB: 768, DiskMB: 1100, Homepage: "https://roundcube.net",
		After:   "Give the site a free certificate. Then open it and sign in with a mailbox's full address (such as you@example.com) and its password.",
		Needs:   []string{"mail"},
		Single:  true,
		secrets: []string{"des_key"},
		Folders: map[string]int{"db": 33}, // www-data
		// It connects to the server's IMAP and SMTP over TLS, by address
		// on a private network, so it skips checking the certificate's name.
		compose: `services:
  roundcube:
    image: {{image "docker.io/roundcube/roundcubemail"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:80"]
    volumes: ["{{.Data}}/db:/var/roundcube/db"]
    networks: [mail]
    configs:
      - source: own
        target: /var/roundcube/config/own.php
    environment:
      ROUNDCUBEMAIL_DEFAULT_HOST: "ssl://` + WebmailHost + `"
      ROUNDCUBEMAIL_DEFAULT_PORT: "993"
      ROUNDCUBEMAIL_SMTP_SERVER: "ssl://` + WebmailHost + `"
      ROUNDCUBEMAIL_SMTP_PORT: "465"
      ROUNDCUBEMAIL_DB_TYPE: sqlite
      ROUNDCUBEMAIL_UPLOAD_MAX_FILESIZE: "25M"
      TZ: "{{.TZ}}"
networks:
  mail:
    ipam:
      config:
        - subnet: ` + WebmailNet + `
          gateway: ` + WebmailHost + `
configs:
  own:
    content: |
      <?php
      $$config['des_key'] = '{{index .Secrets "des_key"}}';
      $$config['cipher_method'] = 'AES-256-CBC';
      $$config['imap_conn_options'] = ['ssl' => ['verify_peer' => false, 'verify_peer_name' => false]];
      $$config['smtp_conn_options'] = ['ssl' => ['verify_peer' => false, 'verify_peer_name' => false]];
      $$config['proxy_whitelist'] = ['` + WebmailHost + `'];
      $$config['product_name'] = 'Webmail';
      $$config['support_url'] = '';
`,
	},
	"minecraft-java": {
		Name: "minecraft-java", Title: "Minecraft: Java Edition", Category: "Games",
		Purpose:  "A Minecraft server for you and your friends on PCs and Macs. Paper (fast, with plugins), plain Vanilla or Fabric (mods).",
		MemoryMB: 1200, MinMemoryMB: 2048, DiskMB: 1500, Homepage: "https://docker-minecraft-server.readthedocs.io",
		Backup:  BackupSpec{Before: []string{"save-off", "save-all flush"}, After: []string{"save-on"}, Note: "It keeps running: saving pauses for the moment of the backup, so nobody is disconnected."},
		After:   "Add yourself to the players allowed in, from the server's Console: whitelist add YourName, and op YourName to manage it. Then connect in Minecraft with this server's address.",
		secrets: []string{"rcon_password"},
		Game: &Game{Port: 25565, Protocol: "tcp", EULA: "https://www.minecraft.net/en-us/eula", Service: "mc", Console: []string{"rcon-cli"}, MinHeapMB: 1024,
			Options: []Option{
				{Key: "type", Label: "Server type", Choices: []string{"PAPER", "VANILLA", "FABRIC"}, Default: "PAPER",
					Hint: "Paper runs faster and takes plugins; Fabric takes mods; Vanilla is Minecraft as it comes."},
				{Key: "version", Label: "Minecraft version", Default: "LATEST", Hint: "LATEST, or a version such as 1.21.4",
					pattern: regexp.MustCompile(`^(LATEST|1\.[0-9]{1,2}(\.[0-9]{1,2})?)$`)},
				mcMode, mcDifficulty, mcPlayers, mcName, mcAllow,
			}},
		compose: `services:
  mc:
    image: {{image "docker.io/itzg/minecraft-server"}}
    restart: unless-stopped
    ports: ["{{.Port}}:25565/tcp"]
    volumes: ["{{.Data}}/data:/data"]
    stop_grace_period: 1m
    tty: true
    stdin_open: true
    environment:
      EULA: "TRUE"
      TYPE: "{{index .Options "type"}}"
      VERSION: "{{index .Options "version"}}"
      INIT_MEMORY: "512M"
      MAX_MEMORY: "{{.MemoryMB}}M"
      MODE: "{{index .Options "mode"}}"
      DIFFICULTY: "{{index .Options "difficulty"}}"
      MAX_PLAYERS: "{{index .Options "maxPlayers"}}"
      MOTD: "{{index .Options "motd"}}"
      ENABLE_WHITELIST: "{{if eq (index .Options "whitelist") "on"}}true{{else}}false{{end}}"
      ENFORCE_WHITELIST: "{{if eq (index .Options "whitelist") "on"}}true{{else}}false{{end}}"
      ENABLE_RCON: "true"
      RCON_PASSWORD: "{{index .Secrets "rcon_password"}}"
      TZ: "{{.TZ}}"
`,
	},
	"minecraft-bedrock": {
		Name: "minecraft-bedrock", Title: "Minecraft: Bedrock Edition", Category: "Games",
		Purpose:  "A Minecraft server for phones, tablets, Windows, Xbox, PlayStation and Switch. Light enough for a small server.",
		MemoryMB: 350, MinMemoryMB: 1024, DiskMB: 400, Homepage: "https://github.com/itzg/docker-minecraft-bedrock-server",
		Backup: BackupSpec{Note: "It stops for the moment of the backup, so players are disconnected briefly."},
		After:  "Add yourself to the players allowed in, from the server's Console: allowlist add YourGamertag. Then in Minecraft, under Servers, add this server's address and port.",
		Game: &Game{Port: 19132, Protocol: "udp", EULA: "https://www.minecraft.net/en-us/eula", Service: "bedrock", Console: []string{"send-command"},
			Options: []Option{mcMode, mcDifficulty, mcPlayers, mcName, mcAllow}},
		compose: `services:
  bedrock:
    image: {{image "docker.io/itzg/minecraft-bedrock-server"}}
    restart: unless-stopped
    ports: ["{{.Port}}:19132/udp"]
    volumes: ["{{.Data}}/data:/data"]
    stop_grace_period: 1m
    tty: true
    stdin_open: true
    environment:
      EULA: "TRUE"
      VERSION: "LATEST"
      GAMEMODE: "{{index .Options "mode"}}"
      DIFFICULTY: "{{index .Options "difficulty"}}"
      MAX_PLAYERS: "{{index .Options "maxPlayers"}}"
      SERVER_NAME: "{{index .Options "motd"}}"
      ALLOW_LIST: "{{if eq (index .Options "whitelist") "on"}}true{{else}}false{{end}}"
      TZ: "{{.TZ}}"
`,
	},
	"riftline-relay": {
		Name: "riftline-relay", Title: "Riftline relay", Category: "Games",
		Purpose:  "Lower ping in online games: Riftline on a Windows PC sends the game's traffic through this server, on a better path than the internet provider's. For you and the friends you give its code to.",
		MemoryMB: 20, MinMemoryMB: 512, DiskMB: 80, Version: "1.0.0", Homepage: "https://zaimzamzuri.my/riftline/",
		Backup:  BackupSpec{Note: "It keeps nothing but its key, so its backups are tiny. It stops for the moment of each one."},
		After:   "In Riftline on your PC, choose Add relay and paste the relay code. No Riftline yet? In PowerShell: irm https://zaimzamzuri.my/riftline/win | iex. The code is here under Apps (Relay code) whenever you need it again, for you or a friend.",
		secrets: []string{"relay_key"},
		Game:    &Game{Port: riftline.Port, Protocol: "udp", Service: "relay", RelayKey: "relay_key"},
		compose: relayCompose(),
	},
	"uptime-kuma": {
		Name: "uptime-kuma", Title: "Uptime Kuma", Category: "Tools",
		Purpose:  "Watches your websites and services and tells you when one goes down, by email, Telegram, Discord and more.",
		MemoryMB: 130, MinMemoryMB: 768, DiskMB: 2600, Homepage: "https://uptime.kuma.pet",
		After: "Open it and create your admin account on the first page.",
		compose: `services:
  uptime-kuma:
    image: {{image "docker.io/louislam/uptime-kuma"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:3001"]
    volumes: ["{{.Data}}/data:/app/data"]
    environment:
      TZ: "{{.TZ}}"
      # Use its built-in SQLite database rather than asking on the first page.
      UPTIME_KUMA_DB_TYPE: sqlite
`,
	},
	"vaultwarden": {
		Name: "vaultwarden", Title: "Vaultwarden", Category: "Security",
		Purpose:  "A password manager for you and your family or team. Works with the Bitwarden apps and browser extensions.",
		MemoryMB: 20, MinMemoryMB: 512, DiskMB: 450, Homepage: "https://github.com/dani-garcia/vaultwarden",
		After:   "Give the site a free certificate first (it needs HTTPS). Then open it and create your account. When everyone has an account, turn sign-ups off with the admin page, using the admin token below.",
		Login:   []string{"admin token"},
		secrets: []string{"admin_token"},
		compose: `services:
  vaultwarden:
    image: {{image "docker.io/vaultwarden/server"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:80"]
    volumes: ["{{.Data}}/data:/data"]
    environment:
      DOMAIN: "{{.URL}}"
      ADMIN_TOKEN: "{{index .Secrets "admin_token"}}"
      TZ: "{{.TZ}}"
`,
	},
	"code-server": {
		Name: "code-server", Title: "VS Code in the browser (code-server)", Category: "Development",
		Purpose:  "Visual Studio Code running on this server, in any browser: code from a laptop, a tablet or a borrowed computer.",
		MemoryMB: 150, MinMemoryMB: 1024, DiskMB: 1600, Homepage: "https://github.com/coder/code-server",
		After:   "Open it and sign in with the password below. Your files live in the app's folder on this server.",
		Login:   []string{"password"},
		secrets: []string{"password"},
		Folders: map[string]int{"home": 1000},
		compose: `services:
  code-server:
    image: {{image "docker.io/codercom/code-server"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:8080"]
    volumes: ["{{.Data}}/home:/home/coder"]
    environment:
      PASSWORD: "{{index .Secrets "password"}}"
      TZ: "{{.TZ}}"
`,
	},
	"jellyfin": {
		Name: "jellyfin", Title: "Jellyfin", Category: "Media",
		Purpose:  "Your own Netflix: stream your films, series and music to TVs, phones and browsers.",
		MemoryMB: 200, MinMemoryMB: 1536, DiskMB: 2500, Homepage: "https://jellyfin.org",
		Backup: BackupSpec{Exclude: []string{"cache", "media"}, Note: "The media folder (your films, shows and music) is left out: keep those somewhere else too. Settings, users and watch history are backed up."},
		After:  "Open it and follow its setup. Put your media in the app's media folder (upload it over SFTP or copy it on the server), then add that folder in Jellyfin as /media.",
		compose: `services:
  jellyfin:
    image: {{image "docker.io/jellyfin/jellyfin"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:8096"]
    volumes:
      - "{{.Data}}/config:/config"
      - "{{.Data}}/cache:/cache"
      - "{{.Data}}/media:/media"
    environment:
      TZ: "{{.TZ}}"
`,
	},
	"n8n": {
		Name: "n8n", Title: "n8n", Category: "Tools",
		Purpose:  "Automate work between your apps, like Zapier: hundreds of integrations, on your own server.",
		MemoryMB: 800, MinMemoryMB: 2048, DiskMB: 2200, Homepage: "https://n8n.io",
		After:   "Open it and create the owner account.",
		Folders: map[string]int{"data": 1000},
		compose: `services:
  n8n:
    image: {{image "docker.io/n8nio/n8n"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:5678"]
    volumes: ["{{.Data}}/data:/home/node/.n8n"]
    environment:
      N8N_HOST: "{{.Domain}}"
      N8N_PROTOCOL: "{{.Scheme}}"
      N8N_SECURE_COOKIE: "{{eq .Scheme "https"}}"
      WEBHOOK_URL: "{{.URL}}/"
      GENERIC_TIMEZONE: "{{.TZ}}"
      TZ: "{{.TZ}}"
`,
	},
	"forgejo": {
		Name: "forgejo", Title: "Forgejo", Category: "Development",
		Purpose:  "Your own GitHub: Git repositories, issues, pull requests and CI for you or your team.",
		MemoryMB: 120, MinMemoryMB: 1024, DiskMB: 350, Homepage: "https://forgejo.org",
		After: "Open it and finish the installation page (the database is already chosen). The first account you register becomes the administrator. Push and pull over HTTPS.",
		compose: `services:
  forgejo:
    image: {{image "codeberg.org/forgejo/forgejo"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:3000"]
    volumes: ["{{.Data}}/data:/data"]
    environment:
      USER_UID: "1000"
      USER_GID: "1000"
      FORGEJO__database__DB_TYPE: "sqlite3"
      FORGEJO__server__ROOT_URL: "{{.URL}}/"
      FORGEJO__server__DISABLE_SSH: "true"
      TZ: "{{.TZ}}"
`,
	},
	"nextcloud": {
		Name: "nextcloud", Title: "Nextcloud", Category: "Files and office",
		Purpose:  "Files, photos, calendar and contacts in sync across your devices, like Google Drive. Add OnlyOffice to edit documents in it.",
		MemoryMB: 400, MinMemoryMB: 1536, DiskMB: 2700, Homepage: "https://nextcloud.com",
		After:   "Give the site a free certificate, then sign in with the admin account below. Install the Nextcloud apps for your phone and computer to sync.",
		Login:   []string{"admin user", "admin password"},
		secrets: []string{"admin_password", "db_password", "db_root_password"},
		compose: `services:
  nextcloud:
    image: {{image "docker.io/library/nextcloud"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:80"]
    depends_on: [db]
    volumes: ["{{.Data}}/html:/var/www/html"]
    environment:
      MYSQL_HOST: db
      MYSQL_DATABASE: nextcloud
      MYSQL_USER: nextcloud
      MYSQL_PASSWORD: "{{index .Secrets "db_password"}}"
      NEXTCLOUD_ADMIN_USER: admin
      NEXTCLOUD_ADMIN_PASSWORD: "{{index .Secrets "admin_password"}}"
      NEXTCLOUD_TRUSTED_DOMAINS: "{{.Domain}}"
      OVERWRITEPROTOCOL: {{.Scheme}}
      TRUSTED_PROXIES: "172.16.0.0/12 127.0.0.1"
      TZ: "{{.TZ}}"
  db:
    image: docker.io/library/mariadb:11.4
    restart: unless-stopped
    command: --transaction-isolation=READ-COMMITTED
    volumes: ["{{.Data}}/db:/var/lib/mysql"]
    environment:
      MARIADB_DATABASE: nextcloud
      MARIADB_USER: nextcloud
      MARIADB_PASSWORD: "{{index .Secrets "db_password"}}"
      MARIADB_ROOT_PASSWORD: "{{index .Secrets "db_root_password"}}"
`,
	},
	"onlyoffice": {
		Name: "onlyoffice", Title: "OnlyOffice Docs", Category: "Files and office",
		Purpose:  "Edit Word, Excel and PowerPoint files in the browser, together. Connects to Nextcloud and other file apps.",
		MemoryMB: 600, MinMemoryMB: 2048, DiskMB: 3200, Homepage: "https://www.onlyoffice.com",
		Backup:  BackupSpec{Exclude: []string{"logs"}},
		After:   "Give the site a free certificate. Then in Nextcloud, install the ONLYOFFICE app and enter this site's address and the secret key below.",
		Login:   []string{"secret key"},
		secrets: []string{"jwt_secret"},
		compose: `services:
  onlyoffice:
    image: {{image "docker.io/onlyoffice/documentserver"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:80"]
    volumes:
      - "{{.Data}}/data:/var/www/onlyoffice/Data"
      - "{{.Data}}/logs:/var/log/onlyoffice"
    environment:
      JWT_ENABLED: "true"
      JWT_SECRET: "{{index .Secrets "jwt_secret"}}"
`,
	},
	"paperless-ngx": {
		Name: "paperless-ngx", Title: "Paperless-ngx", Category: "Files and office",
		Purpose:  "Scan your paper documents once, then find any of them in seconds: letters, receipts, contracts.",
		MemoryMB: 650, MinMemoryMB: 2048, DiskMB: 3800, Homepage: "https://docs.paperless-ngx.com",
		Backup:  BackupSpec{Exclude: []string{"consume"}, Note: "The consume folder (files waiting to be read in) is left out."},
		After:   "Give the site a free certificate, then sign in with the admin account below.",
		Login:   []string{"admin user", "admin password"},
		secrets: []string{"admin_password", "secret_key"},
		compose: `services:
  paperless:
    image: {{image "ghcr.io/paperless-ngx/paperless-ngx"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:8000"]
    depends_on: [broker]
    volumes:
      - "{{.Data}}/data:/usr/src/paperless/data"
      - "{{.Data}}/media:/usr/src/paperless/media"
      - "{{.Data}}/consume:/usr/src/paperless/consume"
    environment:
      PAPERLESS_REDIS: redis://broker:6379
      PAPERLESS_URL: "{{.URL}}"
      PAPERLESS_SECRET_KEY: "{{index .Secrets "secret_key"}}"
      PAPERLESS_ADMIN_USER: admin
      PAPERLESS_ADMIN_PASSWORD: "{{index .Secrets "admin_password"}}"
      PAPERLESS_TIME_ZONE: "{{.TZ}}"
  broker:
    image: docker.io/valkey/valkey:8
    restart: unless-stopped
`,
	},
	"immich": {
		Name: "immich", Title: "Immich", Category: "Media",
		Purpose:  "Your own Google Photos: back up the photos and videos from your phone, with faces, places and search.",
		MemoryMB: 2500, MinMemoryMB: 4096, DiskMB: 4800, Homepage: "https://immich.app",
		Backup:  BackupSpec{Exclude: []string{"model-cache", "library/thumbs", "library/encoded-video"}, Note: "Thumbnails, converted videos and the face-recognition models are left out: Immich makes them again."},
		After:   "Give the site a free certificate. Then open it: the first account you create is the administrator. Install the Immich app on your phone and enter this site's address.",
		secrets: []string{"db_password"},
		compose: `services:
  immich-server:
    image: {{image "ghcr.io/immich-app/immich-server"}}
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:2283"]
    depends_on: [redis, database]
    volumes:
      - "{{.Data}}/library:/data"
      - /etc/localtime:/etc/localtime:ro
    environment: &env
      DB_HOSTNAME: database
      DB_USERNAME: postgres
      DB_PASSWORD: "{{index .Secrets "db_password"}}"
      DB_DATABASE_NAME: immich
      REDIS_HOSTNAME: redis
      TZ: "{{.TZ}}"
  immich-machine-learning:
    image: {{image "ghcr.io/immich-app/immich-machine-learning"}}
    restart: unless-stopped
    volumes: ["{{.Data}}/model-cache:/cache"]
    environment:
      <<: *env
      MACHINE_LEARNING_MODEL_REVISION: v2
  redis:
    image: docker.io/valkey/valkey:9@sha256:418652cfb58ef879d4978c33553735d7147016032d5aefaa14c828e611eb9dfd
    restart: unless-stopped
  database:
    image: ghcr.io/immich-app/postgres:14-vectorchord0.4.3-pgvectors0.2.0@sha256:bcf63357191b76a916ae5eb93464d65c07511da41e3bf7a8416db519b40b1c23
    restart: unless-stopped
    shm_size: 128mb
    volumes: ["{{.Data}}/postgres:/var/lib/postgresql/data"]
    environment:
      POSTGRES_PASSWORD: "{{index .Secrets "db_password"}}"
      POSTGRES_USER: postgres
      POSTGRES_DB: immich
      POSTGRES_INITDB_ARGS: "--data-checksums"
`,
	},
}

// relayCompose runs the Riftline relay from the plain Python image, with
// the program handed in as a config: nothing to build, and it runs as
// nobody, with no privileges. (A read-only container can't take a config
// written into the compose file, but nobody can't write to the image's
// files anyway.) Docker's own log is capped, since every session it opens
// writes a line.
func relayCompose() string {
	script := strings.ReplaceAll(riftline.Relay, "$", "$$") // Compose would read $ as a variable
	if strings.Contains(script, "{{") {
		panic("the relay script mustn't contain {{, which the compose template would read")
	}
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimRight(script, "\n"), "\n") {
		if line != "" {
			b.WriteString("      ")
		}
		b.WriteString(line + "\n")
	}
	return `services:
  relay:
    image: docker.io/library/python:3.14.10-alpine3.24
    restart: unless-stopped
    ports: ["{{.Port}}:` + fmt.Sprint(riftline.Port) + `/udp"]
    command: ["python", "-u", "/relay/relay.py", "--port", "` + fmt.Sprint(riftline.Port) + `"]
    user: "65534:65534"
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    configs:
      - source: relay
        target: /relay/relay.py
    environment:
      GR_KEY: "{{index .Secrets "relay_key"}}"
      PYTHONDONTWRITEBYTECODE: "1"
      TZ: "{{.TZ}}"
    logging:
      options: {max-size: "10m", max-file: "3"}
configs:
  relay:
    content: |
` + b.String()
}
