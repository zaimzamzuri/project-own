// Package apps is the app catalogue: popular open-source apps installed with
// one click. Each app runs in Docker from images pinned to a version (so it
// only changes when Project OWN is updated), listens only on 127.0.0.1, and
// is reached through its own site in OpenLiteSpeed, with HTTPS.
package apps

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"text/template"
)

// App is one entry in the catalogue.
type App struct {
	Name     string `json:"name"`
	Title    string `json:"title"`
	Purpose  string `json:"purpose"`
	Category string `json:"category"`
	// MemoryMB is roughly what the app uses running; MinMemoryMB is the
	// server memory below which installing it isn't offered.
	MemoryMB    int    `json:"memoryMb"`
	MinMemoryMB int    `json:"minMemoryMb"`
	DiskMB      int    `json:"diskMb"`
	Version     string `json:"version"`
	Homepage    string `json:"homepage"`
	// After says what to do once it's running, in plain words.
	After string `json:"after"`
	// Login names generated credentials shown once ("admin user", ...).
	Login   []string `json:"login,omitempty"`
	secrets []string // names of secrets the compose file needs
	compose string
	// Writable folders and the user ID that must own them, for images
	// that don't run as root.
	Folders map[string]int `json:"-"`
}

// Install is what the compose template is filled with.
type Install struct {
	ID      string            // the app's ID, also its Docker project name
	Port    int               // the port on 127.0.0.1 the site forwards to
	Domain  string            // where it's reached
	Data    string            // its folder: /srv/own/apps/ID
	Secrets map[string]string // generated passwords and keys
	TZ      string
}

var secretRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// Compose returns the app's Docker Compose file for an install.
func (a *App) Compose(in Install) ([]byte, error) {
	for _, n := range a.secrets {
		if !secretRe.MatchString(in.Secrets[n]) {
			return nil, fmt.Errorf("missing or bad secret %q", n)
		}
	}
	t, err := template.New(a.Name).Option("missingkey=error").Parse(a.compose)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = t.Execute(&b, in)
	return b.Bytes(), err
}

// SecretNames lists the secrets an install needs generated.
func (a *App) SecretNames() []string { return append([]string(nil), a.secrets...) }

// Get returns a catalogue app.
func Get(name string) (*App, error) {
	a, ok := catalog[name]
	if !ok {
		return nil, fmt.Errorf("there's no app called %q", name)
	}
	return a, nil
}

// All returns the catalogue by category, then title.
func All() []*App {
	out := make([]*App, 0, len(catalog))
	for _, a := range catalog {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Title < out[j].Title
	})
	return out
}

