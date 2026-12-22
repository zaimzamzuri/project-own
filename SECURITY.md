# Security

Project OWN runs as root-adjacent software on servers that face the internet, so security problems matter more than any other bug.

## Reporting a problem

Please report security problems privately, using **Report a vulnerability** on this repository's **Security** tab (GitHub private vulnerability reporting). Please don't open a public issue for them.

Include what you found, how to reproduce it, and what an attacker could do with it. You'll get a reply within a week, and credit in the release notes if you'd like it.

## Fixed problems

Each security problem fixed is described in the release notes and published as a [security advisory](https://github.com/zaimzamzuri/project-own/security/advisories), with what was affected, what to update to and what to check, and a CVE number when it has one.

## Supported versions

Until 1.0, only the latest release gets security fixes. Update from the panel's Dashboard or with `sudo own update`.

## How Project OWN is built to be safe

**Two processes, least privilege**

- The web panel runs as its own unprivileged user (`own`), in a heavily restricted systemd unit: no capabilities, read-only system, private /tmp, limited system calls, 300 MB memory cap.
- Only the helper runs as root. It listens on a Unix socket readable only by root and the `own` group, and it checks the caller's identity with `SO_PEERCRED`.
- The helper knows a fixed list of actions. Every argument is checked against strict patterns: domains, user names, database names, PHP versions, ports.
- Commands always run as a program with separate arguments, never through a shell. Their output is capped.

**Sign-in**

- Passwords are stored with Argon2id, and must be at least 12 characters.
- Two-factor sign-in (TOTP) is required for owners and admins.
- Repeated wrong passwords or setup codes are slowed down.
- Sessions use `HttpOnly`, `SameSite=Strict` cookies, expire after 2 hours idle or 24 hours in total, and every change also needs a CSRF token.
- Sessions survive a panel restart. The file that keeps them holds only SHA-256 hashes of the cookies, so reading it doesn't let anyone sign in. Signing out, changing a password or removing a person ends their sessions at once, on disk too.
- The first owner is created through a one-time setup link. It only works for 24 hours, and the file holding it is readable only by the panel.

**Access control**

- Roles are owner, admin and member. Members only see the sites they're given, at the level they're given (manage, deploy or view).
- A site a person can't see answers "not found", so its existence isn't revealed.
- API tokens are stored only as SHA-256 hashes. They can be limited to chosen sites, given an expiry date, and made read-only (only `GET` requests, except checks that change nothing), and a token never has more access than the person who made it.
- Every change is written to an append-only activity log, including refused attempts.

**The browser side**

- The panel sends a strict Content-Security-Policy (`default-src 'self'`, no inline scripts or styles), plus `X-Frame-Options: DENY`, `nosniff` and a strict referrer policy.
- The interface uses no outside libraries. It puts all text on the page with `textContent`, never `innerHTML`.

**Sites are kept apart**

- Each site has its own Linux user. Its PHP runs as that user, limited to the site's folder by `open_basedir`, with its own temporary folder.
- Each database has its own user, which can only reach that database and only from the server itself. MariaDB listens on 127.0.0.1 only.
- PHP's errors go to the system journal, which records the Linux user that sent each line itself, so a site's PHP log shows only that site's lines and no site can write into another's.
- A site's logs are read by the root helper without following links: a site can't swap its logs folder for a link to read files elsewhere through the panel. Logs need manage access to the site.

**Deploys from Git**

- Code is fetched, and build commands run, as the site's own Linux user, never as root, with a clean environment and a time limit.
- Repository addresses, branch names and folder names are checked strictly. Addresses can't carry passwords or git options.
- The `.git` folder is removed from each release, so a site never serves its history.
- Each site has its own read-only deploy key.
- Webhooks are accepted only when signed with the site's secret: an HMAC-SHA256 signature (GitHub, Gitea, Forgejo) or GitLab's token. Refused webhooks go into the activity log.
- Only a push to the connected branch deploys.

**SFTP**

- SFTP signs in as the site's own user, with files only: no shell, no port forwarding, no tunnels. It reaches what that site's PHP already can, and other sites stay closed off by folder permissions.
- Passwords are made by the panel, shown once, and set through standard input, never on a command line.
- SSH keys are checked strictly: one plain public key per line, with no options such as `command=`.
- SSH's own settings check (`sshd -t`) must pass before SSH is reloaded, so a bad change can't lock anyone out.

**Updates**

- Updates come only from this project's GitHub releases. Each release's SHA-256 list is signed with Project OWN's release key (Ed25519), and both the installer and the program check that signature, then each download against the list, before anything is replaced. A release with no signature or a wrong one is refused.
- The release key's private half lives only in this repository's GitHub Actions secrets, where only the release workflow can use it. Its public half is in the installer, in the program and at [install/release-key.pem](install/release-key.pem); its SHA-256 fingerprint is `585a65ee63d242b8f56385390d8c6aefa7f4f55e820606bd15caf059fa72201c`.
- The new program must start before it's installed, and the previous one is kept.
- After the restart, the program the update replaced watches the new one from a systemd unit of its own. If the panel or the helper doesn't come up on it, doesn't answer, or keeps stopping, it puts itself back, starts them again and writes down why (shown on the Dashboard, in Doctor and the activity log, and sent as an alert). Another update is refused while one is being checked.
- GitHub is contacted only when someone checks for updates, or installs or updates an app, or daily if the owner opts in.

**Versions of other people's software**

- Which version of each app, PHP app and language is installed comes from a list in the program, or a newer one from this repository's `app-list` release. That one is signed with a key of its own (Ed25519; the public half is in the program and at [internal/applist/key.pem](internal/applist/key.pem)), checked before anything in it is read. A list with a wrong signature, one that's older than the server already has, or one dated in the future is refused.
- What the list can say is limited by the program: each download has to be under its app's official address and match its SHA-256, and each image has to have its app's official name and match its digest. It can't add an app, run a command or change a setting.
- A new version waits two days before it's tried on a fresh server, and is listed only if it works there. The machines that try it have no access to the signing key.
- Nothing is updated by the list itself: someone clicks **Update**.
- The owner's own list, `/etc/own/app-list.json`, may name other addresses. Only root can write it; its downloads and images are checked the same way.

**Forgotten passwords**

- There's no email reset. `sudo own reset-password NAME`, run as root on the server, asks the panel for a one-time link (30 minutes) that sets a new password and clears that person's two-factor sign-in. The panel's command-line socket accepts only root, checked on every connection.

**Who can reach the panel**

- The owner can limit the panel to chosen addresses, to their Tailscale devices, or to an SSH tunnel only (nobody on the internet even reaches it). The firewall enforces it, and the panel also refuses other addresses by itself, so the choice holds even when another firewall is in charge.

**Limits**

- A site's limits (CPU, memory, processes) are set on its user's systemd slice, where everything the site runs lands: its PHP, app, tasks, SFTP sessions, and a catalogue app's containers. Over its memory limit the kernel stops one of that site's own processes, never another site's. Only owners and admins set limits.

**Logs to a log server** (optional)

- rsyslog forwards the logs over UDP, TCP or TLS. Over TLS the log server's certificate is checked against the public CAs or a CA you give, and its name must match. The CA file is kept with rsyslog's settings, which only root can change.

**fail2ban** (optional)

- fail2ban bans addresses that keep failing to sign in to SSH, the panel or WordPress.
- The panel writes one line per failed sign-in to the system journal, with the address first and the typed username last, in quotes. A crafted username therefore can't get someone else's address banned.
- The server itself and Tailscale addresses are never banned.

**The check-up and the malware scan** (optional)

- Lynis and ClamAV come from the system's own package repositories. They run only when someone with admin rights asks, or weekly at night if turned on, one at a time, at low priority.
- Lynis's full report says a lot about the server, so it's kept readable only by root. The panel shows only the score and the findings.
- The scan only reports what it finds. It never deletes or changes a file, because a false alarm must not break a site.
- Site logs aren't scanned: they record attacks that were tried, which would only raise false alarms.
- A scan needs about 1 GB of memory, so it's refused when less than that is free, and ClamAV isn't offered on servers under 2 GB.

**Remote access**

- Tailscale and Cloudflare Tunnel are optional packages, installed only if you pick them.
- The Cloudflare Tunnel token is kept in a file only root can read. It's never put on a command line, in a systemd unit or in the activity log.
- Tunnels and share links run as a throwaway system user with no access to the rest of the server (systemd `DynamicUser`, read-only system, no capabilities).
- A share link is a public address for one site. Anyone with the link can open that site. It stops when you stop it, when the site is deleted, or after 24 hours.
- Tailscale doesn't change the server's own DNS settings.
- The panel is always reachable from your own Tailscale devices, even when the firewall limits it to certain addresses. You can also limit the panel to Tailscale only, so it can't be reached from the internet at all. The panel refuses that change unless you're connected through Tailscale at the time, so you can't lock yourself out.

**Node.js and Python apps**

- Each app runs as its site's own Linux user, in a systemd service with no capabilities and `NoNewPrivileges`. The system is read-only to it except its own site folder, with a private /tmp and no access to devices or /home.
- Apps are told to listen on 127.0.0.1. If one listens on every address instead, the firewall still blocks its port; visitors reach it only through its site.
- The start command runs as the site's user, which a site's managers can already do with build commands. It's kept in a file the site can't change.
- Settings (environment variables) are often secrets: they're kept in a file only root can read, handed to the app by systemd, and never put in the panel's state or the activity log (only how many there were). Viewing or changing them needs manage access to the site.
- Node.js comes from NodeSource's repository with its signing key pinned by fingerprint. Python comes from the system's own packages.

**Importing from cPanel**

- Only owners can import, and each upload, site and database imported is in the activity log.
- A backup comes from another server, so it's treated as untrusted. Every name in it is checked before anything is unpacked (no absolute paths, nothing reaching outside its folder), and it's unpacked by the unprivileged `nobody` user into a private folder.
- Every folder the import reads or copies from must be inside the unpacked backup with no link on the way, since tar can make links that point anywhere (a home folder that's a link to `/`, for one).
- A domain's files are copied with links kept as links (never followed), then given to the new site's user, readable by the web server's group and nobody else.
- Database users come over with their password **hash**, read from the backup itself, never from the browser; the hash never leaves the server. Users whose password is in a form MariaDB can't take get a new one, shown once.
- Email accounts come over the same way, with their password hashes read from the backup on the server. Only hashes Dovecot checks safely are taken (SHA512-CRYPT, SHA256-CRYPT, bcrypt); older kinds get a new password, shown once. Links inside the mail are dropped, since every mailbox belongs to the same mail server user.
- The upload and its unpacked copy are deleted when the import ends or is cancelled.

**Email** (optional)

- Postfix, Dovecot and OpenDKIM come from the system's own packages, so they get its security updates.
- Project OWN writes Dovecot's whole settings file, so only mailboxes made in the panel can sign in: never the server's Linux accounts. This happens right when email is installed, before any domain has it.
- Passwords are stored only as bcrypt hashes, in a file only Dovecot can read. A new mailbox's password is made by the panel and shown once.
- Sign-in needs TLS (IMAP on 993, sending on 465, or 587 after STARTTLS). Mail apps get the site's own certificate. The table that maps each domain to its certificate holds the private keys once compiled, so it's readable by root only, and each DKIM key by OpenDKIM only.
- The server relays mail elsewhere only for signed-in people and for software on the server itself. Strangers' attempts to send through it are refused outright.
- Signed-in people may send only as their own address, or as forwards that deliver to them, so one mailbox can't pretend to be another.
- fail2ban, when installed, bans addresses that keep guessing mail passwords, with filters of Project OWN's own that understand both Dovecot 2.3 and 2.4.
- Every change (domains, mailboxes, new passwords, size limits, forwards) is in the activity log. Changing a domain's email needs manage access to its site.
- Settings are checked by Postfix and Dovecot before they're used; if either refuses them, the previous ones come back and the panel keeps nothing of the change.
- The spam filter (Rspamd, optional) comes from the system's own packages and runs inside the server. It learns from mail people move to and from Junk; it never sends mail anywhere.

**AI assistants (MCP)** (optional)

- The MCP server has no powers of its own. Each tool is a call to the panel's API, made with the credentials that connected, so an assistant has exactly that token's (or root's) access, and the same checks apply.
- Over HTTPS it takes only API tokens, never a browser session, so a web page can't drive it. Through SSH, `own mcp` runs only as root and talks to the panel over its root-only socket.
- Without changes allowed (a read-only token, or `own mcp` without `--allow-changes`), tools that change things aren't offered and are refused if asked for.
- No tool deletes anything or restores a backup. Changes it can make (backups, deploys, rollbacks, app restarts, certificates) are in the activity log, marked "via MCP".
- Logs hold text that visitors choose, such as their browser's name, and a site's own errors can quote what was sent to it. Someone could write instructions there, hoping an assistant reading the logs follows them. That's one more reason changes are off unless you allow them, and why each change should be approved in the assistant: a read-only token is the safest way to let an assistant look.
- Project OWN sends nothing to an AI company. What a tool returns (logs, settings, the activity log) goes to the assistant that asked, and from there to whoever runs that assistant's model: connect only an assistant you'd trust with what the token can see, and use a read-only or site-limited token where you can.

**Apps** (optional)

- Only owners and admins can install, update or remove apps.
- Apps come only from the catalogue built into Project OWN. Their settings are part of the program, and each image is pinned to a version (some by digest).
- Docker comes from Docker's own repository, with its signing key pinned by fingerprint.
- An app listens only on 127.0.0.1. It's reachable only through its own site, with that site's certificate and firewall, never on a port of its own.
- Generated passwords and tokens are shown once. They're kept only in the app's folder, readable only by root, and never in the panel's state or the activity log.
- Game servers are the exception to "inside the server only": each publishes its one game port (such as 25565/tcp), which the firewall opens while it exists and closes when it's removed. They let in only invited players by default. Their console commands go to the game as a single argument, never through a shell, and each one is in the activity log. The game's licence (EULA) must be accepted by the person installing it.
- An app's backups are encrypted by restic with a key of its own, like a site's. They include its folder with its saved passwords, so the backups (and the recovery kit's key for them) deserve the same care as the app.
- Docker itself runs as root, and the apps run in containers. Containers keep apps apart from each other and from the server, but less strictly than separate machines. Install only what you'll use.
- Docker forwards a published port to its container before the firewall looks, so a container someone runs by hand with `-p 8080:80` is reachable from the internet whatever the firewall says. Doctor names each such port unless the firewall opens it too.

**The server**

- nftables blocks everything except SSH, the panel and the ports the installed software needs.
- SSH ports are found automatically and always stay open.
- A firewall change that cuts the panel off undoes itself after 90 seconds.
- The package signing keys for LiteSpeed, Tailscale, Cloudflare and Docker are pinned by fingerprint. A key that doesn't match is refused.
- Automatic security updates are turned on, unless you install with `--minimal`.
- Backups are encrypted by restic. Each site has its own key, readable only by root.
- A backup keeps each database user's password **hash**, never the password, so a restore on another server gives the site back the password its settings file expects. The saved user is checked strictly before it's used: it can only recreate that database's own user, limited to that database.

**Offsite copies and the recovery kit** (optional)

- What leaves the server is restic's store, already encrypted. The keys never go with it.
- An S3 secret key is kept only in a root-only file. It's never in the panel's state, the activity log or a command line. Plain `http://` endpoints are refused unless they're inside the server or the local network.
- SFTP signs in with a key made for this server. The destination's host key is trusted the first time and checked after that (rclone 1.55 and later; Ubuntu 22.04's rclone is older and can't). restic also checks every piece of a backup, so a fake destination can't read or change backups unnoticed, though it could lose them.
- Settings are tried before they're saved: Project OWN must be able to write and delete there, and a failed check keeps the working settings.
- An offsite copy mirrors the server's backups: what the keep rule removes here is removed there too. To protect the copies even if the server is broken into, turn on versioning or object lock at the storage provider; the panel reads those settings and says what they protect against.
- A copy on your own PC (OWN DevKit) is pulled, not pushed: an owner's or admin's token (read-only is enough) fetches the backup stores' files, encrypted as they are. The panel serves only the stores' own files, never their keys or locks, and the server holds no credentials for the copy.
- The recovery kit holds every site's backup key, so treat it like a password. Only owners can download it, each download is in the activity log, and Doctor reminds you when sites are newer than your kit.
- When sites are brought back from a kit, every field in it is checked as strictly as a new site, and a site whose domain, ID or database already exists is refused.

## Known limits

- **No outside review yet.** The code hasn't had an independent security review. [SECURITY-REVIEW.md](SECURITY-REVIEW.md) is the brief for reviewers: scope, trust boundaries and where to start.- **Self-signed panel certificate.** The panel uses a self-signed certificate, so the browser warns on the first visit. Panel certificates from Let's Encrypt are planned.
- **Releases before v0.21.1 aren't signed.** The installer still installs one if you ask for it by version (saying so), and only a test build of the program will update to one.
- **Members can see some server details.** The dashboard shows them the server's host name and system version, and its overall memory and disk use.
