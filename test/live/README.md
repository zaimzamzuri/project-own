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
| `test-otherfw.sh` | Taking over from another firewall's catch-all rule (as on Oracle Cloud's Ubuntu): removed at once, put back by the 90-second undo, kept on disk after a confirm, with a backup. | Run after `e2e.sh` on a server whose `/etc/iptables/rules.v4` ends in a catch-all reject. Takes about two minutes. |
| `test-fw.sh` | One firewall step at a time (`open`, `close80`, `timer`, `revert`, `confirm`, …). Run the steps from inside the server and check from another machine that ports really open and close. | `own` installed. |

Each script prints `PASS` or `FAIL` for each check, and a count at the end.

`test-sites.sh` and the scripts after it change the web server config behind the panel's back. Use a separate machine from the one `e2e.sh` runs on, or reinstall between them.
