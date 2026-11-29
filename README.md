# Project OWN

**Own your whole stack, in one line.**

Project OWN is a free, open-source, lightweight control panel for your own server. One command turns a fresh Debian or Ubuntu server, a cheap VPS or an old PC into a host for websites. After that, a step-by-step web panel walks you through the rest.

> **Status: early development (Phase 1).** It works end to end on a test server, but it hasn't had an outside security review and there's no release yet. Please don't run real sites on it yet.

## Mission

Help people host anything, as easily, efficiently and freely as possible.

## What it does today

- **One-line install** on a fresh server. A setup wizard in the browser creates the owner account and turns on two-factor sign-in. Then you pick a starting set of software, such as WordPress, Laravel, Static or Bare minimum.
- **Packages you choose**, each card showing its measured memory and disk use: OpenLiteSpeed, PHP 8.1 to 8.5, MariaDB, Valkey (cache) and restic (backups). Nothing gets installed unless you pick it.
- **Sites.** Each site gets:
  - its own Linux user and folder
  - its own PHP version, which runs as that user
  - a database if you want one
  - a free Let's Encrypt certificate that renews by itself

  A deleted site waits in a bin for 7 days.
- **Backups.** Encrypted, deduplicated snapshots of each site's files and databases, on a schedule or on demand. A restore takes a safety snapshot first, then checks the site still loads. If it doesn't, the site is put back automatically.
- **Firewall.** Everything is blocked except SSH, the panel and the ports your software needs. If a change locks you out, it undoes itself after 90 seconds.
- **People and access.** Owners, admins and members. A member can manage, deploy to or only view the sites you give them.
- **API.** Everything the panel does is available over a JSON API, with tokens that can be limited to chosen sites and set to expire.
- **Doctor.** A check-up of the server, with the fix for each problem: DNS, certificates, disk, memory, services, failed backups and missing two-factor sign-in.
- **Activity log.** Who did what and when, including refused attempts. Entries are only ever added, never changed.

## Not done yet

- Node.js, Python and other app runtimes, plus Docker apps
- SFTP accounts for site files
- Backups to other places (S3, Google Drive, SFTP, another PC)
- Moving sites in from cPanel
- An app catalogue (one-click WordPress and others)
- Email checking
- AI troubleshooting and an MCP server
- Nginx or Apache as alternatives to OpenLiteSpeed
- Signed releases

Later still: a desktop app for local development that can share a site over the LAN, Tailscale or a Cloudflare Tunnel, and publish it to a Project OWN server.

## Requirements

- A fresh install of Debian 12 or 13, or Ubuntu 22.04 or 24.04, on amd64 or arm64
- Root access (sudo)
- 1 GB of memory or more is the target. So far it's only been measured on a larger test machine; see below.

Tested so far on Debian 13 (in WSL). The other systems are supported by design but not yet tested.

## Install

Once the first release is published:

```sh
curl -fsSL https://projectown.dev/install | sudo bash
```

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
| `--version=VERSION` | Install a specific release |
| `--binary=PATH` | Use a binary you built yourself |
| `--force` | Install even if another web server or panel is found |

### Until there's a release: build from source

You need Go 1.26 or later.

```sh
git clone <this repository> own && cd own
go build -trimpath -ldflags "-s -w" -o own ./cmd/own
sudo bash install/install.sh --binary=./own
```

## On the server

```text
sudo own status        the panel's address and the server's health
sudo own setup-link    a new one-time setup link, if the first one expired
own version            the version
```

## The API

Make a token under **API tokens** in the panel, then send it as a header:

```sh
curl -H "Authorization: Bearer own_..." https://your-server:8443/api/sites
```

The main routes are:

| Area | Routes |
|---|---|
| Sites | `/api/sites` and `/api/sites/{id}` (list, add, change, delete), plus `/ssl`, `/backups`, `/restore` and `/backup-plan` under a site |
| Bin | `/api/bin` |
| Databases | `/api/databases` |
| People and tokens | `/api/users`, `/api/tokens` |
| Server | `/api/packages`, `/api/firewall`, `/api/doctor`, `/api/audit` |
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
        ├── apt, MariaDB, restic, nftables, Let's Encrypt
        └── site users, folders and certificates
```

- The panel and the helper are one Go binary with no outside services. The panel's state is a single JSON file in `/var/lib/own`.
- The panel never runs commands itself. It asks the helper, which only knows a fixed set of actions. The helper runs programs directly with separate arguments, never through a shell.
- OpenLiteSpeed's configuration is generated from the panel's state and tested before each reload. If anything fails, the previous files come back. OpenLiteSpeed's own admin console is turned off.
- Everything is plain Debian or Ubuntu with standard config files. Remove the panel and your sites keep running.

Read [SECURITY.md](SECURITY.md) for the security model and how to report a problem.

## Measured resource use

Measured on a fresh Debian 13 test server with the WordPress set installed and one site, by resident memory:

| Process | Memory |
|---|---|
| MariaDB | 136 MB |
| PHP, only while serving requests (it stops when idle) | 60 to 90 MB |
| Project OWN panel and helper together | 59 MB |
| OpenLiteSpeed | 56 MB |
| Valkey | 14 MB |

The panel's goal is 30 MB. It's at about twice that today, and slimming it down is on the list.

## Building and testing

```sh
go vet ./...
go test ./...
```

The unit tests cover:

- validation, password hashing, two-factor codes and tokens
- the state store and the activity log
- the web server config generator
- the panel's API and permissions, using a fake helper

Live tests on a real server cover:

- a fresh install, end to end
- sites, databases, backups and restores
- the firewall
- Let's Encrypt, against a local test CA

They're in [test/live](test/live). Read its README first: they change the server they run on.

## Principles

1. **Free forever, every feature.** No paid tier, no licence keys.
2. **Open source, and it stays open.** AGPL-3.0.
3. **Yours, not ours.** No account, no tracking, no phoning home.
4. **No lock-in.** Plain Debian or Ubuntu with standard config files.
5. **Built for cheap servers.** Small, and nothing runs that you didn't pick.
6. **Guided, not overwhelming.** One step at a time, in plain words.

## License

Project OWN is licensed under the [GNU Affero General Public License v3.0](LICENSE). If you run a changed version as a service for others, you must offer them its source.

It uses a few Go libraries under BSD licences; see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). The software it installs (OpenLiteSpeed, PHP, MariaDB, Valkey, restic) comes from those projects' own packages under their own licences. It isn't bundled.
