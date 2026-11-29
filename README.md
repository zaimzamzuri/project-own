# Project OWN · Open Web Node

[![CI](https://github.com/zaimzamzuri/project-own/actions/workflows/ci.yml/badge.svg)](https://github.com/zaimzamzuri/project-own/actions/workflows/ci.yml)

**Own your whole stack, in one line.**

**OWN stands for Open Web Node:** your own server, a node on the open web, run with free and open-source software that nobody can take away from you or put behind a paywall.

Project OWN is a free, open-source, lightweight control panel for your own server. One command turns a fresh Debian or Ubuntu server, a cheap VPS or an old PC into a host for websites. After that, a step-by-step web panel walks you through the rest.

> **Status: early beta.** It works end to end on test servers, but it hasn't had an outside security review. Try it on a spare machine before you trust it with real sites.

Website: https://zaimzamzuri.github.io/project-own

## Mission

Help people host anything, as easily, efficiently and freely as possible.

## What it does today

- **One-line install** on a fresh server. A setup wizard in the browser creates the owner account and turns on two-factor sign-in. Then you pick a starting set of software, such as WordPress, Laravel, Static or Bare minimum.
- **Packages you choose**, each card showing its measured memory and disk use: OpenLiteSpeed, PHP 8.1 to 8.5, MariaDB, Valkey (cache), restic (backups), fail2ban, Lynis, ClamAV, Tailscale, Cloudflare Tunnel and Docker. Nothing gets installed unless you pick it. On systems that don't package Valkey yet, Redis stands in for it.
- **Apps.** Popular open-source apps for a home lab, a family or a small team, in one click:

  | App | What it's for |
  |---|---|
  | Immich | Photo and video backup from your phone |
  | Nextcloud | Files, calendar and contacts |
  | OnlyOffice | Documents, spreadsheets and slides in the browser |
  | code-server | VS Code in the browser |
  | Vaultwarden | Passwords, with the Bitwarden apps |
  | Jellyfin | Your films, shows and music |
  | Forgejo | Git hosting |
  | n8n | Workflow automation |
  | Paperless-ngx | A searchable archive of scanned papers |
  | Uptime Kuma | Alerts when a site or service goes down |
  | Minecraft: Java Edition | A game server for PCs and Macs: Paper (with plugins), Vanilla or Fabric (mods) |
  | Minecraft: Bedrock Edition | A game server for phones, tablets, Windows and consoles |

  - Each app gets its own address with a certificate, like any site.
  - Apps run in Docker, at pinned versions, and listen only inside the server (game servers publish their one game port).
  - Generated passwords are shown once and kept only in a root-only file.
  - Each card says how much memory and disk the app needs. The panel warns when the server has too little memory, and won't fill the disk.
  - **Update** moves an app to a newer version from the catalogue, keeping its data and passwords.
  - Removing an app frees the disk its program took, and keeps its data unless you ask otherwise.
  - **Backups**, like a site's: on a schedule, copied offsite, and in the recovery kit. An app stops for the moment of its backup so its databases are copied at rest; a Minecraft Java server keeps running with its saving paused. They're off at first for web apps (some hold a lot, such as a photo library) and daily for game servers. Caches and media kept elsewhere are left out, and the app says which.
  - **Game servers** have no site: players connect to the server's address and the game's port, which the firewall opens while the server exists. You pick the game mode, difficulty, memory and who may join (only invited players, by default), and a console in the panel takes commands such as `whitelist add` and `op`.
- **Node.js and Python apps.** Express, Next.js, Django, Flask, FastAPI and the like:
  - Each runs as its site's own Linux user, as a hardened service that can only write to its own folder, and restarts by itself if it stops.
  - Deploy from Git as usual: build commands such as `npm ci` or `pip install` run as the site's user (Python sites get their own environment), and the app restarts on the new code. If it won't start, the site goes back to the release that worked.
  - Settings (environment variables) are kept in a root-only file, and the app's log is one click away.
  - Node.js 22 comes from NodeSource's repository, with its key pinned.
- **Your own app.** A site can also forward to any program you run yourself on a local port, WebSockets included.
- **Sites.** Each site gets:
  - its own Linux user and folder
  - its own PHP version, which runs as that user
  - a database if you want one
  - a free Let's Encrypt certificate that renews by itself

  A deleted site waits in a bin for 7 days.
- **Deploy from Git.** Connect a site to GitHub, GitLab, Gitea or any Git server:
  - Each deploy is a fresh copy in its own release folder.
  - Build commands (such as `composer install` or `npm run build`) run as the site's own user.
  - The site switches to the new release in one step, and the last five releases are kept for one-click rollback.
  - Files that must survive deploys, such as `.env` or uploads, live in a shared folder.
  - Deploy by hand, on every push (signed webhooks), or from CI with an API token.
- **SFTP.** Upload a site's files with FileZilla, WinSCP or any SFTP app. Each site has its own sign-in, by password or SSH key, with files only and no shell.
- **Backups.** Encrypted, deduplicated snapshots of each site's files and databases, on a schedule or on demand. A restore takes a safety snapshot first, then checks the site still loads. If it doesn't, the site is put back automatically.
  - **Offsite copies** go to S3-compatible storage (AWS, Backblaze B2, Cloudflare R2, Wasabi, MinIO) or to another server, NAS or PC over SFTP, right after each backup. They're encrypted before they leave.
  - **The recovery kit** is a file with each site's backup key, for the owner to keep somewhere safe. If the server is lost, a new one connects to the same offsite place, takes the kit, and **brings the sites back**: files, databases, and database users with the same passwords.
- **Remote access,** for servers at home or in an office, with no port forwarding:
  - **Tailscale** joins the server to your own devices. The panel shows its private address with a QR code for your phone, and can hide the panel from the internet altogether.
  - **Cloudflare Tunnel** puts sites online through your own domain without opening any ports.
  - **Share links** give a site a temporary public address with a QR code, with no account needed. They stop after 24 hours.
- **Firewall.** Everything is blocked except SSH, the panel and the ports your software needs. If a change locks you out, it undoes itself after 90 seconds. It works alongside the firewall rules some cloud images ship (Oracle Cloud's, for one), and says where to open ports in your cloud provider's own firewall.
- **Security tools,** each optional:
  - **fail2ban** bans addresses that keep guessing passwords on SSH, this panel's sign-in or WordPress login pages. The server itself and your own Tailscale devices are never banned.
  - **A security check-up** with Lynis: a score out of 100, warnings and suggestions, each linked to an explanation.
  - **A malware scan** with ClamAV, for servers with 2 GB or more: it reads every site's files and lists anything that looks like malware, such as a PHP web shell. Its virus definitions update by themselves.
  - The check-up and the scan can run every week at night. Doctor and the Dashboard show what they find.
- **Email** (optional) for your sites' domains, with Postfix, Dovecot and OpenDKIM from the system's own packages:
  - Mailboxes with size limits, and forwards to addresses here or anywhere. Read and send with any mail app (IMAP on 993, sending on 465 or 587), with the site's own certificate.
  - Mail is signed with DKIM, and the Email page lists the DNS records each domain needs (MX, SPF, DKIM, DMARC) and checks them. Doctor warns when they're missing.
  - Only signed-in people can send elsewhere, and only as their own addresses (or forwards that come to them). fail2ban bans addresses that guess mail passwords.
  - A site's email is in its backups, and can be restored on its own. Restoring the site never touches its mail.
- **Moving in from cPanel.** Upload a cPanel account backup and choose what to bring over. Each domain becomes a site with its files (keeping its PHP version where Project OWN offers it), and each database comes over with its users and their passwords, so WordPress and similar apps keep working without changing their settings. Email accounts aren't brought over yet; the import says how many there are.
- **AI assistants (MCP).** Connect Claude, or any AI assistant that speaks the Model Context Protocol, to look after the server with you: "why is my site showing error 500?" It reads the site's logs, runs Doctor and explains the fix. It has the access of what connects it, and every change it makes is in the activity log, marked "via MCP":
  - Through SSH, `own mcp` lets it look at everything but change nothing, unless you add `--allow-changes`. Over HTTPS, it uses an API token, and a token can be read-only.
  - It can take backups, deploy, roll back, restart apps and get certificates (each with your approval in the assistant), but never delete anything or restore a backup: those stay with people, in the panel.
  - Project OWN sends nothing to any AI company itself. You choose the assistant, and what it sees goes only to that assistant.
- **Logs.** Each site's PHP errors, web server errors and visits, on its page and for assistants. PHP's errors go to the system journal, kept apart per site.
- **People and access.** Owners, admins and members. A member can manage, deploy to or only view the sites you give them.
- **API.** Everything the panel does is available over a JSON API, with tokens that can be limited to chosen sites and set to expire.
- **Doctor.** A check-up of the server, with the fix for each problem: DNS, certificates, disk, memory, services, the tunnel, other firewalls, failed backups, available updates and missing two-factor sign-in. An email check says whether the server can send email that arrives: port 25, reverse DNS and spam blocklists.
- **Updates.** Update Project OWN from the panel, or with `sudo own update`. Each download is checked against the release's SHA-256 list, the previous program is kept, and nobody is signed out. GitHub is only asked when someone clicks "Check for updates", or daily if the owner turns that on.
- **Activity log.** Who did what and when, including refused attempts. Entries are only ever added, never changed.

## Not done yet

- More runtimes (Go, Ruby, Java), and choosing a Node.js version per site
- More offsite places (Google Drive, OneDrive)
- One-click WordPress
- More game servers (such as Valheim and Terraria)
- For email: a spam filter, webmail, and bringing mailboxes over from cPanel
- Nginx or Apache as alternatives to OpenLiteSpeed
- Signed releases

Later still: a desktop app for local development that can share a site over the LAN, Tailscale or a Cloudflare Tunnel, and publish it to a Project OWN server.

## Requirements

- A fresh install of Debian 12 or 13, or Ubuntu 22.04 or 24.04, on amd64 or arm64
- Root access (sudo)
- 1 GB of memory or more

Apps need more, from a 512 MB server for Vaultwarden to 4 GB for Immich, and 0.4 to 5 GB of disk each.

**Tested so far:** fresh installs of Debian 12, Debian 13, Ubuntu 22.04 and Ubuntu 24.04 (amd64, in WSL), with every live test passing on each. All ten apps were installed, reached through their sites and removed on Ubuntu 24.04.

Debian 13 was also tested in a machine limited to 1 GB of memory, plus 1 GB of swap as the installer adds on small servers. Every live test passed, nothing ran out of memory, and with the WordPress set and a site installed, 345 MB was still free.

**Not tested yet:**

- **arm64 hardware.** The arm64 program is built and its unit tests pass under emulation on every change, but it hasn't been run on a real arm64 server.
- **A real 1 GB VPS.** The 1 GB test above was a limited WSL machine, not a cloud server.
- **Tailscale and Cloudflare Tunnel with real accounts.** They're tested up to signing in: installing, the sign-in link, saving the tunnel token safely. Share links are tested for real; they need no account.

## Install

```sh
curl -fsSL https://zaimzamzuri.github.io/project-own/install | sudo bash
```

No curl on a minimal system? Run `apt install curl` first. If there's no sudo either, run the same line as root without `sudo`.

The installer:

1. checks the server
2. installs only what the panel itself needs
3. starts the panel
4. prints a one-time link

Open the link in your browser to finish setting up. It's safe to run the installer again; it picks up where it stopped, or upgrades.

| Option | What it does |
|---|---|
| `--minimal` | Skip swap and automatic security updates (bare minimum) |
| `--port=PORT` | Panel port (default 8443) |
| `--version=VERSION` | Install a specific release, for example `v0.1.0` |
| `--binary=PATH` | Use a binary you built yourself |
| `--force` | Install even if another web server or panel is found |
| `--download-only=DIR` | Only download and check the program, for a server without internet access; then install there with `--binary` |

Pass options after `bash -s --`, for example `curl -fsSL https://zaimzamzuri.github.io/project-own/install | sudo bash -s -- --minimal`.

The installer downloads the program from this repository's [releases](https://github.com/zaimzamzuri/project-own/releases) and checks it against the release's SHA-256 list before installing it.

### Build from source

You need Go 1.26 or later.

```sh
git clone https://github.com/zaimzamzuri/project-own.git && cd project-own
go build -trimpath -ldflags "-s -w" -o own ./cmd/own
sudo bash install/install.sh --binary=./own
```

## On the server

```text
sudo own status        the panel's address and the server's health
sudo own setup-link    a new one-time setup link, if the first one expired
sudo own update        update to the latest release (or: sudo own update v0.2.0)
sudo own mcp           the MCP server for an AI assistant, over SSH (see below)
own version            the version
```

## AI assistants

Through SSH, with a key, for Claude Code:

```sh
claude mcp add my-server -- ssh -T root@my-server own mcp
```

For Claude Desktop and other assistants, in their MCP settings:

```json
{ "mcpServers": { "my-server": { "command": "ssh", "args": ["-T", "root@my-server", "own", "mcp"] } } }
```

Add `--allow-changes` at the end to let the assistant change things, or `--token-file FILE` to give it only an API token's access. Assistants that connect to an address use `https://my-server:8443/api/mcp` with a token instead. The panel's **API tokens** page shows these with your server's address filled in.

Ask it things like "my shop site shows a blank page, why?", or pick one of its ready-made prompts: **Troubleshoot a site** and **Server check-up**.

## The API

Make a token under **API tokens** in the panel (read-only, if it only needs to look), then send it as a header:

```sh
curl -H "Authorization: Bearer own_..." https://your-server:8443/api/sites
```

The main routes are:

| Area | Routes |
|---|---|
| Sites | `/api/sites` and `/api/sites/{id}` (list, add, change, delete), plus `/ssl`, `/backups`, `/restore`, `/backup-plan`, `/deploy`, `/sftp`, `/share` and `/app` under a site |
| Logs | `GET /api/sites/{id}/logs?log=error` (or `php`, `access`, `app`) and `&lines=` up to 1000 |
| MCP | `POST /api/mcp`: the MCP server, for AI assistants (one JSON-RPC message per request) |
| Node.js and Python apps | `GET`/`PUT /api/sites/{id}/app` (status, start command), `POST /api/sites/{id}/app/restart` and `/stop`, `GET /api/sites/{id}/app/logs`, `GET`/`PUT /api/sites/{id}/app/env` (settings) |
| Deploys | `POST /api/sites/{id}/deploy` deploys (a deploy-level token is enough, for CI); `/deploy/rollback`; webhooks arrive at `/api/hooks/deploy/{id}` |
| Apps | `GET /api/apps` lists the catalogue and what's installed; `POST /api/apps` installs; `POST /api/apps/{id}/update` updates to the catalogue's version; `POST /api/apps/{id}/command` sends a command to a game server's console; `/api/apps/{id}/backups`, `/restore` and `/backup-plan` for its backups; `DELETE /api/apps/{id}` removes (add `?deleteData=1` to delete its data too); `/api/apps/{id}/logs` |
| Backups | `/api/sites/{id}/backups` for one site; `GET`/`PUT`/`DELETE /api/backups/offsite` for offsite copies, `POST /api/backups/offsite/copy` to copy now; `GET /api/backups/kit` (owners only) for the recovery kit; `POST /api/backups/recover` brings sites back from a kit |
| Import | `POST /api/import/cpanel` uploads an account backup (the file as the request body); `POST /api/import/cpanel/{id}/inspect` looks inside it; `POST /api/import/cpanel/{id}/run` imports the chosen domains and databases; `DELETE /api/import/cpanel/{id}` throws it away |
| Bin | `/api/bin` |
| Databases | `/api/databases` |
| Email | `GET /api/mail` (domains, mailboxes, forwards, DNS records); `POST /api/mail/domains` turns email on for a site, `DELETE /api/mail/domains/{domain}` off (`?deleteMail=1` deletes its mail too); `GET /api/mail/domains/{domain}/dns` checks its DNS; `/api/mail/mailboxes` and `/api/mail/mailboxes/{address}` (add, new password, size limit, delete); `/api/mail/aliases`; `GET /api/mail/log?domain=` |
| People and tokens | `/api/users`, `/api/tokens` |
| Server | `/api/packages`, `/api/firewall`, `/api/remote`, `/api/doctor`, `/api/update`, `/api/audit` |
| Security | `GET /api/security`; `POST /api/security/audit` runs the check-up and `POST /api/security/scan` the malware scan (each returns a job); `PUT /api/security/settings` turns weekly checks on or off; `POST /api/security/unban` |
| Jobs | `/api/jobs/{id}`: long tasks return a job id to follow here |

A token never has more access than the person who made it.

## How it works

```text
browser / API client
        │  HTTPS :8443
        ▼
  own panel   (user "own", no privileges, hardened systemd unit)
        │  Unix socket /run/own/helper.sock (checked with SO_PEERCRED)
        ▼
  own helper  (root, a fixed list of actions, every argument validated)
        │
        ├── OpenLiteSpeed config, generated in full and checked before reload
        ├── apt, MariaDB, restic and rclone, nftables, Let's Encrypt
        ├── Tailscale and Cloudflare Tunnel
        ├── Docker Compose, for apps from the catalogue (on 127.0.0.1 only)
        └── site users, folders and certificates
```

- The panel and the helper are one Go binary with no outside services. The panel's state is a single JSON file in `/var/lib/own`.
- The panel never runs commands itself. It asks the helper, which only knows a fixed set of actions. The helper runs programs directly with separate arguments, never through a shell.
- OpenLiteSpeed's configuration is generated from the panel's state and tested before each reload. If anything fails, the previous files come back. OpenLiteSpeed's own admin console is turned off.
- Everything is plain Debian or Ubuntu with standard config files. Remove the panel and your sites keep running.

Read [SECURITY.md](SECURITY.md) for the security model and how to report a problem.

## Measured resource use

Measured on fresh test servers with the WordPress set installed and one site, by resident memory. The ranges cover Debian 12 and 13 and Ubuntu 22.04 and 24.04.

| Process | Memory |
|---|---|
| MariaDB (it sizes itself to the server's memory) | 117 to 136 MB |
| PHP, only while serving requests (it stops when idle) | 60 to 96 MB |
| OpenLiteSpeed | 55 to 56 MB |
| Project OWN panel and helper together | 37 MB, or 27 MB counting their shared program code once |
| Valkey, or Redis where it stands in | 12 to 14 MB |
| Tailscale, if you install it | 43 MB |
| Cloudflare Tunnel, only while a tunnel or share link is on | 42 MB |
| Email (Postfix, Dovecot and OpenDKIM), if you install it | 38 MB idle, more while mail is moving |
| Docker, once you add an app (dockerd and containerd) | 145 MB, plus about 15 MB per running app |

The panel's goal is 30 MB.

Apps, measured about a minute after their first start, with nothing in them yet (they use more while busy):

| App | Memory | Disk for its program |
|---|---|---|
| Vaultwarden | 9 MB | 0.4 GB |
| code-server | 106 MB | 1.6 GB |
| Forgejo | 111 MB | 0.3 GB |
| Uptime Kuma | 122 MB | 2.5 GB |
| Jellyfin | 168 MB | 2.5 GB |
| Nextcloud, with its database | 370 MB | 2.6 GB |
| OnlyOffice | 455 MB | 3.1 GB |
| Paperless-ngx, with its cache | 598 MB | 3.7 GB |
| n8n | 795 MB | 2.2 GB |
| Immich, with its database and machine learning | 2.4 GB | 4.7 GB |

## Building and testing

```sh
go vet ./...
go test ./...
```

The unit tests cover:

- validation, password hashing, two-factor codes and tokens
- the state store, sessions and the activity log
- the web server and firewall config generators
- the panel's API and permissions, using a fake helper

Every push and pull request runs them on GitHub, along with a build for amd64 and arm64, the unit tests on arm64 under emulation, shellcheck on the installer and a syntax check of the panel's script.

Live tests on a real server cover:

- a fresh install, end to end
- sites, databases, backups and restores
- the firewall
- Let's Encrypt, against a local test CA
- Tailscale, Cloudflare Tunnel and share links

They're in [test/live](test/live). Read its README first: they change the server they run on.

## Releases

Pushing a tag such as `v0.1.0` runs the [release workflow](.github/workflows/release.yml). It tests, builds the program for amd64 and arm64, publishes it with a SHA-256 list and the installer, then updates the website so the install line serves the new version.

## Contributing

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first. Every commit needs a sign-off under the [Developer Certificate of Origin](DCO) (`git commit -s`). There's no contributor licence agreement.

## Principles

1. **Free forever, every feature.** No paid tier, no licence keys.
2. **Open source, and it stays open.** AGPL-3.0.
3. **Yours, not ours.** No account, no tracking, no phoning home.
4. **No lock-in.** Plain Debian or Ubuntu with standard config files.
5. **Built for cheap servers.** Small, and nothing runs that you didn't pick.
6. **Guided, not overwhelming.** One step at a time, in plain words.

## License

Project OWN is licensed under the [GNU Affero General Public License v3.0](LICENSE). If you run a changed version as a service for others, you must offer them its source.

It uses a few Go libraries under BSD licences; see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). The software it installs (OpenLiteSpeed, PHP, MariaDB, Valkey or Redis, restic, Tailscale, cloudflared) comes from those projects' own packages under their own licences. It isn't bundled.