// Every service binds to 127.0.0.1 only: Docker's published ports would
// otherwise skip the server's firewall.
var catalog = map[string]*App{
	"uptime-kuma": {
		Name: "uptime-kuma", Title: "Uptime Kuma", Category: "Tools",
		Purpose:  "Watches your websites and services and tells you when one goes down, by email, Telegram, Discord and more.",
		MemoryMB: 130, MinMemoryMB: 768, DiskMB: 2600, Version: "2.5.12", Homepage: "https://uptime.kuma.pet",
		After: "Open it and create your admin account on the first page.",
		compose: `services:
  uptime-kuma:
    image: docker.io/louislam/uptime-kuma:2.5.12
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
		MemoryMB: 20, MinMemoryMB: 512, DiskMB: 450, Version: "1.37.5", Homepage: "https://github.com/dani-garcia/vaultwarden",
		After:   "Give the site a free certificate first (it needs HTTPS). Then open it and create your account. When everyone has an account, turn sign-ups off with the admin page, using the admin token below.",
		Login:   []string{"admin token"},
		secrets: []string{"admin_token"},
		compose: `services:
  vaultwarden:
    image: docker.io/vaultwarden/server:1.37.5
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:80"]
    volumes: ["{{.Data}}/data:/data"]
    environment:
      DOMAIN: "https://{{.Domain}}"
      ADMIN_TOKEN: "{{index .Secrets "admin_token"}}"
      TZ: "{{.TZ}}"
`,
	},
	"code-server": {
		Name: "code-server", Title: "VS Code in the browser (code-server)", Category: "Development",
		Purpose:  "Visual Studio Code running on this server, in any browser: code from a laptop, a tablet or a borrowed computer.",
		MemoryMB: 150, MinMemoryMB: 1024, DiskMB: 1600, Version: "4.146.0", Homepage: "https://github.com/coder/code-server",
		After:   "Open it and sign in with the password below. Your files live in the app's folder on this server.",
		Login:   []string{"password"},
		secrets: []string{"password"},
		Folders: map[string]int{"home": 1000},
		compose: `services:
  code-server:
    image: docker.io/codercom/code-server:4.146.0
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
		MemoryMB: 200, MinMemoryMB: 1536, DiskMB: 2500, Version: "12.4", Homepage: "https://jellyfin.org",
		After: "Open it and follow its setup. Put your media in the app's media folder (upload it over SFTP or copy it on the server), then add that folder in Jellyfin as /media.",
		compose: `services:
  jellyfin:
    image: docker.io/jellyfin/jellyfin:12.4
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
		MemoryMB: 800, MinMemoryMB: 2048, DiskMB: 2200, Version: "3.4.1", Homepage: "https://n8n.io",
		After:   "Open it and create the owner account.",
		Folders: map[string]int{"data": 1000},
		compose: `services:
  n8n:
    image: docker.io/n8nio/n8n:3.4.1
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:5678"]
    volumes: ["{{.Data}}/data:/home/node/.n8n"]
    environment:
      N8N_HOST: "{{.Domain}}"
      N8N_PROTOCOL: "https"
      WEBHOOK_URL: "https://{{.Domain}}/"
      GENERIC_TIMEZONE: "{{.TZ}}"
      TZ: "{{.TZ}}"
`,
	},
	"forgejo": {
		Name: "forgejo", Title: "Forgejo", Category: "Development",
		Purpose:  "Your own GitHub: Git repositories, issues, pull requests and CI for you or your team.",
		MemoryMB: 120, MinMemoryMB: 1024, DiskMB: 350, Version: "17.0.2", Homepage: "https://forgejo.org",
		After: "Open it and finish the installation page (the database is already chosen). The first account you register becomes the administrator. Push and pull over HTTPS.",
		compose: `services:
  forgejo:
    image: codeberg.org/forgejo/forgejo:17.0.2
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:3000"]
    volumes: ["{{.Data}}/data:/data"]
    environment:
      USER_UID: "1000"
      USER_GID: "1000"
      FORGEJO__database__DB_TYPE: "sqlite3"
      FORGEJO__server__ROOT_URL: "https://{{.Domain}}/"
      FORGEJO__server__DISABLE_SSH: "true"
      TZ: "{{.TZ}}"
`,
	},
	"nextcloud": {
		Name: "nextcloud", Title: "Nextcloud", Category: "Files and office",
		Purpose:  "Files, photos, calendar and contacts in sync across your devices, like Google Drive. Add OnlyOffice to edit documents in it.",
		MemoryMB: 400, MinMemoryMB: 1536, DiskMB: 2700, Version: "35.0.3", Homepage: "https://nextcloud.com",
		After:   "Give the site a free certificate, then sign in with the admin account below. Install the Nextcloud apps for your phone and computer to sync.",
		Login:   []string{"admin user", "admin password"},
		secrets: []string{"admin_password", "db_password", "db_root_password"},
		compose: `services:
  nextcloud:
    image: docker.io/library/nextcloud:35.0.3-apache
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
      OVERWRITEPROTOCOL: https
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
		MemoryMB: 600, MinMemoryMB: 2048, DiskMB: 3200, Version: "10.0.0", Homepage: "https://www.onlyoffice.com",
		After:   "Give the site a free certificate. Then in Nextcloud, install the ONLYOFFICE app and enter this site's address and the secret key below.",
		Login:   []string{"secret key"},
		secrets: []string{"jwt_secret"},
		compose: `services:
  onlyoffice:
    image: docker.io/onlyoffice/documentserver:10.0.0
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
		MemoryMB: 650, MinMemoryMB: 2048, DiskMB: 3800, Version: "3.5.1", Homepage: "https://docs.paperless-ngx.com",
		After:   "Give the site a free certificate, then sign in with the admin account below.",
		Login:   []string{"admin user", "admin password"},
		secrets: []string{"admin_password", "secret_key"},
		compose: `services:
  paperless:
    image: ghcr.io/paperless-ngx/paperless-ngx:3.5.1
    restart: unless-stopped
    ports: ["127.0.0.1:{{.Port}}:8000"]
    depends_on: [broker]
    volumes:
      - "{{.Data}}/data:/usr/src/paperless/data"
      - "{{.Data}}/media:/usr/src/paperless/media"
      - "{{.Data}}/consume:/usr/src/paperless/consume"
    environment:
      PAPERLESS_REDIS: redis://broker:6379
      PAPERLESS_URL: "https://{{.Domain}}"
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
		MemoryMB: 2500, MinMemoryMB: 4096, DiskMB: 4800, Version: "3.4.2", Homepage: "https://immich.app",
		After:   "Give the site a free certificate. Then open it: the first account you create is the administrator. Install the Immich app on your phone and enter this site's address.",
		secrets: []string{"db_password"},
		compose: `services:
  immich-server:
    image: ghcr.io/immich-app/immich-server:v3.4.2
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
    image: ghcr.io/immich-app/immich-machine-learning:v3.4.2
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
