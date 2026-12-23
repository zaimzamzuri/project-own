<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/readme/hero-dark.svg">
  <img src=".github/readme/hero-light.svg" width="830" alt="Project OWN · Open Web Node. Own your whole stack, in one line. A free control panel for your own server: websites, apps, email and game servers. In a terminal on my-server, an example run: the one-line install types itself, curl -fsSL https://zaimzamzuri.my/project-own/install | sudo bash. The installer checks the server (Debian GNU/Linux 13, memory 961 MB), installs the basics with automatic security updates on, installs Project OWN with its panel and helper running, says Project OWN is installed, and prints a one-time link to finish setting up, which works for 24 hours, once. Then the panel comes up in the browser at my-server:8443, Welcome to Project OWN, and its setup wizard ticks off four steps: create the owner (a password of 12 or more), turn on two-factor (any authenticator app), pick a starting set (memory shown first) and confirm the firewall (with a 90-second undo).">
</picture>

<div align="center">

[![CI](https://github.com/zaimzamzuri/project-own/actions/workflows/ci.yml/badge.svg)](https://github.com/zaimzamzuri/project-own/actions/workflows/ci.yml) [![Release](https://img.shields.io/github/v/release/zaimzamzuri/project-own?label=release&color=e4572e)](https://github.com/zaimzamzuri/project-own/releases) [![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-1f2328)](LICENSE) ![Debian 12 · 13 · Ubuntu 22.04 · 24.04 · 26.04](https://img.shields.io/badge/runs%20on-Debian%2012%20%C2%B7%2013%20%C2%B7%20Ubuntu%2022.04%20%C2%B7%2024.04%20%C2%B7%2026.04-1f2328) [![Windows 10 · 11 and macOS 13 or newer, with Project OWN Desktop](https://img.shields.io/badge/on%20your%20computer-Windows%2010%20%C2%B7%2011%20%C2%B7%20macOS%2013%2B-1f2328)](#on-your-own-computer)

**[Website](https://zaimzamzuri.my/project-own)** · [Install](#install) · [What it does](#what-it-does) · [Docs](https://zaimzamzuri.my/project-own/docs/) · [Changelog](CHANGELOG.md) · [Security](SECURITY.md) · [Contributing](CONTRIBUTING.md)

</div>

**Project OWN (Open Web Node)** is a free, open-source, lightweight control panel for your own server. Own your whole stack, in one line: one command turns a fresh Debian or Ubuntu server, a cheap VPS or an old PC into a host for websites, apps, email and game servers. After that, a step-by-step web panel walks you through the rest, in plain words.

**On a Debian or Ubuntu server:**

```sh
curl -fsSL https://zaimzamzuri.my/project-own/install | sudo bash
```

**On your Windows PC**, in PowerShell:

```powershell
irm https://zaimzamzuri.my/project-own/win | iex
```

**On your Mac** with Apple silicon, in Terminal ([what these two do](#on-your-own-computer)):

```sh
curl -fsSL https://zaimzamzuri.my/project-own/mac | sh
```

On a server, the installer prints a one-time link. Open it in your browser, and the setup wizard asks four things: the owner's account, two-factor sign-in, a starting set of software, and the firewall. Every option, and how to check a release yourself, is under [Install](#install).

> [!WARNING]
> **Status: early beta.** It works end to end on test servers, but it hasn't had an outside security review. Try it on a spare machine before you trust it with real sites.

<img src="site/img/dashboard.webp" width="830" alt="The Project OWN dashboard on a demo server called my-server, running Debian GNU/Linux 13: memory, disk, sites and health as tiles; what needs attention, each with what to do (a security check-up warning, mail DNS records for blog.example.com, sites that don't point at the server yet); and the version, 0.30.1, with Check for updates">

<sub>The dashboard of a demo server called my-server, with example.com sites. The panel follows your device's light or dark mode.</sub>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/readme/own-dark.svg">
  <img src=".github/readme/own-light.svg" width="830" alt="OWN, in three giant letters. O, Open: free and open source, every feature, forever; AGPL-3.0, so it stays open and nobody can put it behind a paywall. W, Web: sites, apps, email and game servers, on the open web, with free certificates and the firewall closed by default. N, Node: your own server, a cheap VPS, a home PC or an office box; yours, not rented software you could lose.">
</picture>

> **OWN stands for Open Web Node:** your own server, a node on the open web, run with free and open-source software that nobody can take away from you or put behind a paywall.

**Mission:** help people host anything, as easily, efficiently and freely as possible.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/readme/numbers-dark.svg">
  <img src=".github/readme/numbers-light.svg" width="830" alt="In numbers: 37 MB, the panel and its helper, together. 1 GB of memory is all it needs. 5 Linux systems tested before each release. 14 apps in the catalogue, one click each. 126 game servers through LinuxGSM. $0 for every feature, forever.">
</picture>

## At a glance

- **Runs on:** A fresh Debian 12 or 13, or Ubuntu 22.04, 24.04 or 26.04, on amd64 or arm64. A VPS, a home PC, an office machine.
- **On your own computer:** Windows 10 or 11, or a Mac with Apple silicon, with [Project OWN Desktop](#on-your-own-computer), a small app that runs the same server.
- **Needs:** 1 GB of memory. The panel and its helper use about 37 MB together.
- **Installs:** Only what you pick: web server, PHP, databases, email, backups, security tools, remote access, apps.
- **Costs:** Nothing, for every feature. No paid tier, no licence key, no account.
- **Phones home:** Never. GitHub is asked for newer versions when you click, when you install or update an app, or daily if you turn that on.
- **Leaves behind:** Plain Debian or Ubuntu with standard config files. Remove the panel and your sites keep running.
- **Licence:** AGPL-3.0: it stays open, and so do changed versions run as a service.

<a id="on-your-windows-pc"></a>

## On your own computer

<img src="site/img/desktop.webp" width="520" align="right" alt="Project OWN Desktop on Windows, in light, and on a Mac, in dark: both running, with buttons to open the panel, stop, open the sites folder or a terminal, and the log">

**No server yet? Project OWN Desktop is a small app that runs the same server, with the same panel, on your Windows PC or your Mac.** Build sites on it before they go live, or turn an old laptop or a Mac mini into a host for real, with nothing to wipe for Linux.

On Windows 10 or 11, in PowerShell:

```powershell
irm https://zaimzamzuri.my/project-own/win | iex
```

On a Mac with Apple silicon (M1 or newer), in Terminal:

```sh
curl -fsSL https://zaimzamzuri.my/project-own/mac | sh
```

- **One button sets it up**, in a few minutes. On Windows it runs inside WSL, the Linux that's built into Windows, and turns that on for you. On a Mac it runs in a small Linux system of its own, with what's built into macOS, so there's nothing else to install.
- **Nothing to sign in to.** The panel answers this computer only, and your sites open at names such as `shop.localhost`.
- **Your sites are a folder.** Open it in File Explorer or Finder, edit with the programs you have, and the site shows the change at once.
- **Ready to host.** Cloudflare Tunnel puts sites online with no router settings, and the app keeps the computer awake.
- **Memory only while it runs.** Stop gives it all back.

Run the same line again to update the app. Windows 10 needs version 2004 or newer, and a Mac needs macOS 13 or newer. You can also download [OwnDesktop.exe](https://github.com/zaimzamzuri/project-own/releases/latest/download/OwnDesktop.exe) or [OwnDesktop-mac.zip](https://github.com/zaimzamzuri/project-own/releases/latest/download/OwnDesktop-mac.zip) yourself. How it works is in [desktop/README.md](desktop/README.md).

<br clear="both">

## A look around

Real screens from a demo server called my-server, with example.com sites. Select one to see it full size.

<table>
<tr>
<td width="50%" valign="top">
<img src="site/img/site.webp" width="380" alt="The Limits card on shop.example.com's page: 56% of a core over the last minute, 252 MB of memory and 8 processes now, held to 1 core, 1 GB of memory, 256 processes and 6 PHP requests at once">
<p><b>Every site in a room of its own.</b><br>Its own Linux user, PHP version, database, certificate and limits, so one site can't slow the others.</p>
</td>
<td width="50%" valign="top">
<img src="site/img/apps.webp" width="380" alt="The Apps page: Uptime Kuma, Vaultwarden, Forgejo and Roundcube webmail running, each at its own address, and the catalogue below">
<p><b>Apps in one click.</b><br>Photos, files, passwords, Git and more, each at its own address with HTTPS, checked for room first.</p>
</td>
</tr>
<tr>
<td width="50%" valign="top">
<img src="site/img/email.webp" width="380" alt="The Email page: blog.example.com with two mailboxes and a forward, its DNS records, and the spam filter and webmail switched on">
<p><b>Email at your own domain.</b><br>Mailboxes and forwards, signed so mail arrives, with a spam filter that learns and webmail.</p>
</td>
<td width="50%" valign="top">
<img src="site/img/doctor.webp" width="380" alt="The Doctor page: mail DNS records missing, a security warning and sites waiting for DNS, each with its fix, then checks that passed">
<p><b>It tells you what's wrong, and how to fix it.</b><br>Doctor checks the server and gives the fix for each problem, with alerts when something goes wrong.</p>
</td>
</tr>
<tr>
<td width="50%" valign="top">
<img src="site/img/security.webp" width="380" alt="The Firewall page: SSH, the panel and web open; a check from the internet; extra ports to open; and who can reach the panel">
<p><b>Closed by default.</b><br>A firewall that undoes a lock-out, and guards against password guessers and malware.</p>
</td>
<td width="50%" valign="top">
<img src="site/img/remote.webp" width="380" alt="The Remote access page with Tailscale and Cloudflare Tunnel">
<p><b>A server at home, with no router settings.</b><br>Reach it with Tailscale, or put its sites online with Cloudflare Tunnel, with no port forwarding.</p>
</td>
</tr>
<tr>
<td colspan="2" valign="top">
<p><b>And everything else.</b><br>Load balancers, deploys from Git, staging copies, backups you can bring back, game servers, moving in from cPanel, AI assistants and the API: every part is in <a href="#what-it-does">What it does</a>, below.</p>
</td>
</tr>
</table>

Every section below opens with a click. Nothing has been shortened; it's only folded away.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/readme/part-01-dark.svg">
  <img src=".github/readme/part-01-light.svg" width="830" alt="Part 01, What it does: every feature, on the record.">
</picture>

## What it does

<details>
<summary><b>Setup and packages</b>: one line, a guided wizard, and only the software you pick</summary>

<br>

- **One-line install** on a fresh server. The installer checks the system (version, processor, memory, other web servers or panels in the way), installs only what the panel itself needs, starts it and prints a one-time setup link. It's safe to run again: it picks up where it stopped, or upgrades.
- **The setup wizard**, in the browser, through that link:
  1. Create the owner account (a password of 12 characters or more).
  2. Scan a QR code to turn on two-factor sign-in (TOTP, any authenticator app).
  3. Pick a starting set, with the memory and disk it needs shown first:

     | Starting set | What it installs |
     |---|---|
     | WordPress sites | OpenLiteSpeed, PHP 8.4, MariaDB, a Valkey cache, backups |
     | Laravel and PHP apps | OpenLiteSpeed, PHP 8.4, MariaDB, Valkey for queues and cache, backups |
     | Static sites | OpenLiteSpeed and backups, for plain HTML or built front-end sites |
     | Bare minimum | Only the panel; add packages later |

  4. Confirm the firewall. If the new rules cut you off, they undo themselves after 90 seconds.
- **Packages you choose.** Each card shows its measured memory and disk use, and nothing is installed unless you pick it:

  | Group | Packages |
  |---|---|
  | Web | OpenLiteSpeed, or Nginx or Apache |
  | PHP | PHP 8.1, 8.2, 8.3, 8.4 and 8.5, side by side |
  | Runtimes | Node.js 22, Python 3 |
  | Databases and cache | MariaDB, PostgreSQL; Valkey (Redis stands in on systems that don't package Valkey yet) |
  | Email | Email (Postfix, Dovecot, OpenDKIM); Spam filter (Rspamd) |
  | Backups | restic; rclone for offsite copies |
  | Security | fail2ban; Lynis (security check-up); ClamAV (malware scan) |
  | Access | Tailscale; Cloudflare Tunnel |
  | Apps | Docker, installed by itself with the first app |

  - Packages that need a lot of memory aren't offered on servers too small for them (ClamAV needs 2 GB, the spam filter 1 GB).
  - A package can't be removed while something still uses it: the web server while sites exist, MariaDB or PostgreSQL while it has databases, email while domains have mail.
  - Software comes from the system's own packages, or the vendor's own repository (OpenLiteSpeed, Node.js, Docker, Tailscale, Cloudflare) with its signing key pinned.

</details>

<details>
<summary><b>Sites</b>: PHP and static sites, each with its own user, PHP version, database and certificate</summary>

<br>

- **Each site gets:**
  - its own Linux user and folder (`/srv/own/sites/DOMAIN`)
  - its own PHP version, which runs as that user, limited to the site's folder (`open_basedir`) with its own temporary folder
  - a database if you want one, with its own database user
  - a free Let's Encrypt certificate that renews by itself; until then, a self-signed one so HTTPS works from the start
- **Kinds of site:** PHP, static, Node.js, Python, Ruby, or a forward to your own program (see the next section).
- **Change PHP version** at any time; the site switches in place.
- **Scheduled tasks.** A site's own commands on a schedule (cron jobs), such as Laravel's scheduler: every minute to weekly, run as the site's user in the same sandbox as its app, each showing its last run, exit code, output and next run, with **Run now**.
- **Staging copies.** A copy of a site at another domain (`staging.` and its own, by default) with its own copy of its databases, to try updates on before visitors see them; then push its files, databases or both back. The copy's `.env` or `wp-config.php` points at its own databases and address, a WordPress copy has its address changed inside its database and asks search engines to stay away, and a push takes a safety snapshot of the live site first and puts it back by itself if anything fails. Files go between the two as each site's own user, never as root, and each site keeps its own keys.
- **Limits.** The most CPU, memory and processes a site may use, and how many PHP requests it serves at once, counting everything it runs together (its PHP, app, background jobs, tasks and SFTP sessions, all in the site user's own systemd slice). Over its CPU share a site slows down instead of slowing the others; over its memory limit the kernel stops one of its own processes, never another site's. The card, and Doctor's **What each site uses**, show CPU and memory now and over the last hour, to find the site slowing the server. Apps from the catalogue get the same limits, for all their containers together.
- **Preview address.** Try a site before its domain points at the server, at `http://SITEID.A-B-C-D.sslip.io` (a free public DNS service) or under your own wildcard domain.
- **The bin.** A deleted site waits there for 7 days, files, databases and settings together, and can be brought back in one click.
- **Doctor** says when a site's domain doesn't point at the server yet, and suggests a certificate only once it does (Let's Encrypt needs that first).
- **OpenLiteSpeed's configuration** is generated in full from the panel's state, tested before each reload, and put back if anything fails. OpenLiteSpeed's own admin console is turned off.
- **Or Nginx or Apache**, chosen on the Packages page or with `--web=nginx` / `--web=apache` when installing. Switching moves every site at once: the new web server and the PHP your sites use are installed, every site is applied, and if anything fails the old one comes back as it was. PHP sites still run as their own user, through a PHP-FPM pool each (from Ondřej Surý's packages); Apache reads `.htaccess`, Nginx doesn't; LiteSpeed Cache needs OpenLiteSpeed. Not on Ubuntu 26.04 yet: those PHP packages are signed with a key it refuses.
- **Site logs** on each site's page: PHP errors, web server errors and visits (and the app's own output for app sites). PHP's errors go to the system journal, which records the Linux user that sent each line, so each site sees only its own.

</details>

<details>
<summary><b>Load balancers</b>: one address in front of several servers, built with a guide that proves it works</summary>

<br>

- **A load balancer is a kind of site:** one domain with HTTPS, in front of up to 16 backends (`10.0.0.5:80`, or `https://app2.example.com:443`): your other servers, other Project OWN servers, or apps on this one.
- **The builder guides you to a working balancer:**
  1. **Backends:** each is tested from this server as you add it. One that doesn't answer says why in plain words (nothing listening, a firewall dropping the connection, a name that doesn't resolve, HTTP and HTTPS mixed up, a missing page) and what to do. You go on only when every backend answers.
  2. **Health check:** the page every backend should serve, tested again.
  3. **Address:** the domain visitors use.
  4. **Build and prove it:** Project OWN builds it, asks each backend again, sends 30 visits through the balancer, then takes each backend out in turn (up to four) to show the others carry the site, and puts them all back. If anything fails, the step says what to fix, and **Check it works** on the site's page runs the proof again.
- **It warns before it hurts:** backends that serve different pages, and apps that keep logins on each server (session cookies such as `PHPSESSID` or `laravel_session`), which sign people out behind a balancer unless sessions and uploads are shared.
- **How it balances:** OpenLiteSpeed sends each visitor to the least busy backend, so under light traffic the first does most of the work and under load they share it. A backend that stops answering is skipped and tried again after 10 seconds. There are no sticky sessions.
- **Watched afterwards:** every backend is asked for the health check page every two minutes; the site's page shows each one, and Doctor says when one stops answering, with what to do. Change backends at any time from the site's page.
- **HTTPS to a backend** keeps the traffic private on the way, but OpenLiteSpeed doesn't check the backend's certificate: put backends on a private network, or connect the servers with Tailscale.
- **In the recovery kit:** a balancer comes back from its settings alone, with no backup needed.

</details>

<details>
<summary><b>Optimize</b>: tune-ups for PHP, WordPress, Nextcloud, Matomo, MediaWiki and Venturi, each explained and undoable</summary>

<br>

- **Every PHP site gets, without asking:**
  - **OPcache** in every PHP version (compiled code kept in memory), tuned for sites: changed files are noticed within 2 seconds, comments are kept (Nextcloud needs them), and JIT stays off (it doesn't speed up web apps).
  - **Browsers keep scripts and fonts for a week**, as they already did images and stylesheets.
  - **Old sessions are cleaned up**: PHP as packaged never does.
  - **Uploads up to 64 MB** (PHP's own limit is 2 MB, smaller than a phone photo). Apps can still change it.
- **The server gets:** MariaDB writes down queries slower than 2 seconds (`/var/log/mysql/mariadb-slow.log`) and, on servers with 2 GB or less, smaller caches for the kinds of table sites rarely use; Valkey gets a memory cap sized to the server, and only drops keys that expire.
- **Each PHP site's Optimize card** lists what fits the app it runs, each with what it does and what it costs, and turns each off again:
  - **WordPress:** a page cache (the official LiteSpeed Cache plugin, checked against WordPress.org's checksums; its page "optimizations" stay off), background jobs on a timer instead of during visits, no code editing in wp-admin, 10 revisions per post, no pingbacks; XML-RPC closed at the web server if you want (Jetpack and old publishing apps need it); clear expired temporary data; empty spam, trash and old revisions (after a backup); and how much is loaded on every page.
  - **Nextcloud:** background jobs on a timer, 512 MB for PHP, missing database indices added.
  - **Matomo:** reports built every hour on a timer, not when you open a dashboard.
  - **MediaWiki:** its job queue on a timer, not during page views.
  - **Venturi:** its emails, ad events, webhooks and reminders sent every minute from a timer, not only while someone has Studio or the checkout open.
  - **Any PHP site:** keep PHP ready between visits (10 minutes instead of 1), for faster first visits at the cost of memory.
- **Apply recommended** turns on everything recommended in one go. One-click installs start with it already on.
- **Background jobs** run from a systemd timer as the site's own user, in the same sandbox as app sites. Timers follow their site into the bin and back, and come back from a recovery kit.
- **Left out on purpose:** scheduled `OPTIMIZE TABLE` (it rebuilds InnoDB tables for little gain), MariaDB's query cache (slower under load), PHP's JIT, turning off WordPress's REST API or Heartbeat (they break the editor), and CSS or JavaScript minifying by default (it breaks layouts).

</details>

<details>
<summary><b>Node.js, Python, Ruby, Bun, Deno, Go, Java, bots and one-click PHP apps</b>: run and kept running for you</summary>

<br>

- **Apps in eight kinds**: Node.js, Python, Ruby, Bun, Deno, Go, Java, or any command. Express, Next.js, NestJS, Django, FastAPI, Rails, Sinatra, Elysia, Spring Boot and the like.
  - **Each site chooses its version**: Node.js 20, 22 or 24; Python 3.11 to 3.14; Bun; Deno; Go (the two newest); Java 17, 21 or 25 (Eclipse Temurin). Each is an official build, downloaded the first time a site needs it, checked against its published SHA-256, and kept where only root can change it. Switching restarts the app on the new version. Node.js, Python and Ruby can also run on the server's own packages.
  - **Ruby 3.3, 3.4 or 4.0**: Ruby has no official builds for Linux, so the version a site picks is built on the server from ruby-lang.org's official source, checked against its published SHA-256 and compiled as `nobody`, once for every site that uses it (5 to 15 minutes the first time). Each Ruby site keeps its gems in its own folder (`GEM_HOME`), so `bundle install` needs no root, native gems such as Puma compile, and Rails and Rack run in production, with a secret key (`SECRET_KEY_BASE`) made for each site.
  - Each runs as its site's own Linux user, as a hardened systemd service that can only write to its own folder, and restarts by itself if it stops.
  - It gets a private port (30000 to 39999); the site forwards to it, with HTTPS in front.
  - Deploy from Git as usual: build commands such as `npm ci` or `pip install` run as the site's user (Python sites get their own environment), and the app restarts on the new code. If it won't start, the site goes back to the release that worked.
  - Settings (environment variables) are kept in a root-only file, and the app's log is one click away. Start, stop and restart from the site's page.
  - Node.js 22 (the server's own package) comes from NodeSource's repository, with its key pinned.
- **Bots and workers**: an app with no website, such as a Discord or Telegram bot or a queue worker. It runs, restarts and deploys from Git like any app, keeps its token in its settings, and has no domain, DNS check or certificate.
- **One-click PHP apps**, like Softaculous but open. **WordPress, Joomla, MediaWiki, Nextcloud and Venturi** (sales funnels and checkout) install completely into an empty PHP site: the official release, checked against a pinned SHA-256, a database and an admin account made for you, the password shown once. **Drupal and Matomo** are unpacked with their database ready, to finish in the browser. Venturi keeps its code, settings and orders beside the public folder, out of the web server's reach, and a staging copy of it gets its own address. Installers get their passwords on standard input, never on a command line, where other users on the server could see them.
  - **Updates:** WordPress, Joomla, Nextcloud and Matomo update themselves from their admin pages. For Venturi there's an **Update** button: a safety snapshot first, the new files in all at once while the shop stays open, and the old ones back by themselves if it doesn't work, with every order kept.
- **Your own app.** A site can also forward to any program you run yourself on a local port, WebSockets included.

</details>

<details>
<summary><b>Deploy from Git</b>: push to deploy, build as the site's user, roll back in one click</summary>

<br>

- Connect a site to GitHub, GitLab, Gitea, Forgejo or any Git server. Each site has its own read-only deploy key.
- Each deploy is a fresh copy in its own release folder. Build commands (such as `composer install` or `npm run build`) run as the site's own user, with a clean environment and a time limit, never as root. An app's build sees the app's own settings (such as `DATABASE_URL`), handed over on standard input, never on a command line.
- Quick settings match the kind of site: Laravel, WordPress or a built front-end for PHP sites; **Rails** (gems, assets, database, `storage` kept), Sinatra or Rack for Ruby; Django, Flask or FastAPI for Python; Node.js, Bun and Go apps.
- The site switches to the new release in one step, and the last five releases are kept for one-click rollback.
- Files that must survive deploys, such as `.env` or uploads, live in a shared folder linked into each release.
- The `.git` folder is removed from each release, so a site never serves its history.
- **Three ways to deploy:** by hand from the panel; on every push to the connected branch (webhooks signed with the site's secret: HMAC-SHA256 for GitHub, Gitea and Forgejo, the token for GitLab); or from CI with a deploy-level API token.

</details>

<details>
<summary><b>SFTP and databases</b>: upload with any SFTP app; MariaDB, PostgreSQL and Valkey kept inside the server</summary>

<br>

- **SFTP.** Upload a site's files with FileZilla, WinSCP, Cyberduck or any SFTP app. Each site has its own sign-in, by password (made by the panel, shown once) or SSH key, with files only: no shell, no port forwarding, no tunnels. SSH's settings check must pass before SSH reloads, so a change can't lock anyone out.
- **Databases.** MariaDB or PostgreSQL, your choice for each database, listening inside the server only. Each database has its own user that can reach only that database, only from the server itself; PostgreSQL asks for its password on the server's own socket too. Both size themselves to the server's memory. A new database's details include its `DATABASE_URL`, and a site's backups copy each database with its own engine's tools.
- **Cache.** Valkey (or Redis where it stands in) for WordPress object caching and Laravel queues, also inside the server only.

</details>

<details>
<summary><b>Backups, offsite copies and recovery</b>: encrypted snapshots, a restore that undoes itself, and a kit to bring sites back</summary>

<br>

- **Backups** are encrypted, deduplicated restic snapshots of each site's files, databases and email. Each site has its own repository and its own key, so handing one site's backups to someone reveals nothing about the others.
- **On a schedule or on demand**, with a keep rule: new, imported and recovered sites are backed up daily, keeping the last 14; apps keep the last 7.
- **A restore** takes a safety snapshot first, restores, then checks the site still loads. If it doesn't, the site is put back automatically. Restore everything, only the files, only the database, or only the email.
- **Offsite copies** go to S3-compatible storage (AWS, Backblaze B2, Cloudflare R2, Wasabi, MinIO), **Google Drive**, **OneDrive**, or another server, NAS or PC over SFTP, right after each backup. Drive and OneDrive connect with a token from `rclone authorize` on your own computer; with Drive, Project OWN can only see the files it made. They're encrypted before they leave, and the panel keeps the offsite password in a root-only file.
- **Copies a hacked server can't delete.** With S3 storage that keeps versions and locks them (Object Lock), the server's own key can only hide its copies. The Backups page says whether they're protected, partly or not at all, and sites can be brought back **as they were at an earlier time**, from before a break-in. Tested with Backblaze B2.
- **A copy on your own PC or NAS.** OWN DevKit (or any script with a read-only token) fetches the server's backup stores, encrypted, every few hours: the PC asks, so it works behind a home router, and a break-in on the server can't reach the copy. A site comes back from such a copy too, without offsite copies set up.
- **The recovery kit** is a file with each site's backup key, for the owner to keep somewhere safe. If the server is lost, a new one connects to the same offsite place, takes the kit, and **brings the sites back**: files, databases, database users with the same passwords, and the same site IDs.
- **Apps and game servers** are backed up the same way (see Apps).

</details>

<details>
<summary><b>Email</b>: mailboxes, forwards, DKIM, a spam filter and webmail, for your sites' domains</summary>

<br>

- **Optional**, with Postfix, Dovecot and OpenDKIM from the system's own packages, about 40 MB of memory together.
- **Turn email on for a site** on the Email page: its domain gets mailboxes and forwards.
  - Mailboxes get a made password (shown once) or one you choose, and an optional size limit. The panel shows how full each one is.
  - Forwards send an address on to mailboxes here or to addresses anywhere.
- **Any mail app works:** IMAP on 993, sending on 465 (TLS) or 587 (STARTTLS), with the site's own certificate. The username is the whole address.
- **Mail that arrives.** Outgoing mail is DKIM-signed, including what the site's own software sends (PHP's `mail()`). The Email page lists each domain's DNS records (MX, SPF, DKIM, DMARC) with a button to check them, and Doctor warns when MX or DKIM is missing. Doctor's email check says whether the server can send email that arrives at all: port 25, reverse DNS and spam blocklists.
- **Only signed-in people can send elsewhere**, only as their own address or a forward that comes to them. Strangers can't relay through it, and fail2ban bans addresses that guess mail passwords.
- **Spam filter** (optional, Rspamd, about 125 MB): mail that looks like spam goes to the mailbox's Junk folder, obvious spam is refused, and every message gets an `X-Spam-Status` header with its score. It checks block lists, SPF, DKIM, DMARC and Rspamd's shared fingerprints of known spam (hashes, never the mail itself). Rspamd's web interface stays off, since it trusts anyone on the server.
- **It learns** from mail that is clearly spam or clearly not, and from what people move in any mail app: into Junk teaches it spam, out of Junk teaches it not spam. Dovecot passes the moves on as the spam filter's own user; what it learns is kept in a private Valkey (or Redis) store on a socket only the spam filter can open, apart from any Valkey your apps use. It starts using what it learned after 200 of each, and the Email page shows how far along it is.
- **Webmail**: Roundcube from the app catalogue. Sign in with a mailbox's address and password. Wrong passwords typed into it ban the person typing them (from the web server's log), never the webmail itself.
- **Backups:** a site's email is in its backups and can be restored on its own. Restoring the site itself never touches its mail.
- **The mail log** of each domain, for people who manage it.
- Works with Dovecot 2.3 (Debian 12, Ubuntu 22.04 and 24.04) and Dovecot 2.4, whose settings language is new (Debian 13 and Ubuntu 26.04).

</details>

<details>
<summary><b>Apps</b>: popular open-source apps in one click, community apps, and your own Docker apps, each at its own address with HTTPS</summary>

<br>

| App | What it's for | Least server memory | Measured memory | Disk for its program |
|---|---|---|---|---|
| Immich | Photo and video backup from your phone | 4 GB | 2.4 GB | 4.7 GB |
| Nextcloud | Files, calendar and contacts | 1.5 GB | 370 MB | 2.6 GB |
| OnlyOffice | Documents, spreadsheets and slides in the browser | 2 GB | 455 MB | 3.1 GB |
| Paperless-ngx | A searchable archive of scanned papers | 2 GB | 598 MB | 3.7 GB |
| Jellyfin | Your films, shows and music | 1.5 GB | 168 MB | 2.5 GB |
| code-server | VS Code in the browser | 1 GB | 106 MB | 1.6 GB |
| Forgejo | Git hosting for your code | 1 GB | 111 MB | 0.3 GB |
| n8n | Workflow automation | 2 GB | 795 MB | 2.2 GB |
| Vaultwarden | Passwords, with the Bitwarden apps | 512 MB | 9 MB | 0.4 GB |
| Uptime Kuma | Alerts when a site or service goes down | 768 MB | 122 MB | 2.5 GB |
| Roundcube | Webmail for the mailboxes on this server | 768 MB | 50 MB | 1.1 GB |
| Minecraft: Java Edition | A game server for PCs and Macs: Paper (plugins), Vanilla or Fabric (mods) | 2 GB | 1.2 GB set aside | 1.5 GB |
| Minecraft: Bedrock Edition | A game server for phones, tablets, Windows and consoles | 1 GB | 350 MB | 0.4 GB |
| Riftline relay | Lower ping in online games, with the Riftline app for Windows | 512 MB | 14 MB | 0.1 GB |

Memory was measured about a minute after each app's first start, with nothing in it yet; apps use more while busy.

- **Each app gets its own address** with a certificate, like any site.
- **Apps run in Docker**, at pinned versions that only change when you click Update, and listen only on 127.0.0.1: Docker's published ports would otherwise skip the firewall. Game servers publish their one game port, which the firewall opens on purpose. Doctor names any other container's port open to the internet this way.
- **Limits** for an app (CPU, memory and processes, all its containers together, its database too) are set on its site's page: its containers run in the site user's systemd slice.
- **Generated passwords** are shown once and kept only in a root-only file.
- **Room checks.** Each card says how much memory and disk the app needs. The panel warns when the server has too little memory (you can install anyway) and won't fill the disk (it keeps 1 GB spare).
- **Rules:** an app can need a package first (webmail needs email) or be one per server; the catalogue says why one can't be installed yet.
- **Update** moves an app to its newest version, keeping its data and passwords. A safety copy goes to its backups first, and if the new version doesn't run, the app goes back by itself to the version and data it had. If the download fails, nothing changes.
- **New versions don't wait for a new Project OWN.** The versions of these apps, the one-click PHP apps and the languages come from one list, which a public workflow keeps up to date: each new version waits two days, then is installed on a fresh server and updated to from the one before it, and only what works is listed. The list is signed, and your server checks the signature. Prefer another version, or a mirror of your own? [Your own list](https://zaimzamzuri.my/project-own/docs/apps.html#own-versions) goes over it.
- **Remove** frees the disk its program took, and keeps its data unless you ask otherwise.
- **Your own Docker apps.** Paste a compose file, or start from an image on Docker Hub and Project OWN writes one; name the service and port that serve the page, and it gets its own site with HTTPS. Before anything runs, Docker Compose reads the file on the server and the helper holds it to strict rules: images only (nothing built), no privileged mode, added capabilities, devices, host network, host processes or IPC, other runtimes, sysctls or relaxed security profiles, nothing mounted from outside the app's own folder (so never `/` or the Docker socket), no external networks or volume driver options. Its own published ports are replaced by one on 127.0.0.1, behind its site.
- **Community apps**: templates anyone can add to by pull request, at [own-community-apps](https://github.com/zaimzamzuri/own-community-apps), listed on the Apps page. Its CI starts every app and waits for its page before a template is merged; on your server they install as your own apps, through the same checks.
- **Backups**, like a site's: on a schedule, copied offsite, and in the recovery kit. An app stops for the moment of its backup so its databases are copied at rest; a Minecraft Java server keeps running with its saving paused. They're off at first for web apps (some hold a lot, such as a photo library) and daily for game servers. Caches and media kept elsewhere are left out, and the app says which.

</details>

<details>
<summary><b>Game servers</b>: over a hundred games through LinuxGSM, Minecraft, and a Riftline relay for lower ping</summary>

<br>

- **Any of over a hundred dedicated servers, through [LinuxGSM](https://linuxgsm.com)**: Valheim, Counter-Strike 2, Rust, Palworld, Project Zomboid, Satisfactory, Factorio, ARK, Garry's Mod, Team Fortress 2, Luanti and more, picked from a searchable list. LinuxGSM downloads the game and keeps it up to date. Project OWN pins its image to a digest, waits for LinuxGSM's first start to finish, asks the game which ports it uses and opens exactly those in the firewall (closing them when it's removed). One of each game per server, since each has its own ports. The console sends commands to games that take them. Big games want 8 to 16 GB of memory and tens of GB of disk. Games that need a Steam account to download aren't offered.
- **Minecraft: Java Edition** (Paper, Vanilla or Fabric) and **Bedrock Edition**, from the app catalogue.
- Game servers have no site: players connect to the server's address and the game's port (25565 for Java, 19132 for Bedrock), which the firewall opens while the server exists.
- You pick the game mode, difficulty, memory, server name, version and who may join (only invited players, by default). You accept Minecraft's EULA when installing.
- **A console in the panel** takes commands such as `whitelist add`, `allowlist add` and `op`.
- Backed up daily by default; a Java server keeps running during its backup with saving paused, so nobody is disconnected.
- **Riftline relay**: lower, steadier ping in online games. [Riftline](https://github.com/zaimzamzuri/riftline), a free Windows app (`irm https://zaimzamzuri.my/riftline/win | iex`), sends a game's traffic through your server on a better path than your internet provider's. Install the relay with no settings and no licence; the panel opens UDP port 29870 and shows a **relay code** (`rift1:` with the server's address, port and key) to paste into Riftline, and shows it again from the Apps page when a friend needs it. It carries game packets only: a key is required, private addresses and ports below 1024 are refused, and each session is rate-limited. It runs as `nobody` with no privileges, in about 14 MB of memory, so it fits the smallest server. More, and running it without Project OWN: [riftline](riftline).

</details>

<details>
<summary><b>Remote access</b>: servers at home or in an office, with no port forwarding</summary>

<br>

- **Tailscale** joins the server to your own devices. The panel shows its private address with a QR code for your phone, and can hide the panel from the internet altogether. Your Tailscale devices are never banned by fail2ban.
- **Cloudflare Tunnel** puts sites online through your own domain without opening any ports. The tunnel token is kept in a root-only file.
- **Share links** give a site a temporary public address with a QR code, with no account needed. They stop after 24 hours.

</details>

<details>
<summary><b>Firewall and security tools</b>: closed by default, a firewall that can't lock you out, and optional guards</summary>

<br>

- **Firewall** (nftables). Everything is blocked except SSH, the panel and the ports your software needs, which open and close as you install and remove things.
  - If a change locks you out, it undoes itself after 90 seconds.
  - It works alongside the firewall rules some cloud images ship (Oracle Cloud's, for one), keeps ports your old firewall already opened, and says where to open ports in your cloud provider's own firewall.
  - The panel can be limited to chosen addresses, to Tailscale only, or to an SSH tunnel only (nobody on the internet even sees it). The panel refuses other addresses by itself too, even when another firewall is in charge.
  - **Check from the internet** asks a free outside service (check-host.net) to connect to each open port, to find a cloud provider's firewall or a home router that still blocks it.
- **fail2ban** bans addresses that keep guessing passwords on SSH, this panel's sign-in, WordPress and webmail logins, and mail. A first ban lasts an hour, longer each time the same address comes back (up to a week). The server itself, your Tailscale devices and the webmail app are never banned. A crafted username can't get someone else's address banned.
- **A security check-up** with Lynis: a score out of 100, warnings and suggestions, each linked to an explanation.
- **A malware scan** with ClamAV, for servers with 2 GB or more: it reads every site's files and lists anything that looks like malware, such as a PHP web shell. Its virus definitions update by themselves.
- The check-up and the scan can run every week at night. Doctor and the Dashboard show what they find.
- Read the [security model](#security-model) below, and [SECURITY.md](SECURITY.md) for all of it.

</details>

<details>
<summary><b>Moving in from cPanel</b>: sites, files, databases and email, with their passwords</summary>

<br>

- Upload a cPanel account backup (a full backup, or a cpmove file from WHM), see what's in it, choose, import.
- Each domain becomes a site with its files, keeping its PHP version where Project OWN offers it.
- Each database comes over with its users and their password hashes, so WordPress and similar apps keep working without changing their settings.
- With email installed, the email accounts come too, with their passwords (SHA512-CRYPT, SHA256-CRYPT and bcrypt keep working), their mail in every folder, size limits, and forwarders. An account with an older kind of hash gets a new password, shown once.
- The backup is unpacked as an unprivileged user, and nothing in it is trusted: every folder the import reads or copies from must be inside the backup with no link on the way.
- Imported sites get daily backups.

</details>

<details>
<summary><b>AI assistants (MCP)</b>: let Claude or another assistant look after the server with you</summary>

<br>

- Project OWN has an **MCP (Model Context Protocol) server**. Ask "why is my shop site showing error 500?": the assistant reads the site's logs, runs Doctor and explains the fix.
- **18 tools to look** (the server, Doctor, sites, a site's details, logs and what it uses, backups, deploys, databases, apps and their logs, email and the mail log, security, the firewall, the activity log, the email check, and long jobs) and **6 to change things** (back up a site or app, deploy, roll back, restart an app, get a certificate). Nothing that deletes or restores: those stay with people, in the panel.
- **Two ready-made prompts**: Troubleshoot a site, and Server check-up.
- **Through SSH**, `own mcp` looks at everything but changes nothing, unless you add `--allow-changes`; `--token-file` limits it to an API token's access. **Over HTTPS**, it uses an API token (never a browser session), and a token can be read-only.
- Each tool is a call to the panel's own API with the caller's access, so the same checks apply, and every change is in the activity log, marked "via MCP".
- **Project OWN sends nothing to any AI company itself.** You choose the assistant, and what it sees goes only to that assistant.
- How to connect one: [AI assistants](#connecting-an-ai-assistant) below.

</details>

<details>
<summary><b>People, the API, Doctor and updates</b>: teams, tokens, check-ups and one-click updates</summary>

<br>

- **People and access.** Owners, admins and members. A member sees only the sites you give them, at the level you give: manage, deploy or view. A site someone can't see answers "not found". Two-factor sign-in is required for owners and admins. A forgotten password (the only owner's included) comes back with `sudo own reset-password NAME` on the server: a one-time link, no email involved.
- **API.** Everything the panel does is available over a JSON API. Tokens can be limited to chosen sites, set to expire, and made read-only, and a token never has more access than the person who made it.
- **Activity log.** Who did what and when, from the panel, the API, the command line or an AI assistant, including refused attempts. Entries are only ever added, never changed.
- **Doctor.** A check-up of the server with the fix for each problem: supported system, DNS, certificates, disk, memory, swap, services, the firewall, other firewalls (UFW, cloud rules), the tunnel, never-run or failed backups, mail DNS, available updates, restarts needed for security updates, accounts without two-factor sign-in, sites that stop answering, and certificates whose renewal is failing.
- **Alerts.** Doctor looks every five minutes and tells you when something goes wrong (seen twice in a row, so a blip wakes no one), and again when it's fixed: by email (through the server's own email or an SMTP server), Discord, Slack, Telegram, ntfy or a JSON webhook. Webhook addresses are kept back on the page and out of every log, and go only to public HTTPS addresses.
- **Send logs to a log server.** All the server's logs, or only security (sign-ins, sudo, bans, the panel's activity log), to Graylog, Wazuh, Splunk or any syslog server, over TLS (with your own CA if needed), TCP or UDP, kept on the server while it's away.
- **Dashboard.** Memory and disk meters, your sites, and what needs attention.
- **Updates.** Update Project OWN from the panel, or with `sudo own update`. Each release is signed: the program checks the signature and then the download against the release's SHA-256 list, the new program must start before it's installed, the previous one is kept, and nobody is signed out. If the panel or the helper doesn't come up on the new release, the previous one puts itself back within minutes and the Dashboard says why. After an update the panel rewrites every site's web server settings once, so fixes reach existing sites.
- **Light and dark mode** follow your device.

</details>

<details>
<summary><b>Project OWN Desktop</b>: the same server on your own Windows PC or Mac, to build sites on or host them from</summary>

<br>

- **Project OWN itself, on your computer.** Project OWN Desktop runs this server, with its panel, on your PC or Mac, to build and test with exactly what your server runs: OpenLiteSpeed, PHP 8.1 to 8.5, MariaDB, Node.js, Python and the rest. It isn't [OWN DevKit](https://zaimzamzuri.my/own-devkit/): that's a separate, native program for Windows and Mac, for everyday development (your own stack of PHP, Node.js, Python and databases, side by side, portable), with no WSL and no virtual machine.
- **On Windows 10 and 11**, a small app, installed with one line in PowerShell, `irm https://zaimzamzuri.my/project-own/win | iex` (or [OwnDesktop.exe](https://github.com/zaimzamzuri/project-own/releases/latest), in each release). It runs Project OWN in WSL, Windows' built-in Linux.
- **On a Mac** with Apple silicon (M1 or newer) and macOS 13 or newer, a small app, installed with one line in Terminal, `curl -fsSL https://zaimzamzuri.my/project-own/mac | sh`, with no password asked. It runs Project OWN in a small Linux system of its own, made with the virtualization that's built into macOS.
- **Set up** does everything, in a few minutes. On Windows it turns on WSL if it's off (Windows asks once, then restarts) and installs Debian from Microsoft's WSL catalogue as its own system called `ProjectOWN`; on a Mac it downloads Debian's own image, checked against its SHA-512, and starts it. Then it runs Project OWN's installer with `--desktop`.
- **No passwords to remember, no certificate warning.** The panel only answers this computer, at `http://localhost:8443`, so it needs no setup link, certificate or two-factor sign-in; **Open panel** signs you in with a one-time link that works once, for two minutes.
- **Sites at `NAME.localhost`**, such as `http://shop.localhost`: browsers send every `.localhost` name to this computer, so there's no hosts file to edit. Share a site with a link or a tunnel, like on a server.
- **Sites folder** opens your sites' files: in File Explorer on Windows, or the file manager you've chosen, and in Finder on a Mac, as **Project OWN Sites** in your home folder. Edit them with the programs you have; the site shows a change at once.
- **Start, Stop** and a **Terminal** in its Linux; start with Windows, or when you log in to the Mac, if you like. It uses memory only while running, and on a Mac you choose how much it may use.
- **Light or dark**, as your computer is, or always one of them if you choose it under **Theme**.
- **Remove from this PC**, or **this Mac**, deletes it all, after asking twice.
- **Run the one line again to update the app.** On Windows your sites stay up meanwhile; on a Mac they come back by themselves, seconds later.
- If another web server on the computer already uses port 80 or 443, the app says so: stop it, or sites won't open at `NAME.localhost`.
- **Host sites from this PC or Mac.** An old Windows laptop, a spare PC or a Mac mini can be your server as it is, with nothing to wipe for Linux: tick the boxes that keep it awake and start Project OWN by itself, add your sites with their domains, and put them online with **Cloudflare Tunnel** from the panel's Remote access page, with no router settings. The panel stays on that computer only. **Host sites from this PC…** (or **this Mac…**) in the app walks through it.
- On a Linux desktop, the installer's `--desktop` option gives the same desktop mode without the app. Read [desktop/README.md](desktop/README.md) for more.

</details>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/readme/part-02-dark.svg">
  <img src=".github/readme/part-02-light.svg" width="830" alt="Part 02, Using it: one line, then the panel takes it from there.">
</picture>

## Using it

<details>
<summary><b>Requirements, and what's been tested</b></summary>

<br>

- A fresh install of Debian 12 or 13, or Ubuntu 22.04, 24.04 or 26.04, on amd64 or arm64
- Root access (sudo)
- 1 GB of memory or more (the installer adds swap on servers under 2 GB)
- Not OpenVZ (the firewall and other features don't work there); LXC works with limits

Apps need more, from a 512 MB server for Vaultwarden to 4 GB for Immich, and 0.3 to 5 GB of disk each.

**Tested so far:**

- Fresh installs of Debian 12, Debian 13, Ubuntu 22.04 and Ubuntu 24.04 (amd64, in WSL), with every live test passing on each, before every release.
- Ubuntu 26.04 too, since v0.20.0: every live suite passes there.
- The web server switch (OpenLiteSpeed to Nginx, to Apache and back) on Debian 12 and 13 and Ubuntu 22.04 and 24.04, and fresh installs with Nginx and with Apache.
- All the web apps installed, reached through their sites and removed on Ubuntu 24.04.
- Debian 13 in a machine limited to 1 GB of memory, plus 1 GB of swap as the installer adds on small servers: every live test passed, nothing ran out of memory, and with the WordPress set and a site installed, 345 MB was still free.
- A real 1 GB Oracle Cloud server (Ubuntu 24.04): installed and upgraded with the one-line installer, and the Riftline relay's live test passed there (14 MB of memory).
- arm64, on every push: on GitHub's arm64 machines, Ubuntu 22.04 and 24.04 and Debian 12 and 13, each in a fresh container with systemd, install and pass 24 live suites as root.
- Project OWN Desktop on Windows 11, and on an M1 Mac mini with 8 GB of memory: set up from nothing, a WordPress site made and signed in to, updated while running, and removed again.
- Tailscale and Cloudflare Tunnel with real accounts: the tunnel connects with its token as pasted, and a second machine on the tailnet reaches the panel while outside addresses are shut out.

**Not tested yet:**

- **A site at a public hostname through Cloudflare Tunnel.** The tunnel itself is tested with a real account; serving a site through it needs a hostname set up in Cloudflare, which the test skips when there's none.
- **Nginx and Apache on Ubuntu 26.04.** Not offered there yet: the PHP packages they use are signed with a key 26.04 refuses. OpenLiteSpeed works there, with every live suite passing.
- **A game through a Riftline relay across the internet.** The relay's live test speaks Riftline's protocol to it on every system and on the Oracle server, and carries real traffic to Google and back, but from the server itself. From a PC over the internet, it was stopped by Oracle's own cloud firewall, which needs UDP 29870 opened in the provider's console first, as the panel says.

</details>

<details id="install">
<summary><b>Install</b>: the one line, its options, and building from source</summary>

<br>

```sh
curl -fsSL https://zaimzamzuri.my/project-own/install | sudo bash
```

No curl on a minimal system? Run `apt install curl` first. If there's no sudo either, run the same line as root without `sudo`.

The installer:

1. checks the server
2. installs only what the panel itself needs
3. starts the panel
4. prints a one-time link (it works for 24 hours, once)

Open the link in your browser to finish setting up. On a cloud with a firewall of its own (Oracle, AWS, Google, Azure and others), it says where to open the panel's port there too. It's safe to run the installer again; it picks up where it stopped, or upgrades.

| Option | What it does |
|---|---|
| `--minimal` | Skip swap and automatic security updates (bare minimum) |
| `--port=PORT` | Panel port (default 8443) |
| `--version=VERSION` | Install a specific release, for example `v0.1.0` |
| `--binary=PATH` | Use a binary you built yourself |
| `--force` | Install even if another web server or panel is found |
| `--download-only=DIR` | Only download and check the program, for a server without internet access; then install there with `--binary` |
| `--proxy=URL` | Reach the internet through an HTTP proxy, such as `http://proxy.example.com:3128`: for apt, downloads, updates, offsite copies, alerts and Docker (`--proxy=off` to stop) |
| `--desktop` | For your own PC (what Project OWN Desktop uses in WSL): the panel answers only this machine, and you sign in with `sudo own desktop-link` |

Pass options after `bash -s --`, for example `curl -fsSL https://zaimzamzuri.my/project-own/install | sudo bash -s -- --minimal`.

The installer downloads the program from this repository's [releases](https://github.com/zaimzamzuri/project-own/releases), checks the release's signature, and checks the program against the release's signed SHA-256 list before installing it.

<details>
<summary><b>Check a release yourself</b></summary>

Every release from v0.21.1 on has `SHA256SUMS` and its signature, `SHA256SUMS.sig` (and `OwnDesktop.exe.sha256.sig` and `OwnDesktop-mac.zip.sha256.sig` for Project OWN Desktop), signed with the release key in [install/release-key.pem](install/release-key.pem):

```sh
curl -fsSLO https://zaimzamzuri.my/project-own/release-key.pem
openssl pkeyutl -verify -pubin -inkey release-key.pem -rawin -in SHA256SUMS -sigfile SHA256SUMS.sig
sha256sum --check --ignore-missing SHA256SUMS
```

The key's SHA-256 fingerprint is `585a65ee63d242b8f56385390d8c6aefa7f4f55e820606bd15caf059fa72201c` (`openssl pkey -pubin -in release-key.pem -outform DER | sha256sum`).

</details>

**Build from source** (Go 1.26 or later):

```sh
git clone https://github.com/zaimzamzuri/project-own.git && cd project-own
go build -trimpath -ldflags "-s -w" -o own ./cmd/own
sudo bash install/install.sh --binary=./own
```

</details>

<details>
<summary><b>On the server</b>: the <code>own</code> command</summary>

<br>

```text
sudo own status        the panel's address and the server's health
sudo own setup-link    a new one-time setup link, if the first one expired
sudo own desktop-link  on Project OWN Desktop: a one-time sign-in link
sudo own update        update to the latest release (or: sudo own update v0.2.0)
sudo own mcp           the MCP server for an AI assistant, over SSH (see below)
own version            the version
```

Run by systemd: `own panel` (the web panel, as the `own` user) and `own helper` (the privileged helper, as root). For debugging, `sudo own helper-run ACTION [JSON]` runs one helper action directly.

</details>

<details id="connecting-an-ai-assistant">
<summary><b>Connecting an AI assistant</b></summary>

<br>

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

</details>

<details>
<summary><b>The API</b>: every route, by area</summary>

<br>

Make a token under **API tokens** in the panel (read-only, if it only needs to look), then send it as a header:

```sh
curl -H "Authorization: Bearer own_..." https://your-server:8443/api/sites
```

| Area | Routes |
|---|---|
| Sites | `/api/sites` and `/api/sites/{id}` (list, add, change, delete), plus `/ssl`, `/backups`, `/restore`, `/backup-plan`, `/deploy`, `/sftp`, `/share` and `/app` under a site |
| Logs | `GET /api/sites/{id}/logs?log=error` (or `php`, `access`, `app`) and `&lines=` up to 1000 |
| MCP | `POST /api/mcp`: the MCP server, for AI assistants (one JSON-RPC message per request) |
| App sites (Node.js, Python, Ruby and the rest) | `GET`/`PUT /api/sites/{id}/app` (status, start command), `POST /api/sites/{id}/app/restart` and `/stop`, `GET /api/sites/{id}/app/logs`, `GET`/`PUT /api/sites/{id}/app/env` (settings) |
| Deploys | `POST /api/sites/{id}/deploy` deploys (a deploy-level token is enough, for CI); `/deploy/rollback`; webhooks arrive at `/api/hooks/deploy/{id}` |
| Apps | `GET /api/apps` lists the catalogue and what's installed; `POST /api/apps` installs; `POST /api/apps/{id}/update` updates to the newest version; `POST /api/apps/{id}/command` sends a command to a game server's console; `GET /api/apps/{id}/relay-code` shows a Riftline relay's code again; `POST /api/apps` with `"name": "custom"` and a `custom` compose file installs your own app; `GET /api/apps/community` lists the community catalogue; `GET /api/runtimes` lists the kinds of app sites and their versions, `GET /api/runtimes/here` the ones on this server, and `POST /api/runtimes/update` updates one; `GET /api/phpapps` and `POST /api/sites/{id}/phpapp` for one-click PHP apps, `GET /api/sites/{id}/phpapp` says which version runs, and `POST /api/sites/{id}/phpapp/update` updates it (Venturi); `POST /api/balancers/probe` tests backends; `GET`/`PUT /api/sites/{id}/balancer` and `POST /api/sites/{id}/balancer/check` for a load balancer (add one with `POST /api/sites` and `"kind": "balancer"`); `GET`/`POST /api/sites/{id}/optimize` for a PHP site's Optimize card (`{"item": "wp-cache", "on": true}`, or `{"recommended": true}`); `/api/apps/{id}/backups`, `/restore` and `/backup-plan` for its backups; `DELETE /api/apps/{id}` removes (add `?deleteData=1` to delete its data too); `/api/apps/{id}/logs` |
| Backups | `/api/sites/{id}/backups` for one site; `GET`/`PUT`/`DELETE /api/backups/offsite` for offsite copies (with how protected S3 copies are), `POST /api/backups/offsite/copy` to copy now; `GET /api/backups/kit` (owners only) for the recovery kit; `POST /api/backups/recover` brings sites back from a kit (`at`: as they were then) |
| Preview and logs | `POST /api/sites/{id}/preview`, `PUT /api/settings/preview`; `GET`/`PUT`/`DELETE /api/syslog`, `POST /api/syslog/test` |
| Limits | `GET`/`PUT /api/sites/{id}/limits` (CPU, memory, processes, PHP requests at once), `GET /api/usage` for every site's use |
| Import | `POST /api/import/cpanel` uploads an account backup (the file as the request body); `POST /api/import/cpanel/{id}/inspect` looks inside it; `POST /api/import/cpanel/{id}/run` imports the chosen domains and databases; `DELETE /api/import/cpanel/{id}` throws it away |
| Bin | `/api/bin` |
| Databases | `/api/databases` |
| Email | `GET /api/mail` (domains, mailboxes, forwards, DNS records, spam filter, webmail); `POST /api/mail/domains` turns email on for a site, `DELETE /api/mail/domains/{domain}` off (`?deleteMail=1` deletes its mail too); `GET /api/mail/domains/{domain}/dns` checks its DNS; `/api/mail/mailboxes` and `/api/mail/mailboxes/{address}` (add, new password, size limit, delete); `/api/mail/aliases`; `GET /api/mail/log?domain=` |
| People and tokens | `/api/users`, `/api/tokens` |
| Server | `/api/packages` (`/install`, `/remove`), `/api/firewall`, `/api/remote`, `/api/doctor`, `/api/update`, `/api/audit` |
| Security | `GET /api/security`; `POST /api/security/audit` runs the check-up and `POST /api/security/scan` the malware scan (each returns a job); `PUT /api/security/settings` turns weekly checks on or off; `POST /api/security/unban` |
| Jobs | `/api/jobs/{id}`: long tasks return a job id to follow here |

A token never has more access than the person who made it.

</details>

<details>
<summary><b>Where things live on the server</b>, and how to leave</summary>

<br>

| Path | What's there |
|---|---|
| `/usr/local/bin/own` | The program: panel, helper and command line in one |
| `/var/lib/own` | The panel's state (one JSON file), sessions (hashes only) and the activity log |
| `/srv/own/sites/DOMAIN` | Each site's files, owned by its own Linux user |
| `/srv/own/apps/ID` | Each app's compose file, secrets (root only) and data |
| `/etc/own/app-list.txt`, `app-list.json` | The newest signed list of apps' versions, and [your own](https://zaimzamzuri.my/project-own/docs/apps.html#own-versions) if you write one |
| `/etc/own/ssl/DOMAIN` | Certificates |
| `/var/backups/own/ID` | Each site's encrypted backup repository; keys in `/etc/own/backup-keys` (root only) |
| `/var/vmail/DOMAIN` | Mail, owned by the `vmail` user |
| `/run/own` | The sockets between the panel, the helper and the root command line |

**Leaving is easy.** Everything else is plain OpenLiteSpeed, PHP, MariaDB, Postfix and Dovecot configuration. To remove the panel and keep your sites running:

```sh
sudo systemctl disable --now own-panel own-helper
sudo rm /usr/local/bin/own /etc/systemd/system/own-panel.service /etc/systemd/system/own-helper.service /etc/tmpfiles.d/own.conf
sudo rm -r /var/lib/own   # the panel's own state; only once you're sure
```

</details>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/readme/part-03-dark.svg">
  <img src=".github/readme/part-03-light.svg" width="830" alt="Part 03, Under the hood: two small programs. Plain Linux underneath.">
</picture>

## Under the hood

<details>
<summary><b>How it works</b>: two processes, least privilege</summary>

<br>

```text
browser / API client / AI assistant
        │  HTTPS :8443
        ▼
  own panel   (user "own", no privileges, hardened systemd unit)
        │  Unix socket /run/own/helper.sock (checked with SO_PEERCRED)
        ▼
  own helper  (root, a fixed list of actions, every argument validated)
        │
        ├── OpenLiteSpeed config, generated in full and checked before reload
        ├── apt, MariaDB, restic and rclone, nftables, Let's Encrypt
        ├── Postfix, Dovecot, OpenDKIM and Rspamd
        ├── Tailscale and Cloudflare Tunnel
        ├── Docker Compose, for apps from the catalogue (on 127.0.0.1 only)
        └── site users, folders, systemd services and certificates
```

- The panel and the helper are one Go binary with no outside services. The panel's state is a single JSON file in `/var/lib/own`.
- The panel never runs commands itself. It asks the helper, which only knows a fixed set of actions. The helper runs programs directly with separate arguments, never through a shell, and caps their output.
- Generated configuration (OpenLiteSpeed, Postfix, Dovecot, the firewall) is written in full from the panel's state and checked before each reload. If anything fails, the previous files come back.
- Long tasks (installs, backups, deploys) run as background jobs whose progress the panel shows live.
- The interface is plain JavaScript with no outside libraries, served by the panel itself.
- Everything is plain Debian or Ubuntu with standard config files. Remove the panel and your sites keep running.

</details>

<details id="security-model">
<summary><b>Security model</b>: the short version of SECURITY.md</summary>

<br>

- **Least privilege.** The panel runs as its own unprivileged user in a restricted systemd unit (no capabilities, read-only system, private /tmp, limited system calls, a 300 MB memory cap). Only the helper runs as root, and it accepts only its fixed actions, only from the panel's user.
- **Sign-in.** Argon2id password hashes, 12 characters or more; two-factor sign-in required for owners and admins; repeated wrong passwords slowed down; `HttpOnly`, `SameSite=Strict` cookies that expire after 2 hours idle or 24 hours in total; a CSRF token on every change. Sessions survive a restart, stored as hashes only.
- **Access control.** Roles, per-site levels, hashed API tokens limited to sites, expiring or read-only, and an append-only activity log that includes refused attempts.
- **The browser side.** A strict Content-Security-Policy with no inline scripts or styles, `X-Frame-Options: DENY`, and all text placed with `textContent`, never `innerHTML`.
- **Sites kept apart.** Each site its own Linux user, PHP limited to its folder, its own database user, logs read without following links.
- **Deploys and SFTP** run as the site's user, never root; webhooks must be signed; SFTP is files only.
- **Updates** only from this project's releases, signed, and checked against their signed SHA-256 lists. The list of apps' versions is signed too, with a key of its own, and can only name each app's official downloads.
- **Imports** trust nothing in an uploaded backup: unpacked unprivileged, no links followed.

Found a problem? Please report it privately: [SECURITY.md](SECURITY.md) says how.

</details>

<details>
<summary><b>Measured resource use</b></summary>

<br>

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
| Spam filter (Rspamd), if you install it | 99 to 116 MB, one process of each kind, plus 4 to 5 MB for what it learns |
| Docker, once you add an app (dockerd and containerd) | 145 MB, plus about 15 MB per running app |

The panel's goal is 30 MB.

On a real 1 GB Oracle Cloud server with the WordPress set and one site, everything in use (including the cloud provider's own agents) came to 335 MB, leaving 617 MB free.

</details>

<details>
<summary><b>Building and testing</b></summary>

<br>

```sh
go vet ./...
go test ./...
```

The unit tests cover:

- validation, password hashing, two-factor codes and tokens
- the state store, sessions and the activity log
- the web server, firewall and mail config generators
- the app catalogue (every app renders, binds to 127.0.0.1, uses a pinned image)
- the cPanel backup reader
- the panel's API and permissions, using a fake helper

Every push and pull request runs them on GitHub, along with a build for amd64 and arm64, the unit tests on arm64 under emulation, shellcheck on the installer and the live tests, and a syntax check of the panel's script.

Live tests on a real server, on fresh installs of each of the five systems (Debian 12 and 13, Ubuntu 22.04, 24.04 and 26.04), and with every push on four systems on arm64 (Ubuntu 22.04 and 24.04, Debian 12 and 13):

| Suite | What it covers |
|---|---|
| `e2e` | A fresh install end to end: setup link, owner, two-factor, presets, sites, firewall |
| `helpers` | Sites, databases, backups and restores, straight through the helper |
| `security`, `fw` | fail2ban, the check-up, the malware scan; the firewall and its undo |
| `sftp`, `deploy` | SFTP sign-ins; Git deploys, webhooks and rollback |
| `apps`, `appbackup`, `games`, `relay` | App installs, backups, updates from an older version, and one that doesn't run going back by itself; Minecraft servers; the Riftline relay, with real traffic through it |
| `lgsm`, `custom` | A LinuxGSM game (Luanti) with its ports read and opened; your own compose files and a community app, served through their sites, and compose files that ask for too much refused |
| `workers`, `phpapps` | A Bun worker with no website, an older Node.js 22 updated under a running site, then switched to 24, Python 3.13; WordPress, Joomla, MediaWiki, Nextcloud and Venturi installed for real (Venturi's owner signed in, its jobs timer run, a staging copy and a push back each keeping their own address), an older Venturi shop with a month of orders updated while visitors come, and new versions that don't work going back, Drupal and Matomo ready to finish, with no password in the process list |
| `optimize` | OPcache, upload limits and session clean-up in a real site; a tuned WordPress whose page cache hits and whose background-jobs timer runs; XML-RPC refused and back; timers following their site into the bin and back |
| `balancer` | Backends tested (a dead one explained, another app and its sessions noticed), a balancer built, 30 visits shared between two real backends, the proof and its failover drill, a backend killed while visitors still get in, Doctor's advice, backends changed |
| `offsite` | Offsite copies and bringing sites back from a recovery kit |
| `runtimes` | App sites (Node.js, Python, Ruby and the rest) |
| `cpanel` | Importing a cPanel backup, email included, and backups with links that point outside |
| `mcp` | The MCP server and its permissions |
| `mail`, `spam` | Real mail in and out, DKIM, IMAP, quotas, fail2ban; the spam filter and webmail |
| `rails` | A `rails new` app deployed from a private repository over SSH: gems without the development and test groups, assets precompiled, its SQLite database kept between deploys |
| `dbsync` | A database downloaded and a dump loaded in its place (the old one kept), hostile dumps refused, kept files such as `.env` written as the site's user |
| `pg` | PostgreSQL: installed and locked down, a role per database, dumps and hostile loads, a new password, backups restored with their role and password |
| `staging` | Staging copies of a WordPress site and a PostgreSQL one, pushed back with a safety snapshot, and a failed push undone |
| `alerts` | Alerts to a real ntfy topic: a site that goes down and comes back, a stopped service, a webhook aimed inside the server refused |
| `tasks` | Scheduled tasks that really run as the site's user in its sandbox, failures shown, into the bin and back |
| `limits` | A site's PHP, tasks and app in its own slice; a busy page held to a quarter of a core, a page wanting 300 MB stopped at 128 MB, Doctor told |
| `mirror` | A copy of the backups fetched with a read-only token (each file checked, in parts too, opened with the kit's key), and a lost site brought back from it with no offsite copies |
| `syslog` | Logs to stand-in log servers: everything over TCP (the activity log among it, each line once), only security over UDP, and TLS with a CA of its own |
| `preview` | A site at its sslip.io preview address (public DNS checked), then under its own wildcard domain, then off |
| `proxy` | Installed again behind Squid with every other way out blocked: apt, the update check, a package and Docker all get through, and `--proxy=off` undoes it |
| `locked` | Offsite copies in a real Backblaze B2 bucket with Object Lock: the server's own key can't delete them, and the site comes back as it was before |
| `update`, `remote`, `audit` | Updating, remote access, the activity log |

They're in [test/live](test/live). Read its README first: they change the server they run on.

</details>

<details>
<summary><b>Releases and history</b></summary>

<br>

Pushing a tag such as `v0.1.0` runs the [release workflow](.github/workflows/release.yml). It tests, builds the program for amd64 and arm64, signs its SHA-256 list with the release key (a repository secret, `RELEASE_SIGNING_KEY`), publishes them with the installer, then updates the website so the install line serves the new version.

The versions of other people's software have a [workflow of their own](.github/workflows/app-list.yml), four times a day: it looks for new ones, tries each on a fresh server and publishes the signed list as the [app-list](https://github.com/zaimzamzuri/project-own/releases/tag/app-list) release, which servers fetch.

| Version | Date | What it brought |
|---|---|---|
| v0.33.0 to v0.33.2 | 2026-12-23 | New versions of apps, PHP apps and languages without waiting for a new Project OWN, each tried on a fresh server first; an **Update** button for Venturi shops and for languages; app updates that undo themselves; a panel that fits a phone; the spam filter fixed on Ubuntu 22.04 on ARM; letters outside English and emoji right in a database you upload; backups that go on after one was cut short |
| v0.32.0 | 2026-12-23 | Project OWN Desktop for Mac, and light and dark for both apps; WordPress and apps at `NAME.localhost` open with no certificate warning; the Windows app updates with its sites still running |
| v0.31.0 to v0.31.2 | 2026-12-05 to 2026-12-22 | Venturi (sales funnels and checkout) as a one-click PHP app, its jobs every minute, staging copies with their own address; OpenLiteSpeed reads a staging copy's `.htaccess` at once; Venturi 0.12.0 with a security fix ([update shops you already have](https://zaimzamzuri.my/project-own/docs/apps.html#update-venturi)), and the newest WordPress, Joomla, MediaWiki, Nextcloud, Drupal 11 and Matomo |
| v0.27.0 to v0.30.1 | 2026-12-02 to 2026-12-03 | Site limits, panel access through an SSH tunnel only, `own reset-password`, locked offsite copies, installs through a proxy; syslog and previews; a copy of the backups on your own PC; an update that doesn't work is undone by itself, limits for catalogue apps; Debian on arm64 tested on every change |
| v0.21.0 to v0.26.0 | 2026-12-01 to 2026-12-02 | Nginx or Apache as choices beside OpenLiteSpeed; signed releases; OpenLiteSpeed picks up new `.htaccess` rules by itself; hosting from your own PC with Project OWN Desktop; Rails apps deploy from Git as they are; database download and load, and kept files from the panel; PostgreSQL beside MariaDB; staging copies; alerts and scheduled tasks |
| v0.20.0 | 2026-12-01 | Ubuntu 26.04, a spam filter that learns, Ruby apps, documentation on the website, a new mark; a security fix for hidden files |
| v0.19.0 to v0.19.1 | 2026-11-30 | Load balancers with a guided builder; ARM live tests on every change |
| v0.18.0 | 2026-11-30 | Optimize: tune-ups for PHP apps, OPcache, MariaDB and Valkey |
| v0.17.0 | 2026-11-30 | Game servers, your own and community Docker apps, runtimes, one-click PHP apps |
| v0.16.0 | 2026-11-30 | The relay becomes Riftline's, with its own app, site and one-line installers |
| v0.15.0 | 2026-11-30 | A relay for lower ping in online games |
| v0.14.0 | 2026-11-30 | Project OWN Desktop for Windows, and desktop mode |
| v0.13.0 | 2026-11-30 | A spam filter (Rspamd) and webmail (Roundcube); a new website and README |
| v0.12.0 | 2026-11-30 | cPanel imports bring email; a security fix for links in imported backups |
| v0.11.0 | 2026-11-30 | Email: mailboxes, forwards, DKIM, DNS checks |
| v0.10.0 | 2026-11-30 | AI assistants through MCP, read-only tokens, site logs |
| v0.9.0 | 2026-11-30 | Moving in from cPanel |
| v0.8.0 | 2026-11-30 | Backups of apps and game servers |
| v0.7.0 | 2026-11-30 | Minecraft servers |
| v0.6.0 | 2026-11-29 | Node.js and Python apps |
| v0.5.0 | 2026-11-29 | Offsite backups and the recovery kit |
| v0.4.0 | 2026-11-29 | Security check-up (Lynis) and malware scan (ClamAV) |
| v0.3.0 | 2026-11-29 | The app catalogue |
| v0.2.0 to v0.2.2 | 2026-11-29 | Deploy from Git, SFTP, fail2ban, panel updates; fixes from a real cloud server |
| v0.1.0 to v0.1.2 | 2026-11-29 | The first public beta; installer and cloud-firewall fixes |

Every change, and how the project got here, is in the [changelog](CHANGELOG.md).

</details>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/readme/part-04-dark.svg">
  <img src=".github/readme/part-04-light.svg" width="830" alt="Part 04, The project: your server. Your stack. Your call.">
</picture>

## The project

<details>
<summary><b>What's next</b></summary>

<br>

- **OWN DevKit**, now out ([website](https://zaimzamzuri.my/own-devkit/), [repository](https://github.com/zaimzamzuri/own-devkit)): your own dev stack on Windows or a Mac, set up your way and carried anywhere. PHP, Node.js, Python, databases and more from official builds, portable or installed, several versions side by side, only what you pick. It's a separate program from Project OWN Desktop, which runs this server itself on your computer.
- An outside security review

</details>

<details>
<summary><b>Questions people ask</b></summary>

<br>

**Is it really free?** Yes, every feature, forever. There's no paid tier and no licence key. It's AGPL-3.0, so it stays open.

**What happens if the project stops?** Your server is plain Debian or Ubuntu with standard config files. Your sites keep running without the panel, and anyone can carry the code on.

**Does it send anything anywhere?** No telemetry, no account, no tracking. It contacts GitHub to look for newer versions when you ask, when you install or update an app, or daily if you turn that on; Let's Encrypt for certificates; and the package repositories you install from.

**Can I run it at home, behind my router?** Yes. Tailscale reaches it from your own devices, Cloudflare Tunnel puts sites online without opening ports, and share links work with no account at all.

**Can I use it on a server that already has sites?** It's meant for a fresh server. The installer stops if it finds another web server or panel (`--force` overrides that, at your own risk). To move from cPanel, import the account backup instead.

**Does the AI see my data?** Only if you connect an assistant, and then only what you let it: by default it can look but not change. Project OWN itself never talks to any AI company.

**Is it production-ready?** Not yet. It's an early beta without an outside security review. Try it on a spare machine first.

</details>

<details>
<summary><b>Principles</b></summary>

<br>

1. **Free forever, every feature.** No paid tier, no licence keys.
2. **Open source, and it stays open.** AGPL-3.0.
3. **Yours, not ours.** No account, no tracking, no phoning home.
4. **No lock-in.** Plain Debian or Ubuntu with standard config files.
5. **Built for cheap servers.** Small, and nothing runs that you didn't pick.
6. **Guided, not overwhelming.** One step at a time, in plain words.

</details>

<details>
<summary><b>Contributing</b></summary>

<br>

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) first. Every commit needs a sign-off under the [Developer Certificate of Origin](DCO) (`git commit -s`). There's no contributor licence agreement. Security problems go privately through [SECURITY.md](SECURITY.md), not in public issues.

</details>

## License

Project OWN is licensed under the [GNU Affero General Public License v3.0](LICENSE). If you run a changed version as a service for others, you must offer them its source.

It uses a few Go libraries under BSD licences; see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). The software it installs (OpenLiteSpeed, PHP, MariaDB, Valkey or Redis, Postfix, Dovecot, OpenDKIM, Rspamd, restic, rclone, Tailscale, cloudflared, Docker and the apps) comes from those projects' own packages under their own licences. It isn't bundled.
