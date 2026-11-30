# Live tests

These scripts test Project OWN on a real server. They install packages, rewrite the web server's configuration, create and delete Linux users, databases and firewall rules. **Only run them as root on a throwaway Debian or Ubuntu machine**, such as a fresh VM or WSL distro, never on a server you care about.

| Script | What it tests | Needs |
|---|---|---|
| `e2e.sh` | The whole browser flow over the API: setup link, owner, two-factor, WordPress preset, firewall, a site with its database, PHP as the site user, PHP switching, package guards, a backup, Doctor. Prints measured memory at the end. | A fresh install (`install/install.sh`) that hasn't been set up yet, plus `jq`. It installs `oathtool` itself. |
| `test-sites.sh` | Web server takeover, two sites, isolation between them, rollback of a bad config. | `own` installed. It calls the helper directly with `own helper-run`. |
| `test-db.sh` | MariaDB: listening only inside the server, creating a database, its user seeing only that database, refusing duplicates, injection and weak passwords, protecting system databases, dropping. | `own` installed. It installs MariaDB if needed. |
| `test-backup.sh` | Backups (full, then changes only), retention, and restore with its safety snapshot and undo. | `test-sites.sh` run first, and MariaDB installed. |
| `ssl-test.sh` | Getting a certificate through ACME, against Pebble (Let's Encrypt's test server) running locally. | Go, to install Pebble. |
| `test-remote.sh` | Remote access: installing Tailscale and Cloudflare Tunnel from their pinned repositories, the Tailscale sign-in link and its checks, saving a tunnel token safely (root-only file, never logged), and a real share link that serves the site from the internet for about a minute, then stops. | Run right after `e2e.sh` on the same server. Internet access. |
| `test-security.sh` | fail2ban: installing it, banning an outside address (a network namespace at 10.250.0.2) that guesses the panel's password or a WordPress login, and unbanning it from the panel. | Run after `e2e.sh`. |
| `test-sftp.sh` | SFTP: turning it on, signing in with a key and a password, uploading a file the site serves, and the limits (no shell, no tunnels, no other sites). | Run after `e2e.sh`. Skips itself on a machine without an SSH server. |
| `test-deploy.sh` | Git deploys: a public repository over HTTPS, builds as the site's user, shared files, rollback, a failing build, signed and forged webhooks, and a private repository over SSH with the deploy key. | Run after `e2e.sh`. Internet access (it clones from GitHub). |
| `test-update.sh` | Updating from the panel: check for updates, install a release from GitHub, stay signed in. | Run last: it installs a published release over your build. |
| `test-apps.sh` | The app catalogue: Docker from its pinned repository, apps behind their own sites, listening only inside the server, WebSockets, removing with and without data. | Run after `e2e.sh`. Internet access; a few minutes to download images. |
| `test-relay.sh` | The Riftline relay app: no licence to accept, its UDP port opened and closed, its relay code (shown again the same), locked down in Docker, and a client speaking Riftline's protocol: wrong keys, private addresses and low ports refused, a real STUN request to Google carried there and back, a stranger kept out of a session, a ping through it. | Run after `e2e.sh`. Internet access. |
| `test-lgsm.sh` | A LinuxGSM game server (Luanti): installed from the universal game server app, its ports read from LinuxGSM and opened (and closed when removed), its console, one of each game. | Run after `e2e.sh`. Internet access, about 2 GB of disk. |
| `test-custom.sh` | Your own Docker apps and the community catalogue: a community app and your own compose file served through their sites on 127.0.0.1 only, and compose files that ask for too much refused with nothing left behind. | Run after `e2e.sh`. Internet access. |
| `test-ruby.sh` | Ruby apps: Ruby 3.4 built from ruby-lang.org's source (checked, compiled as nobody, only root can change it), gems installed into the site's own folder as its user with Puma's native part compiled, a Rack app served in production with its own secret key; then a site on the server's own Ruby package. | Run after `e2e.sh`. Internet access; building Ruby takes 5 to 15 minutes. |
| `test-workers.sh` | Runtime versions and workers: a Bun worker with no website that keeps running, a Node.js 22 site switched to 24, a Python 3.13 site in its own environment. | Run after `e2e.sh`. Internet access. |
| `test-phpapps.sh` | One-click PHP apps: WordPress (and its admin password), Joomla, MediaWiki and Nextcloud installed for real, Drupal and Matomo ready to finish, no password in the process list while they install. | Run after `e2e.sh` (PHP 8.4 and MariaDB). Internet access. |
| `test-otherfw.sh` | Taking over from another firewall's catch-all rule (as on Oracle Cloud's Ubuntu): removed at once, put back by the 90-second undo, kept on disk after a confirm, with a backup. | Run after `e2e.sh` on a server whose `/etc/iptables/rules.v4` ends in a catch-all reject. Takes about two minutes. |
| `test-fw.sh` | One firewall step at a time (`open`, `close80`, `timer`, `revert`, `confirm`, …). Run the steps from inside the server and check from another machine that ports really open and close. | `own` installed. |

Each script prints `PASS` or `FAIL` for each check, and a count at the end.

`test-sites.sh` and the scripts after it change the web server config behind the panel's back. Use a separate machine from the one `e2e.sh` runs on, or reinstall between them.
