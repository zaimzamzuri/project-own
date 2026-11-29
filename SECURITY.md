# Security

Project OWN runs as root-adjacent software on servers that face the internet, so security problems matter more than any other bug.

## Reporting a problem

Please report security problems privately, using **Report a vulnerability** on this repository's **Security** tab (GitHub private vulnerability reporting). Please don't open a public issue for them.

Include what you found, how to reproduce it, and what an attacker could do with it. You'll get a reply within a week, and credit in the release notes if you'd like it.

## Supported versions

There's no release yet. Until 1.0, only the latest release gets security fixes.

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
- The first owner is created through a one-time setup link. It only works for 24 hours, and the file holding it is readable only by the panel.

**Access control**

- Roles are owner, admin and member. Members only see the sites they're given, at the level they're given (manage, deploy or view).
- A site a person can't see answers "not found", so its existence isn't revealed.
- API tokens are stored only as SHA-256 hashes. They can be limited to chosen sites and given an expiry date, and a token never has more access than the person who made it.
- Every change is written to an append-only activity log, including refused attempts.

**The browser side**

- The panel sends a strict Content-Security-Policy (`default-src 'self'`, no inline scripts or styles), plus `X-Frame-Options: DENY`, `nosniff` and a strict referrer policy.
- The interface uses no outside libraries. It puts all text on the page with `textContent`, never `innerHTML`.

**Sites are kept apart**

- Each site has its own Linux user. Its PHP runs as that user, limited to the site's folder by `open_basedir`, with its own temporary folder.
- Each database has its own user, which can only reach that database and only from the server itself. MariaDB listens on 127.0.0.1 only.

**The server**

- nftables blocks everything except SSH, the panel and the ports the installed software needs.
- SSH ports are found automatically and always stay open.
- A firewall change that cuts the panel off undoes itself after 90 seconds.
- The LiteSpeed package signing keys are pinned by fingerprint.
- Automatic security updates are turned on, unless you install with `--minimal`.
- Backups are encrypted by restic. Each site has its own key, readable only by root.

## Known limits

- **No outside review yet.** The code hasn't had an independent security review.
- **Self-signed panel certificate.** The panel uses a self-signed certificate, so the browser warns on the first visit. Panel certificates from Let's Encrypt are planned.
- **Sessions are kept in memory.** Restarting the panel, for example during an upgrade, signs everyone out.
- **No signed releases yet.** The installer checks downloads against a SHA-256 list from the same release. Signed releases are planned.
- **Members can see some server details.** The dashboard shows them the server's host name and system version, and its overall memory and disk use.
