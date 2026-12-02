# Security review brief

For independent reviewers of Project OWN (Open Web Node). Read this first, then [SECURITY.md](SECURITY.md), which describes each protection in turn. Project OWN hasn't had an outside review yet; this brief says what it is, what must hold, and where to start.

## What it is

A control panel for one Linux server: sites, databases, email, Docker apps, backups and the firewall, managed from a web page. It's one Go program (`own`) and a shell installer, for Debian 12 and 13 and Ubuntu 22.04, 24.04 and 26.04, on amd64 and arm64. Licensed AGPL-3.0.

| Part | Size |
| --- | --- |
| Go code | about 31,000 non-blank lines, plus 6,300 lines of unit tests |
| Web interface (`internal/web/static/app.js`, no outside libraries) | about 3,000 lines |
| Installer (`install/install.sh`) | 374 lines |
| Panel API | 169 routes; 11 work without signing in |
| Root helper | 110 actions |

## How it's put together

- **The panel** (`own panel`, the `own-panel` service) runs as the unprivileged user `own`, in a hardened systemd unit (no capabilities, read-only system, private /tmp, limited system calls). It serves the web interface and the JSON API on port 8443, and keeps its state in `/var/lib/own`.
- **The helper** (`own helper`, the `own-helper` service) is the only part that runs as root. It listens on `/run/own/helper.sock` (mode 0660, group `own`), checks the caller with `SO_PEERCRED`, and does one of 110 named actions. Each action decodes its arguments into a struct and checks every field against strict patterns; commands run without a shell, output capped. Secrets it keeps (backup keys, S3 keys, tunnel tokens) are in root-only files under `/etc/own`.
- **The command line** (`own update`, `own reset-password`, `own status`, `own mcp`) talks to the panel over `/run/own/panel.sock`, which anyone may connect to but only root is let through, checked on each connection.
- **Sites** each get a Linux user (`own_<id>`), a folder under `/srv/own/sites`, PHP as that user, and a systemd slice where their limits apply. Catalogue apps run in Docker, published on 127.0.0.1 only, behind their site.
- **Updates** come from this project's GitHub releases. The SHA-256 list is signed with an Ed25519 key whose public half is built into the installer and the program.

## What must hold

| Who or what | Can reach | Must never reach |
| --- | --- | --- |
| Anyone on the internet | The sites; the panel's open routes: setup, sign-in, password reset, deploy webhooks, health | The panel's API, a site they weren't given, the server |
| A signed-in member | The sites they're given, at their level (manage, deploy or view) | Other sites (which answer "not found"), server-wide settings, root |
| An admin | Every site and the server's settings | What only owners do: install updates, set up offsite copies, download the recovery kit, bring sites back from it, import from cPanel, switch the web server |
| An API token | Its maker's access, cut down to its sites, its expiry, read-only if set | More than the person who made it |
| A site's own code (a hacked WordPress, a build command) | Its own folder, its own database, its own slice | Another site's files, database, logs or processes; the panel; root |
| The panel process (user `own`) | The helper's 110 actions, with checked arguments | Any root action outside that list, or with arguments the checks should refuse |
| Data from outside: an imported cPanel backup, a Git repository, a compose file, a recovery kit, an offsite store | Unpacked, parsed or run inside its own place, by an unprivileged user where possible | Files outside its place; root |
| The network between the server and GitHub | Nothing | A release not signed with the release key |

## Where to start

| Priority | Part | Code | What to look for |
| --- | --- | --- | --- |
| 1 | Root helper: socket, caller check, actions | `internal/helper`, `internal/sysx`, `internal/validate` | An argument check that lets a value through, a path that follows a link, a command built from input, anything the `own` user can turn into root |
| 2 | Panel sign-in and access | `internal/panel` (`auth.go`, `perms.go`, `http.go`, sessions, tokens, reset and setup links), `internal/auth` | Getting past two-factor, sessions or CSRF; a member or token reaching what it wasn't given; the 11 open routes |
| 3 | Updates and install | `internal/helper/update.go`, `rollback.go`, `install/install.sh` | The signature and checksum checks, a downgrade to an unsigned release, the watcher that undoes a bad update |
| 4 | Sites kept apart | `internal/ols`, helper `limits.go`, `applimits.go`, `sftp.go`, `runtime.go` | One site reaching another's files, logs, database or processes; escaping its slice |
| 5 | Input from outside | helper `cpanelimport.go`, `deploy.go`, `recover.go`; `internal/apps/custom.go`; panel `deploy.go` (webhooks), `mirror.go` | Archive paths and links, Git options, compose files that ask for too much, a kit or backup that writes outside its place |
| 6 | Secrets | helper `backup.go`, `offsite.go`, `s3lock.go`; panel `offsite.go` | Backup keys, S3 and SFTP credentials, tokens: where they're stored, logged or passed on a command line |
| 7 | The web interface | `internal/web/static/app.js` | Cross-site scripting despite the Content-Security-Policy and `textContent` everywhere |

Out of scope: the software Project OWN installs (OpenLiteSpeed, Nginx, Apache, PHP, MariaDB, PostgreSQL, Postfix, Dovecot, Rspamd, Docker, restic, rclone) and the catalogue apps themselves. What Project OWN writes into their settings is in scope.

## A server to test on

Use a throwaway VM: the installer takes over the web server, the firewall and SSH's settings.

```
curl -fsSL https://zaimzamzuri.github.io/project-own/install | sudo bash
```

Or from source, with Go 1.26 or newer:

```
go build -trimpath -ldflags "-s -w" -o own ./cmd/own
sudo bash install/install.sh --binary=./own
```

The installer prints a one-time setup link; it makes the first owner (password and two-factor). Then:

- `sudo own helper-run` lists the helper's actions, and `sudo own helper-run ACTION '{"arg":"value"}'` calls one directly, as root, without the panel: the quickest way to try the helper's argument checks.
- `go test ./...` runs the unit tests.
- [test/live](test/live) has 47 scripts that test a real install as root (read its README first: they change the server). Among them: `test-sites.sh` (two sites kept apart), `test-db.sh` (injection, weak passwords, system databases), `test-sftp.sh` (no shell, no tunnels, no other sites), `test-deploy.sh` (forged webhooks), `test-custom.sh` (compose files that ask for too much), `test-cpanel.sh` (hostile backups), `test-security.sh` (fail2ban against an outside address), `test-mcp.sh` (read-only tokens), `test-limits.sh` and `test-applimits.sh`, `test-rollback.sh`, `test-update.sh` and `test-upgrade.sh`.

Every push runs the unit tests (with the race detector on amd64, emulated on arm64), ShellCheck, and the installer plus 24 live suites as root on real arm64 machines (`.github/workflows`).

## Known limits

The [Known limits](SECURITY.md#known-limits) in SECURITY.md stand, plus these accepted risks:

- Docker runs as root; containers keep apps apart less strictly than separate machines.
- The panel's certificate is self-signed until panel certificates from Let's Encrypt arrive.
- SFTP offsite copies trust the destination's host key the first time they connect.
- An offsite copy mirrors deletions unless the storage provider keeps versions or locks objects.
- Members see the server's host name, system version and overall memory and disk use.

## Reporting what you find

Use **Report a vulnerability** on this repository's Security tab (GitHub private vulnerability reporting). Each fix ships in a release with a security advisory and a CVE when it has one; findings are published after the fix, with credit if you want it.
