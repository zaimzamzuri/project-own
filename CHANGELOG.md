# Changelog

What changed in each release, newest first. The development history at the end records how the project got here.

## v0.33.2 (2026-12-23)

**Fixed**
- **Backups go on after one was cut short.** Old backups are cleaned up after a new one, and a site's backups are locked for those moments. If the server restarted or lost power just then, the lock stayed, and from then on every backup, clean-up and restore of that site or app failed with "repository is already locked", until somebody took the lock away by hand. Now a lock that nobody holds any more is taken away, and the work goes on. **If backups of yours stopped with that message, they work again by themselves after the update**; nothing in them was lost.
- The list of a site's backups is there while old ones are cleaned up. It could show the same message for a moment.

## v0.33.1 (2026-12-23)

**Fixed**
- **Letters outside English, curly quotes and emoji in a database you upload.** A `.sql` file that doesn't say it's UTF-8 was read as Latin-1, so `Größe` arrived as `GrÃ¶ÃŸe`. The databases that OWN DevKit sends for WordPress sites are such files. They're read as UTF-8 now. If a site of yours shows such letters, send its database again (it replaces the one on the server). Backups, restores, staging copies and files exported by MariaDB itself say what they are, and weren't affected.

## v0.33.0 (2026-12-23)

**Added**
- **New versions of apps, without waiting for a new Project OWN.** The versions of everything other people make (the app catalogue, the one-click PHP apps, and Node.js, Python, Ruby, Go, Java, Bun and Deno) now have a list of their own. Four times a day, a [public workflow](https://github.com/zaimzamzuri/project-own/blob/main/.github/workflows/app-list.yml) looks for new ones. Each waits two days, then it's installed on a fresh server and updated to from the version before it, and only what works is listed. The list is signed: your server checks the signature, and nothing updates by itself. [How it works](https://zaimzamzuri.my/project-own/docs/apps.html#versions).
- **An Update button for Venturi**, on the shop's site. A safety snapshot is taken first, the new files go in all at once while the shop stays open, and if it doesn't work afterwards, the files from before come back by themselves with every order kept. Doctor says when a new version is out, and when the one a shop runs has a known security problem. **If your shop's Venturi is older than 0.11.3, update it now.**
- **Updates for languages**, under Packages: every Node.js, Python or other version your sites' apps run on, with the newer one there is. The apps restart on it, and go back if one of them doesn't start.
- **Your own versions.** A list of your own, `/etc/own/app-list.json`, goes over the published one: keep an app at the version it has, take another one, or download from a mirror of yours. [How to write it](https://zaimzamzuri.my/project-own/docs/apps.html#own-versions).

**Changed**
- **Updating a Docker app is safer.** A safety copy goes to the app's backups first, if there's room for one, and if the new version doesn't run, the app goes back by itself to the version and the data it had. Before, a version that didn't run stayed in place. An app that keeps stopping as it starts is noticed within a few minutes.
- The Apps page has a **Check for updates** button, and shows the version each app really runs.
- **The panel fits a phone.** Lists such as your sites, apps and databases show as rows you can read and tap, instead of running off the screen, and the menu starts at the page you're on.
- The Activity page says what was done in plain words for every action. Many showed a code name, such as `staging.push`.
- Green text is a little darker in the light theme, so it's easier to read on its green background.
- Safety copies are called "safety copy" in a site's or an app's backups. They said "before a restore", but updates take them too.
- Project OWN also asks GitHub for the list of versions when you install or update an app (at most every ten minutes), not only when you check for updates. Nothing about your server is sent.

**Fixed**
- **The spam filter on Ubuntu 22.04 on ARM servers** let some mail from outside through without checking it: its Rspamd (2.7) crashed on it. No mail was lost. The cause is the compiler inside its Lua engine (LuaJIT), which makes wrong code on ARM in the version Ubuntu 22.04 has. It's switched off there now, and your server applies that by itself after the update.
- **Installing Nextcloud while the server was installing its automatic security updates** failed with a message about `tar`. It waits for them now.
- **A site's app that kept stopping could be called running.** An app that stops is started again every 3 seconds. If Project OWN looked just then, after a deploy, the broken version stayed in place instead of the one that worked coming back. It watches for longer now, and isn't fooled by that moment.

## v0.32.0 (2026-12-23)

**Added**
- **Project OWN Desktop for Mac**, for Macs with Apple silicon (M1 or newer) and macOS 13 or newer. One line in Terminal, `curl -fsSL https://zaimzamzuri.my/project-own/mac | sh`, then **Set up**: the same panel, OpenLiteSpeed, PHP, databases and apps as on a server, on your own Mac, in a few minutes. It asks for no password and needs nothing else installed: it runs Debian's own image with the virtualization that's built into macOS.
  - Sites open at `http://NAME.localhost`, and their files show up in Finder as **Project OWN Sites**, in your home folder. A change shows on the site at once.
  - Only that Mac can reach the panel and the sites; other computers on your network can't, until you share one.
  - **Open at login** and **Keep this Mac awake while it runs** make a Mac mini a host for real sites, online through Cloudflare Tunnel with no router settings.
  - You choose how much memory it may use. **Stop** gives it all back, and **Remove from this Mac** deletes everything.
  - The one line updates the app too, and sites that were running come back by themselves. The app is one Swift file with no dependencies, built on GitHub's machines and signed with the release key like the other downloads.
- **Light and dark for Project OWN Desktop**, on Windows and on the Mac. **Theme**, at the top of the window, is **Automatic** (as your computer is, and it changes along), **Light** or **Dark**. The Windows app was always light before.
- **The one-line Windows installer updates an open app**, and your sites stay up meanwhile. Before, it asked you to quit the app first.

**Changed**
- Setting up on a desktop is shorter: pick a starting set, and you're in. The step about the firewall is gone, as only that computer can reach Project OWN (the firewall still goes on).
- The panel says "this PC" or "this Mac" where it said "this server", and leaves out the advice about DNS and certificates for `.localhost` sites, which need neither.
- Windows app: opening it when it's already open shows its window instead of a message; **Sites folder** opens in the file manager you've chosen, not always in File Explorer; the orange is a little darker, so its text is easier to read.

**Fixed**
- **WordPress and other apps at a `NAME.localhost` address** were told their address was `https://`, so signing in to WordPress started with a certificate warning. They get plain `http://` there now, which browsers trust on your own computer. A one-click WordPress from before is put right by itself after the update.
- Windows app: on a PC where WSL is off, **Set up** asked whether to turn it on, and then did nothing. It turns it on now.
- Windows app: removing it said "Your sites and data stay where they are" just before deleting them.

**Tests**
- The Mac app on an M1 Mac mini with 8 GB of memory: from nothing to the panel in 78 seconds, a WordPress site made and signed in to by clicks, files edited in the sites folder, Stop and Start (sites back in under 10 seconds), quitting with a file open, a crash, an update while running, a second copy, starting at login, and Remove. From another computer on the same network, the panel can't be reached and the sites' ports hang up.
- The Windows app on Windows 11: installed with the one line, set up in under 2 minutes, WordPress signed in to with no warning, every button and tick box, updates while running (the panel answered every request during them), and Remove; light, dark, and Windows changing between them while it's open. The step that turns on WSL was tried with a stand-in for Windows' own command.
- The live suites on arm64 now run in fresh containers of all four systems. GitHub's own machines sometimes have a proxy on port 443, which the installer rightly refuses to share.

## v0.31.2 (2026-12-22)

**Security**
- **Venturi 0.12.0** for new shops. Every Venturi before 0.11.3 has a security problem: after paying, the address a buyer returned to ended in a short code that could be guessed, so someone could open another buyer's order. **Updating Project OWN doesn't change a shop you already have**: its files are yours. [Update it now](https://zaimzamzuri.my/project-own/docs/apps.html#update-venturi); it takes a few minutes, and your settings, orders and pictures stay.

**Added**
- **Project OWN Desktop installs with one line**, in PowerShell: `irm https://zaimzamzuri.my/project-own/win | iex`. It's checked against the release's SHA-256, needs no administrator rights, goes in the Start menu, and comes off again in Windows' Settings › Apps. The README and the website now say at the top that Project OWN runs on your Windows PC too.

**Changed**
- One-click PHP apps install their newest versions: WordPress 7.2, Joomla 6.2.2, MediaWiki 1.47.1 (which needs PHP 8.3), Nextcloud 35.0.4, Drupal 11.5.1, Matomo 6.0.1. Drupal stays on 11: Drupal 12 needs PHP 8.5 and lays its files out differently.
- App sites set up from now on get Node.js 22.24.0 and 24.24.0, Go 1.26.12 and 1.27.5, Python 3.14.11, Bun 1.5.0 and Deno 2.9.9. One you already have keeps its build until you change its version or start command.

**Fixed**
- A one-click site's card said its app "keeps its own files up to date". WordPress, Joomla, Nextcloud and Matomo do, from their own admin pages; MediaWiki, Drupal and Venturi don't. Their card now says so and links to the steps, and the guide has them for Venturi.

**Tests**
- A shop that Project OWN 0.31.1 installed with Venturi 0.8.1 (644 orders, 1,160 customers, 11 pictures), brought up to date with the guide's own lines on a fresh Debian 13: its pages, sign-in, settings and pictures stay, every order is unchanged, and a new order goes through.
- On amd64, fresh Debian 13 and Ubuntu 24.04: the main test, the one-click PHP apps, staging copies and workers, and Optimize on Ubuntu 24.04.
- On arm64, all 24 live suites: Ubuntu 22.04 and 24.04, Debian 12 and 13.
- The one-line Windows installer: a first install, an update over itself, a changed download (refused) and removing it again.
- wp-cli 3 prints `true` where wp-cli 2 printed `1`; the Optimize test reads both.

## v0.31.1 (2026-12-05)

**Changed**
- **Venturi 0.8.1** for new installs. Its Today page now says when receipts and other emails don't go out, and why. A new server usually has no mail program, so PHP's `mail()` can't send: give Venturi an email service's SMTP in its *Settings > Email*. A shop installed before this updates by replacing its files (keep `config.php`, `storage/` and `public/media/`).

**Tests**
- On a real server, an Oracle Cloud VM (Ubuntu 24.04, 2 shared vCPUs, 1 GB RAM):
  - The one-line installer updated an early development build of Project OWN in place to v0.31.0, its signature and checksum checked.
  - The Venturi app installed in 19 seconds: only `public/` served, its files the site's own user's, `config.php` readable by the site and the web server only, its jobs running every minute as the site's user.
  - In a browser: the owner signed in with the password the panel showed, set the shop up and published an order form; a buyer ordered with cash on delivery; the order was in Studio.
  - That server had no mail program, which is how Venturi 0.8.1's notice was found.

## v0.31.0 (2026-12-05)

**Added**
- **Venturi, one click away**: sales funnels and checkout (sales pages, order bumps and one-click upsells, cash on delivery and local payment methods, sales sent to Meta and TikTok ads), as a one-click PHP app. Its release zip is checked against a pinned SHA-256 like every app's, and Venturi's own command-line installer sets it up with its values on standard input. Its code, settings and orders go beside the public folder, out of the web server's reach; only its `public/` is served. Its owner signs in at `/studio/login` with the email given (the install form asks for the **Store name** and **Owner email**), with the password shown once.
- **Venturi's background jobs every minute**: emails, ad events, webhooks and reminders for unpaid orders, from a timer as the site's user, on from the start and on the site's Optimize card. Timers that run every minute start within 5 seconds of it (others still spread their start over 30 seconds or 5 minutes).
- **Staging copies of Venturi**: the copy's `config.php` points at its own database, and Venturi's own command gives the copy its address and publishes its pages again; a push gives the live shop its own address back. The copy notes that it keeps the live shop's payment keys and ad accounts.

**Fixed**
- A staging copy or a push on OpenLiteSpeed: the copied `.htaccess` rules (WordPress's pretty links, Venturi's pages) work as soon as it's done. Before, pages that need them answered "not found" for up to 15 seconds, until the .htaccess watcher's next look.

**Tests**
- `test-phpapps.sh` installs Venturi for real: where its files go and who owns them, what isn't served, its owner signing in with the password shown, its timer running as the site's user every minute, its Optimize card, a staging copy at its own address and a push back that restores the live shop's. Run with `e2e.sh` and `test-staging.sh` on Debian 13 and Ubuntu 24.04: all pass.
- Unit tests: placing an app's files (Venturi beside the public folder, refused if the site's folder already has one of its names, a download that isn't Venturi), Venturi's timer and Optimize items, its catalogue entry.
- The live tests look for generated tokens and passwords as plain text. A Vaultwarden admin token that began with `-` was read as an option to `grep`, so a check failed on one run in about 64; checks that something is *not* in a file could pass for the same reason without looking.

## v0.30.1 (2026-12-03)

**Fixed**
- An answer to a request sent over HTTP/2 while its body was still arriving could be lost: the panel answered, the server then reset the stream, and curl 7.88 (Debian 12) dropped the answer. It hit actions that start a job without reading what was sent (restarting an app, a deploy), now and then. The panel now reads what's left of a request (up to 1 MB) before it answers.

**Tests**
- Debian 12 and 13 on arm64 on every push: GitHub's arm64 machines boot them with systemd in a container with a network of its own, and the installer and the 24 live suites run inside, as they do on Ubuntu 22.04 and 24.04.
- New `test-remote-real.sh`: a real Cloudflare Tunnel (the token as pasted, a site at its public hostname when it has one) and a real tailnet (a second machine reaches the panel through it, and the panel limited to Tailscale shuts outside addresses out). The secrets come from the environment and are checked to stay out of logs and saved state.
- Live tests ask again when a restart answers with no job and wait for the site instead of a fixed pause; a site's scheduled task gets as long as the memory check before it; the update test says why GitHub can't be reached before it skips.

**Website**
- Tested: Debian on arm64 and Tailscale and Cloudflare Tunnel with real accounts moved to Also tested; the README no longer says Ubuntu 26.04 isn't supported.

## v0.30.0 (2026-12-02)

**Added**
- **An update that doesn't work is undone by itself.** After installing a release, the program it replaced (known to work) watches the new one from a unit of its own: if the panel or the helper doesn't come back on it, doesn't answer, or keeps stopping, it puts itself back and starts them again. A program that stops as soon as it starts is seen in seconds (systemd's restart count), anything else within three minutes. The Dashboard says **The update to vX was undone**, with why and what the panel and helper last wrote; Doctor lists it, the activity log has it, and it's always sent as an alert. The program that didn't work is kept as `own.failed`; `journalctl -t own-update-watch` has the watcher's own lines. While an update is being checked, another is refused. Applies to updates from this release on (the release you update from does the watching).
- **Limits for catalogue apps**: CPU, memory and processes, on the app's site, for all its containers together (the database too). Each app's containers now run in its site user's systemd slice, where site limits already apply (Docker's `cgroup_parent`, named in a compose file of Project OWN's next to the app's own), so the app's use is counted with its site's and Doctor's limit warnings cover it. Apps installed before move there with one restart when their limits are first saved, or at their next update.
- **Doctor warns about Docker ports open past the firewall.** Docker forwards a published port (`-p 8080:80`) to its container before the firewall looks, so a container you run yourself can be reached from the internet whatever the firewall says. Doctor names each one, unless the firewall opens that port too; Project OWN's own apps publish inside the server only.

**Fixed**
- Updating twice without a reboot could fail to schedule the restart (`own-update-restart` already loaded): each restart now has a unit of its own.
- The firewall page's SSH tunnel hint used the port and address the browser had, which through a tunnel or proxy pointed at localhost; it now gives the panel's own port and `you@your-server`.
- The Limits card's figures keep their unit in smaller type, so "56% of a core" no longer wraps in its tile.

**Website**
- New screenshots: a site's Limits card with what it uses, and the Firewall page with who can reach the panel.

**Tests**
- New `test-rollback.sh`: a program that answers `own version` but can't run the panel or the helper, put in place the way an update does it, is undone by itself in seconds (the previous program back, the failed one kept, why written down with the services' last lines, the panel, Doctor and the activity log saying so, still signed in); an update while one is checked is refused; an update that works is left alone and the note goes. `test-update.sh` now checks that a real update from GitHub is watched and left alone.
- New `test-applimits.sh`: Uptime Kuma's containers in its site's slice from the start (the app's compose file untouched), counted, limited to 512 MB, half a core and 256 processes, a process in it that grows past 512 MB stopped (or, on some kernels, held back at the 90% mark) while the app keeps answering, an app from before moved in by saving its limits, limits off; and Doctor naming a container published with `-p 18080:3001`, not one on 127.0.0.1.
- Unit tests: the watcher against a fake systemd (works, comes up late, never starts, systemd gives up, stops as soon as it starts, keeps restarting, still the old program, doesn't answer), the rollback and its note, the panel's notice, check, alert and dismissal; limits allowed on an app's site but not a plain proxy, the app's site user passed to the helper; published ports read from `docker inspect` and the ones past the firewall picked out.

## v0.29.0 (2026-12-02)

**Added**
- **A copy of the backups on your own PC or NAS, pulled from the server.** OWN DevKit (v0.19.0) keeps one: it asks the server for its backup stores every few hours and fetches what's new. The PC asks and the server answers, so it works behind a home router with nothing to open, and the server holds no key to the copy, so a break-in there can't delete it. Anything else can do the same with an API token of an owner or admin (read-only is enough): `GET /api/mirror` lists the stores, `/api/mirror/{id}/files` a store's files, `/api/mirror/{id}/file?path=` serves one, in parts when asked (`Range`). Only the stores' files are served (never their locks), encrypted as they are: their keys stay root's, and the recovery kit opens them. Each file is named after the SHA-256 of its contents, so a copy can check it. To serve them, the panel's group may now read the backup stores.
- **Bring sites back from a copy on your PC.** Put a site's folder from the copy in `/var/backups/own/` on the new server: **Bring sites back** lists it and brings it back with the recovery kit, with no offsite copies set up.

**Fixed**
- **A log server with its own CA, over TLS, on Ubuntu** (v0.28.0): AppArmor, which confines rsyslog on Ubuntu, kept it from reading the CA where Project OWN put it, so nothing was sent. The CA now goes in rsyslog's own folder, where it may read it. Found by the ARM live workflow (WSL has no AppArmor), where `test-syslog.sh` now passes 13/13 on Ubuntu 22.04 and 24.04.

**Changed**
- Each release now starts the upgrade test (from a dozen older releases, with the panel's own update) by itself.

**Tests**
- New `test-mirror.sh`: with a read-only token, the store and its files listed (locks left out), every file fetched whole with its SHA-256 its name, a file in parts, the copy opened by restic with the kit's key; keys and other paths not served, the keys still root's alone, a site user unable to read the stores; and, with no offsite copies, a lost site refused until its store is put back, then brought back from it. 15/15 on Debian 12 and 13 and Ubuntu 22.04, 24.04 and 26.04, and on ARM (Ubuntu 22.04 and 24.04).
- The upgrade workflow's first run: twelve older releases (v0.1.2, v0.3.0, v0.5.0, v0.8.0, v0.11.0, v0.14.0, v0.17.0, v0.20.0, v0.22.0, v0.24.0, v0.25.0 and v0.26.0), each installed and filled by its own tests on an ARM machine, upgraded to v0.27.0 by running its installer again: all twelve kept every site, database and backup, and their backups restore (v0.8.0's on a second try: its first machine had port 443 taken).
- Unit tests: the stores, files and parts served, and what isn't (locks, stray files, paths out of the store, members); recovery from a store on the server with no offsite copies, refused without one.

## v0.28.0 (2026-12-02)

**Added**
- **Send logs to a log server.** The Security page can send the server's logs to a log server (syslog), as offices and IT departments keep them, such as Graylog, Wazuh, Splunk or their own rsyslog: all the logs, or only security (SSH and other sign-ins, `sudo`, fail2ban's bans and the panel's activity log). Over TLS (the log server's certificate checked against public CAs, or your own CA's), TCP or UDP. rsyslog reads the system journal in a ruleset of its own, so each line goes out once whatever the system's own rsyslog settings do, and lines wait on the server (up to 200 MB) while the log server is away. **Send a test line** writes one to look for. The panel's activity log now goes to the system journal too, one line per entry. In the API: `/api/syslog`.
- **Preview addresses.** A site can also answer at an address of its own, over plain HTTP, to try it before its domain points at the server: `SITEID.A-B-C-D.sslip.io`, which sslip.io (a free public DNS service) sends to the server's public address, or a name under your own wildcard domain (a `*.preview.example.com` record), and then nothing goes through sslip.io. On the site's page; no certificate is asked for it. In the API: `POST /api/sites/{id}/preview`, `/api/settings/preview`.

**Tests**
- New `test-syslog.sh`, with stand-in log servers on the server itself: all the logs over TCP (a program's line, the activity log, each line once, the test line), only security over UDP (a sign-in line arrives, an ordinary one doesn't), and TLS to a log server whose certificate is from its own CA (the CA kept by the helper, not the panel; a wrong CA refused before anything changes); off. 13/13 on Debian 12 and 13 and Ubuntu 22.04, 24.04 and 26.04. On ARM (Ubuntu 24.04) 12/13: TLS to a log server with its own CA failed there, as AppArmor kept rsyslog from reading the CA (fixed in v0.29.0).
- New `test-preview.sh`: a site at its sslip.io preview address (and public DNS sending that name to the server's public address), then under its own wildcard domain (the old name answering no more), then off, the site still at its domain; no certificate asked for. 10/10 on Debian 12 and 13 and Ubuntu 22.04, 24.04 and 26.04, and on ARM (Ubuntu 24.04).
- Unit tests: syslog settings checked (host names that could break out of rsyslog's settings refused, a CA only for TLS and only certificates), rsyslog's settings for each way and choice; preview addresses made, checked (another site's refused) and given to OpenLiteSpeed, Nginx and Apache.

## v0.27.0 (2026-12-02)

**Added**
- **Limits for each site.** A site's page has **Limits**: the most CPU (100% is one core), memory and processes it may use, and how many PHP requests it serves at once (10 unless changed). They count everything the site runs together: its PHP, its app or worker, its background jobs and scheduled tasks, and its SFTP sessions, all of which now run in the site user's own systemd slice. Over its CPU share a site slows down instead of slowing the others; over its memory limit the kernel stops one of its own processes, never another site's, and a limited site can't spill into swap. Only owners and admins set them. In the API: `GET`/`PUT /api/sites/{id}/limits`.
  - **What each site uses**: the card shows CPU over the last minute and the busiest minute of the hour, memory now and the most in the hour; Doctor lists every site, busiest first, to find the one slowing the server (`GET /api/usage`). Doctor warns when a site went over its memory limit, or its CPU limit held it back most of the last quarter hour, and so do alerts, if you've asked for warnings.
  - How: OpenLiteSpeed starts each PHP site's PHP in the site user's slice (its `cgroups` setting), apps, workers, background jobs and tasks get `Slice=` in their units, and logins land there by themselves. Limits are a drop-in on the slice, also set at runtime, since systemd never applies a changed drop-in to a slice that's running. Setting limits restarts the site's PHP and app once, so they start inside. With Nginx or Apache, PHP-FPM runs outside the slice: PHP requests at once apply, but PHP isn't counted or held to CPU and memory. Containers without cgroups v2 under systemd (some LXC, OpenVZ) are told it can't apply.
- **Only through an SSH tunnel.** The Firewall page has four plain choices for who can reach the panel: anyone, my devices on Tailscale, only through an SSH tunnel (nobody on the internet even sees it: `ssh -L 8443:127.0.0.1:8443 you@server`, then `https://localhost:8443`), or chosen addresses. And the panel now refuses other addresses by itself, before any page or sign-in, so the choice holds even when the firewall is off or another one is in charge.
- **A way back in for a forgotten password**, the only owner included: `sudo own reset-password NAME` on the server prints a one-time link (30 minutes) that sets a new password and clears two-factor sign-in, which owners and admins then set up again as they sign in. Running `sudo` on the server is the proof, so there's no reset by email. The sign-in page says how, and the reset is in the activity log.
- **Offsite copies a hacked server can't delete.** With S3 storage that keeps versions and locks them (Object Lock), the server's own key can only hide its copies, not delete them. The Backups page now says whether the copies are **Protected** (locked in Compliance mode), **Partly protected** (Governance mode, which a key allowed to bypass it can lift: Backblaze's Read and Write keys can) or **Not protected**, with how to set it up for Backblaze B2, AWS S3 and Wasabi. **Bring sites back** can bring them back **as they were at an earlier time**, from before a break-in spoiled or hid the last copies (rclone 1.59 or newer: Debian 12, Ubuntu 24.04 and newer). A backup store already on the server is set aside, never deleted.
- **Check from the internet.** The Firewall page can ask check-host.net, a free outside service, to connect to each open TCP port from three places, and shows which can be reached: a port open here can still be blocked by a cloud provider's firewall or a home router, and it says which and where to open it. It runs only when you click it, since that service learns the server's address. In the API: `POST /api/firewall/outside`.
- **Behind a proxy.** The installer's new `--proxy=URL` sends everything that goes out through an HTTP proxy, as many office and government networks require: apt, the program and its updates, the software Project OWN installs, offsite copies, alerts (still only to public addresses: the destination is checked before it goes to the proxy) and the images Docker pulls. It's kept for later runs of the installer; `--proxy=off` stops it.

**Changed**
- Offsite copies to locked S3 storage: what the keep rule removes on the server is hidden at the storage (kept until its lock runs out, then cleared by the bucket's lifecycle rule), not deleted.
- S3 destinations at Backblaze and Wasabi are signed for the region in their endpoint, as those services expect.

**Tests**
- New `test-limits.sh`: a PHP site's PHP runs in its user's slice and is counted; limits reach the slice (the drop-in, systemd and the kernel) and PHP requests at once reach the web server; a page that wants a whole core gets a quarter of one; a page that wants 300 MB is stopped at 128 MB and the site still answers; Doctor says so; tasks and an app land in the slice; limits come off when removed and when the site goes to the bin. 26/26 on Debian 12 and 13 and Ubuntu 22.04, 24.04 and 26.04, and 21/21 with Nginx on Debian 13 (PHP-FPM outside the slice, its PHP checks left out).
- New `test-proxy.sh`: with Squid as the proxy and every other way out to the web blocked, the installer run again with `--proxy` gets apt, the update check, a package and Docker (an image pulled) through it; `--proxy=off` takes it all away and the panel is up. 14/14 on Debian 12 and Ubuntu 22.04 and 24.04 (not in the ARM workflow: blocking the way out would cut GitHub's machine off from GitHub).
- New `test-locked.sh`, against a real Backblaze B2 bucket with Object Lock (skipped without one): the page says how protected the copies are; deleting them with the server's own key only hides them, a locked version can't be deleted with it, and rclone purge leaves every locked version; the site, lost from the server too, comes back as it was before; everything the test wrote is deleted and the bucket's settings put back. 18/18 on Debian 12, and 17/17 on Ubuntu 22.04, where its rclone (1.53) says it can't go back in time instead.
- New `test-upgrade.sh`, and a workflow that runs it from a dozen older releases on ARM, weekly and for each release: the older release installed with its own installer and filled by its own end-to-end test, then upgraded; the owner signs in with the same two-factor secret, every site answers as before, keeps its backups and databases, gets the new release's web server settings, a backup the old release made restores, and a new site works. 16/16 from v0.10.0 (Debian 12), v0.20.0 (Ubuntu 24.04) and v0.26.0 (Debian 13).
- The scheduled tasks and workers suites passed again on all five systems (their units now go in the site's slice).
- Unit tests: limits rendered for OpenLiteSpeed and PHP-FPM and validated, use worked out from the counters (a slice that started again included), only admins set limits; the panel refusing other addresses (an SSH tunnel and Tailscale always let through, the CLI socket too); the reset link (only from the root command line, once, replaced by a newer one, the old password gone, two-factor set up again); the outside check against a stand-in check-host.net; S3 request signing, checked against a real bucket.

## v0.26.0 (2026-12-02)

**Added**
- **Alerts.** Doctor now looks every five minutes and tells you when something goes wrong, and again when it's fixed, so you don't have to open the panel to find out: by email, Discord, Slack, Telegram, ntfy or a JSON webhook, added on the Doctor page. A problem is sent once it's been seen twice in a row (a blip wakes no one), not again while it lasts, and with what to do; everything new goes in one message. Problems only, or warnings too. **Send a test** says how each channel went; **Check now** runs the check-up at once; the page lists what's open now and the recent alerts.
  - **Email** goes through this server's own email (with Email installed), or an SMTP server you give (STARTTLS or TLS; a password is never sent without it).
  - **A webhook's address is its password**: the page shows only its host, and it's in no log or audit entry. Webhooks go to public HTTPS addresses only, checked as each connection is made (never to the server itself, its network, link-local or Tailscale addresses), and don't follow redirects. Discord and Slack addresses must be theirs; mentions in Discord messages are off.
- **Scheduled tasks**: a site's own commands on a schedule (cron jobs), on its page. Every minute, every 5, 15 or 30 minutes, hourly, daily or weekly at a time you pick. Each runs as the site's own user, in its public folder, with its PHP version (or its app's runtime and settings), in the same sandbox as its app; shows when it last ran, its exit code and output, and when it runs next; can be run now or turned off. The command lives in a script of its own, never in the systemd unit, so systemd's own `$` and `%` expansions don't touch it. A run still going isn't started again; one is stopped after 55 minutes. Tasks follow the site into the bin and back. **Laravel's scheduler** fills in `php ../artisan schedule:run`, every minute. In the API: `/api/sites/{id}/tasks`.
- **Doctor finds sites that stopped answering**: asked for its home page as a visitor would, a site that answers with a server error (5xx) or not at all is a problem, once it has answered since the panel started (so a new site, or an app not deployed yet, isn't). And a free certificate within 14 days of running out (it renews 30 days ahead, so its renewal is failing).

**Tests**
- New `test-tasks.sh`: a task every minute really runs on its own, as the site's user, in its public folder, with its PHP; its output, exit code and next run shown; a failing one says so with its exit code; it can't write outside the site; run now; off (its timer gone, the task kept) and on; a site in the bin runs none, brought back they run again; deleted, nothing is left; only schedules in the activity log. 19/19 on Debian 12 and 13 and Ubuntu 22.04, 24.04 and 26.04, and in the ARM live workflow.
- New `test-alerts.sh`, to a real ntfy topic read back through ntfy's API: a test message; a PHP site that was up answering 503 (once: nothing; twice: sent; again: nothing new; the page shows it open; back up twice: "Fixed"); MariaDB stopped and started; a webhook aimed at the server itself refused when sending, with why; the topic in no log; a member refused. 19/19 on Debian 12 and 13 and Ubuntu 22.04, 24.04 and 26.04, and in the ARM live workflow.
- The website's test matrix has rows for Rails apps, databases out and in, PostgreSQL, staging copies, alerts and scheduled tasks, each run on all five systems (amd64) for this release.
- Unit tests: problem and fix sent once each, a blip never sent, the channel's address kept back, only owners and admins, every kind of channel checked (wrong hosts, http, two addresses, a header in an address, bad Telegram tokens and chats), private, loopback, link-local and Tailscale addresses refused, an SMTP password kept and never shown, and a whole email through a fake SMTP server.

## v0.25.0 (2026-12-02)

**Fixed**
- **WordPress sites installed with one click showed unstyled pages with broken links** (v0.17.0 to v0.24.0). WordPress takes its address from where its installer runs, and since v0.17.0 that was the site's folder, above `public`, so it stored `https://DOMAIN/public`: its pages asked for their styles, scripts and links under `/public/`, which isn't there. The installer now gives WordPress its address outright, and updating to this version heals sites installed that way by themselves: where WordPress's address is exactly the site's own followed by `/public`, it's changed everywhere in its database with WP-CLI (images placed in posts since included), and the activity log says so. Nothing else is changed on any site.

**Added**
- **Staging copies.** A site's page has **Staging copy**: make a copy of it at another domain (`staging.` and its own, by default), with its own copy of each of its databases (MariaDB or PostgreSQL), to try an update or a change on before visitors see it. Then, on the copy, **Push to** the live site: its files, its databases, or both.
  - **The copy points at itself.** Its `.env` or `wp-config.php` names its own databases and its own address; the database passwords stay the same (its users get the live ones' stored hashes), so nothing else in them changes. A WordPress copy has its address changed inside its database too, with WP-CLI, which knows how WordPress stores it, and asks search engines not to index it. An app's settings, PHP version and Git settings come along (deployed only by hand, so you can pick another branch); backups of the copy are off.
  - **A push can be undone.** A safety snapshot of the live site is taken first (it needs Backups), and if the push fails halfway, the live site is put back from it by itself. A WordPress site keeps its own address and its own search engine setting; files changed on the live site since the copy are replaced, as the confirmation says.
  - **Safe between the two sites.** Files go between them as each site's own Linux user, read as one and written as the other, never as root: a site whose user swaps a folder for a link mid-copy reaches nothing it couldn't already. Links into the live site's folder are pointed at the copy's, a link to anything outside stays a link, and each site keeps its own SFTP and deploy keys, logs and temporary files.
  - PHP, static and app sites can have copies; a forward to an app run by hand, a load balancer, a worker (a second copy of a bot would answer as the first) and the catalogue's apps can't. In the API: `POST /api/sites/{id}/staging` and `POST /api/sites/{id}/staging/push`.

**Changed**
- **Downloads get there on slow, lossy routes.** Some download servers have no copy near the server (wordpress.org's, from parts of Asia, comes at tens of KB/s over a route that drops packets): a try was cut off after 20 minutes however much was still arriving, and each try started from zero, so WordPress (35 MB) could never install there. Now a try runs as long as something keeps arriving (up to 3 hours), a try that breaks off carries on where it stopped (where the server allows it, as wordpress.org does), and it gives up after three tries that bring nothing new, or twenty in all. Every download is still checked against its SHA-256.

**Tests**
- `test-phpapps.sh` checks one-click WordPress's address and that its pages link nothing under `/public/`, and heals a site broken the old way (and leaves a healthy one alone).
- New `test-staging.sh`: a WordPress site copied (served at the copy's address, its address changed in the copy's database only, search engines asked away, its own database noted as a copy whose wp-config.php password reaches it and the live one's doesn't, its files the copy's user's with the web server's group, a link into the live folder pointed at the copy, a link to /etc/shadow kept a link that serves nothing, the live site's keys left behind, no backup schedule; a copy of a copy refused), changed and pushed back (the changes live, the live address everywhere, its search engine setting and keys kept, its wp-config.php on its own database, a safety snapshot first); a push whose database is gone fails and the live site's files are as they were; and a PHP site on PostgreSQL whose .env follows its copy, with the same password the copy's user takes, and only its database pushed back. 38/38 on Debian 12, and on Ubuntu 22.04 and 24.04 in the ARM live workflow.
- A unit test breaks a download off every 1,500 bytes: seven tries, each carrying on from the last, and the file comes out whole; a file left from before is never taken as its start.

## v0.24.0 (2026-12-01)

**Added**
- **PostgreSQL, beside MariaDB.** Each database is MariaDB or PostgreSQL, picked when you make it: on the Databases page, or with the site (**Create a database for this site** has an engine choice, PostgreSQL first for Ruby and Python apps). PostgreSQL is a package like the others, installed the first time a database needs it, and everything MariaDB databases have, PostgreSQL ones have too: **New password**, **Download .sql**, **Load a dump…** (the database as it was kept first, and put back if the dump doesn't load), backups and restores, and recovery kits that bring them back on a new server with the same passwords.
  - **Set up for a server, not a laptop.** Sized to the server's memory, listening inside the server only, and asking for a password on its own socket too: Debian's default lets any Linux user in as the database user of the same name, so a site's user could have reached a database named like it. Each database's user owns it and its tables, can't make users or databases, and is the only one that can connect to it; on PostgreSQL 14 (Ubuntu 22.04) its public schema is made its own too, as PostgreSQL 15 and later do.
  - **A dump can't reach past its database**, as with MariaDB: it's loaded as the site's own Linux user, through a login made for that one load that can only act as the database's own user, and dropped after. A dump that makes a superuser, switches to another database, or tries to become the superuser is refused, and a shell command in one runs as the site's user. Dumps from PostgreSQL 17 load on older servers too (the one setting older ones don't know is left out, from pg_dump's opening settings only, never from a table's rows).
- **Apps build their PostgreSQL drivers on the server.** The PostgreSQL package brings `libpq-dev`, so a Rails app's `pg` gem and Python's `psycopg2` compile in a deploy's build.
- **DATABASE_URL, ready to paste.** A new database's details (and a new password's) include its port and its `DATABASE_URL`, such as `postgresql://user:password@127.0.0.1:5432/name`, which Rails, Django, Prisma and most frameworks read. In the API too: databases have an `engine`, `POST /api/databases` takes one, and `POST /api/sites` takes `databaseEngine`.

**Changed**
- A site made with a database installs MariaDB first if the server doesn't have it, as WordPress's one-click install already did, instead of making the site without its database.
- A safety snapshot before a restore skips a database that isn't there any more (it says so), so restoring a database someone deleted by hand works, for MariaDB too.
- A site's database is never named `pg_...`, which PostgreSQL keeps for itself (a domain such as pg.example.com gets `site_pg_...`); those names, and `postgres`, `template0` and `template1`, are refused on the Databases page.

**Tests**
- New `test-pg.sh`: PostgreSQL installed with the first site that asks for it, with `libpq-dev`, listening on 127.0.0.1 and ::1 only, its settings sized to the server, a password asked on the socket; the database's user logs in with its password, not without, isn't a superuser and can't make users or databases, and makes tables in its own database; a second database's user can't connect to the first, nor the first's to it; an export without owners or grants; a dump with PostgreSQL 17's setting loaded, owned by the database's user, the old database kept root-only, no load login left; three hostile dumps refused (a superuser, another database, the superuser's role) with the database as it was; a new password working and the old one not; a backup restored, then restored again with the database and its user deleted (both back, with the same password); PostgreSQL not removable while it has databases. 50/50 on Debian 12 (PostgreSQL 15), and on Ubuntu 22.04 (PostgreSQL 14) and 24.04 (16) in the ARM live workflow, which now removes the PostgreSQL GitHub's machines come with, as it does their MySQL.
- Unit tests: the engine passed to every database command, backups splitting a site's databases by engine, reserved names refused, site database names never reserved, the dump filter leaving table rows alone, the socket rule rewritten for every user but postgres, and stored passwords checked strictly before a restore uses them.

## v0.23.0 (2026-12-01)

**Added**
- **Download a database, or load a dump into it.** On the Databases page, **Download .sql** saves a copy of a database, and **Load a dump…** replaces a site's database with a `.sql` file (up to 4 GB). Before anything changes, the server keeps the database as it was (the last three copies, root-only, in `/var/backups/own/db-before-import`), and puts it back if the dump doesn't load.
  - **A dump can't reach past its database.** It's loaded as the site's own Linux user (which can already run anything as itself through its build commands), through a MariaDB account made for that one load, with rights on that one database only, and removed after. A dump that tries to make another database, or touch MariaDB's own tables, is refused, and a shell command written into one (the `mariadb` client runs them) runs as the site's user, never as root.
- **Kept files, from the panel.** A deployed site's **Deploy from Git** card has **Kept files**: edit its `.env`, `wp-config.php` or any other file kept between deploys, before its first deploy too. They're read and written as the site's own user, so a kept file swapped for a link (to `/etc/shadow`, say) leads nowhere the site couldn't already reach; readable by the site's user and the web server only; and only their names go in the activity log.
- **In the API too**, for tools such as OWN DevKit: `GET /api/databases/{name}/export`, `POST /api/databases/{name}/import` (the dump as the body; a job), and `GET`, `PUT /api/sites/{id}/deploy/files` (`?path=.env`; up to 48 KB, only paths in the site's kept list). Making a site with a database already hands back the database's name, user and password in its job's result.

**Tests**
- New `test-dbsync.sh`: an export with the table and its row, nothing left on the server; a dump loaded in place of the database, the old one kept root-only, no import account left, the site's own account still working; a hostile dump (a shell command, another database) refused, run as the site's user, the database put back; `.env` written before the first deploy, read back exactly, owned by the site's user (640), only its name in the activity log, a file outside the kept list refused, and a `.env` swapped for a link to `/etc/shadow` neither written nor read. 29/29 on Debian 12; in the ARM live workflow.
- `test-remote.sh` reaches a share link through Cloudflare's public DNS (over HTTPS), so a machine's resolver that cached "no such name" from a moment before the link's name existed can't fail it.

## v0.22.0 (2026-12-01)

**Added**
- **A Rails app deploys from Git as it is.** Connecting a Ruby site to its repository offers **Rails** in the quick settings: `bundle config set --local without 'development test'`, `bundle install`, `bin/rails assets:precompile` and `bin/rails db:prepare` as the build, and `storage` kept between deploys, where Rails keeps its SQLite databases (the app's own, and Solid Cache, Queue and Cable's) and uploads. A new app from `rails new`, or from OWN DevKit's Rails template, runs in production with no changes: its gems in the site's own folder without the development and test groups, its assets precompiled, its database made on the first deploy and kept after, and `config/master.key` never needed on the server (the site's own secret key is there instead). The docs say how to point it at MariaDB or PostgreSQL instead (`DATABASE_URL`) and how to run Solid Queue's jobs inside Puma.
- **Quick settings for every kind of site.** They match the site: Laravel, WordPress, a built front-end or plain files for PHP and static sites (as before); Rails, or Sinatra and Rack, for Ruby; Django, or Flask and FastAPI, for Python; Node.js, Bun and Go apps. Java, Deno and command sites have none.

**Changed**
- **An app's build sees the app's own settings**, as the app does: `DATABASE_URL`, `SECRET_KEY_BASE` and anything set in its settings, so migrations in the build reach the app's database. They're handed to the build on its standard input and exported there, never put on a command line, where any user on the server could read them in the process list; a value is taken exactly as written, with nothing in it expanded or run.
- A Ruby site gets its secret key before its first build too, not only when its app is first set up.

**Tests**
- New `test-rails.sh`: a `rails new` app with a scaffold, pushed to a private repository over SSH, deployed to a Ruby 3.4 site with the Rails quick settings; the build saw the app's own setting exactly as written and its secret key; gems without the development and test groups; assets precompiled; the SQLite database made in the kept `storage`, owned by the site's user; the health check and the notes pages answer in production with their stylesheet; a note made through the app survives a second deploy.
- A unit test runs the build's settings reader in bash: values with `$(...)`, quotes, backslashes and `$HOME` arrive as written, and nothing in them runs.

## v0.21.2 (2026-12-01)

**Added**
- **Host sites from your own PC, with Project OWN Desktop.** An old Windows laptop or a spare PC can be your server as it is, with nothing to wipe for Linux. **Keep this PC awake while it runs** (a new tick box) asks Windows not to sleep while Project OWN runs (the screen still turns off), with no settings changed and no admin rights. **Host sites from this PC…** says the rest: start with Windows, add your sites with their domains, and put them online with Cloudflare Tunnel from the panel's Remote access page, with no router settings and no fixed IP address. The panel stays on the PC only, as in every desktop install. The README, the website (with a new question in its FAQ) and the install docs say how.

**Changed**
- The port note in Project OWN Desktop names no other local web servers but IIS.

## v0.21.1 (2026-12-01)

**Security**
- **Releases are signed.** From this release on, each release's SHA-256 list (`SHA256SUMS`) comes with an Ed25519 signature (`SHA256SUMS.sig`), made by the release workflow with a key only it holds. The installer and `own update` check the signature first, then each download against the list, and refuse a release with no signature or a wrong one. Before, the list came from the same place as the program, so someone who could change one release could change both. The public key is in [install/release-key.pem](install/release-key.pem) and on the website; the README says how to check a release by hand. Project OWN Desktop's checksum is signed the same way.
  - Releases before v0.21.1 aren't signed: the installer still installs one if you name it (and says so); updating from the panel never goes back to one.

**Fixed**
- **OpenLiteSpeed picks up `.htaccess` changes by itself.** It reads them only when it starts, so a rule a WordPress plugin wrote, or one uploaded over SFTP, did nothing until the next change in the panel (checked: still not working after 30 seconds, working straight after a restart). While OpenLiteSpeed is the web server, the helper now looks at each site's `.htaccess` files (in its public folder and two levels down, which covers WordPress's own) every 15 seconds, and restarts OpenLiteSpeed gracefully when one appears, changes or goes away. Visits in progress finish; none are dropped.

**Tests**
- `e2e.sh` checks a new `.htaccess` rule works within a minute with nothing done in the panel, on OpenLiteSpeed and Apache.
- The release workflow checks its own signature, and that a changed list fails it, before publishing.

## v0.21.0 (2026-12-01)

**Added**
- **Nginx or Apache, as choices beside OpenLiteSpeed.** On the Packages page, under **Web server**, the owner switches every site at once; or pick one when installing, with `--web=nginx` or `--web=apache`.
  - **The same sites on each**: PHP sites run as their own user, each through a PHP-FPM pool of its own (from Ondřej Surý's packages, several PHP versions side by side); static sites, forwards to apps (WebSockets included) and load balancers (with Nginx, a balancer's backends must all be http:// or all https://); hidden files refused; certificate checks over plain HTTP; a log per site. Both run as `nobody`, like OpenLiteSpeed, so site files need no change.
  - **Switching is safe**: the new web server and the PHP your sites use are installed without starting, the old one is stopped (and its ports waited for), every site is applied and checked, and if anything fails the old web server comes back as it was. The old one stays installed, so switching back is quick.
  - **What differs**: Apache reads `.htaccess` like most shared hosting; Nginx doesn't (WordPress and Laravel links still work). LiteSpeed Cache, Optimize's page cache for WordPress, needs OpenLiteSpeed, so it isn't offered on the others.
  - **Not on Ubuntu 26.04 yet**: its apt refuses Ondřej Surý's PPA, which is signed with a 1024-bit RSA key. The panel and the installer say so instead of offering it.

**Fixed**
- **The helper could hang** when OpenLiteSpeed wasn't running and site settings were applied: `lswsctrl restart` started the server in the background, which kept the helper's output open, so the helper waited forever and every later action queued behind it. Commands now stop reading output 5 seconds after they finish.
- **On Ubuntu, OpenLiteSpeed's service is `lshttpd`** (`lsws` is only an alias there, which systemd won't enable): installing OpenLiteSpeed logged "Couldn't start lsws", and it's now enabled under its own name.

**Tests**
- `test-webservers.sh`: the same PHP, static and forwarded sites on OpenLiteSpeed, then Nginx, Apache and OpenLiteSpeed again: PHP as the site's own user, pretty links, hidden files, certificate checks, logs, `.htaccess` on Apache only, nothing else left running. up to 49 checks on Debian 12 and 13 and Ubuntu 22.04 and 24.04, Doctor included; on Ubuntu 26.04, that the choice is refused with the reason.
- Fresh installs with `--web=nginx` and `--web=apache` pass the end-to-end suite.
- Load balancers on Nginx and Apache are checked by unit tests (the settings they get), not yet live.
- Ubuntu 26.04 now runs every live suite: offsite backups, runtimes, one-click PHP apps, LinuxGSM, community apps, Optimize, cPanel imports, MCP, email and the rest.

## v0.20.0 (2026-12-01)

**Added**
- **Ruby apps.** A new kind of app site, beside Node.js and Python: Rails, Sinatra, Hanami and the like.
  - **Ruby 3.3, 3.4 or 4.0**, or the server's own Ruby package. Ruby has no official builds for Linux, so the version a site picks is built on the server from ruby-lang.org's official source: checked against its published SHA-256, compiled as `nobody` in a folder of its own, and installed where only root can change it, once for every site that uses it (5 to 15 minutes the first time). A Ruby that came out without OpenSSL, YAML or zlib is refused.
  - **Each site keeps its gems in its own folder** (`GEM_HOME`), so `bundle install` needs no root and sites never share gems; gems with native parts, such as Puma, compile.
  - **Rails and Rack run in production** (`RAILS_ENV`, `RACK_ENV`), logging to the app's log and serving their own static files, and **each Ruby site gets its own `SECRET_KEY_BASE`**, made once and kept with its root-only settings, so a new Rails app starts.
  - It starts with `bundle exec puma -b tcp://127.0.0.1:$PORT` unless told otherwise.
- **The spam filter learns.**
  - **By itself**, from what's certain: mail it refuses (15 points or more) as spam, and mail that scores at or below -0.5 as not spam.
  - **From people**: moving a message into Junk, in any mail app or in webmail, teaches it spam; moving one out of Junk (except to the trash) teaches it not spam.
  - It starts using what it learned once it has 200 of each, and the Email page says how far along it is.
  - **What it learns stays private**: Rspamd's statistics live in a store of their own (Valkey, or Redis where the system has no Valkey), run as the spam filter's own user with no network at all, on a socket nothing else can open, so a site's PHP can't read or spoil it. It isn't the Valkey your apps use, which keeps running as it was; if the spam filter is the only thing that needed it, Valkey's own server-wide instance stays off.
  - Rspamd's controller, which takes what to learn, listens only on a socket of its own, never on a port. Moves reach it through two small Dovecot services that run as the spam filter's user.
  - Servers that already have the spam filter start learning after updating.
- **Ubuntu 26.04 LTS** is supported. PHP 8.1 isn't available there (LiteSpeed doesn't build it for 26.04, and it's past its end of life); choose 8.2 or newer.
- **Documentation**, on the website at [/docs](https://zaimzamzuri.github.io/project-own/docs/): installing, sites, apps, email, backups, security, load balancers, the API and troubleshooting.

**Security** ([GHSA-62r5-hwpc-v8gx](https://github.com/zaimzamzuri/project-own/security/advisories/GHSA-62r5-hwpc-v8gx))
- **OpenLiteSpeed sites no longer serve hidden files.** A PHP or static site served any hidden file in its folder to anyone who asked for it by name: a `.env` with database passwords, a `.git` folder from a manual clone, `.user.ini`. Only `.htaccess` was refused. Now any path with a part that starts with a dot is refused, except `/.well-known/`. Git deploys already left `.git` out. To see whether a site had such files: `find /srv/own/sites/*/public -name '.*' ! -name .htaccess ! -name .well-known`; change any secrets they held.

**Changed**
- **A new mark**: the open O of OWN with a thin wireframe globe leaving it (Open, Web, Node), in the panel, on the website and docs, and on Project OWN Desktop.
- Installing a package the system doesn't offer (such as PHP 8.1 on Ubuntu 26.04) says so plainly, naming the system, instead of showing apt's error.
- The spam filter is listed at about 125 MB of memory (it was 100): Rspamd measured 99 to 116 MB with learning on the five systems, and its store 4 to 5 MB.
- **Downloads of apps, runtimes and wp-cli try again** when the connection goes quiet for a minute, breaks off, or meets a busy server (up to three tries), instead of waiting up to 20 minutes and failing. A download that doesn't match its SHA-256 is never retried.

**Tests**
- `test-ruby.sh`: Ruby 3.4 built from source through the panel, a Rack app's gems installed as the site's user with Puma's native part compiled, the app answering on Ruby 3.4 in production with its own secret key; then the server's own Ruby. It joins the ARM live tests.
- **Ubuntu 26.04 in the release tests**: ten of the live suites pass on a fresh install there so far (fresh install, sites and backups, security, SFTP and Git, apps, Ruby, runtimes and workers, load balancers, spam and webmail, updates); the rest come next.
- `e2e.sh` checks a site's `.env` and `.git/config` aren't served and `/.well-known/` is, on every system.
- The spam suite passes on GitHub's ARM machines too (its forged-Gmail check runs only where the sending address has no name in DNS, which GitHub's machines have).
- `test-spam.sh` now checks the filter learns: its store and controller have no port and nothing else can open them, moving mail into Junk over IMAP teaches it spam, moving mail out teaches it not spam, moving spam to the trash teaches it nothing, and removing the filter removes the store with what it learned.

## v0.19.1 (2026-11-30)

**Fixed**
- **Check for updates works when GitHub is limiting your server's address.** GitHub's API answers only 60 questions an hour from one address, and servers that share one (behind a cloud's or a mobile carrier's NAT) can use them up between them; the check then failed. It now reads the latest version from GitHub's release page instead, and links to its notes.

**Tests**
- **The live tests run on ARM machines** (Ubuntu 22.04 and 24.04, arm64) on every change, weekly, and by hand: the real installer and ten suites, as root, on GitHub's free machines. arm64 was only built and unit-tested under emulation before.
- The relay test checks the relay answers a ping request even on networks that block ping (and, where ping works, that the pings come back). The deploy test looks for the website's title, which survives redesigns.

## v0.19.0 (2026-11-30)

**Added**
- **Load balancers, with a builder that guides you until it works.** A new kind of site: one domain with HTTPS in front of up to 16 backends (your other servers, other Project OWN servers, or apps on this one; plain HTTP or HTTPS).
  - **Backends are tested from the server as you add them.** One that doesn't answer says why in plain words (nothing listening on that port, a firewall dropping the connection, a name that doesn't resolve, HTTP and HTTPS mixed up, a missing or forbidden page) and what to do about it; you go on once every backend answers.
  - **It warns before it hurts:** backends serving different pages, and apps that keep logins on each server (session cookies such as `PHPSESSID` or `laravel_session`), which would sign people out behind a balancer.
  - **Built, then proved:** each backend is asked again, 30 visits go through the balancer, and each backend (up to four) is taken out in turn to show the others carry the site. **Check it works** on the site's page runs the proof again.
  - **Watched afterwards:** every backend's health check page is asked for every two minutes; the site's page shows each backend, and Doctor says when one stops answering, with what to do.
  - OpenLiteSpeed does the balancing: each request goes to the least busy backend, and one that stops answering is skipped and retried after 10 seconds.
  - A balancer comes back from the recovery kit on its settings alone.

## v0.18.0 (2026-11-30)

**Added**
- **Optimize**: a card on each PHP site with tune-ups for the app it runs, each saying what it does and what it costs, each undoable. **Apply recommended** turns on the safe ones in one go, and one-click installs start with them on.
  - **WordPress:** a page cache (the official LiteSpeed Cache plugin, checked against WordPress.org's checksums, with its page "optimizations" left off), background jobs on a timer instead of during visits, no code editing in wp-admin, 10 revisions per post, no pingbacks; XML-RPC closed at the web server if you want it (Jetpack and old publishing apps need it); clearing expired temporary data; emptying spam, trash and old revisions (after a backup); and how much WordPress loads on every page.
  - **Nextcloud:** background jobs on a timer, 512 MB for PHP, missing database indices added. **Matomo:** reports built hourly on a timer. **MediaWiki:** its job queue on a timer.
  - **Any PHP site:** keep PHP ready for 10 minutes between visits instead of 1.
  - Background jobs run from a systemd timer as the site's own user, in the same sandbox as app sites. The timers are kept in step with the sites on every web server change, so they follow a site into the bin and back, and return with a recovery kit.
- **Every PHP site now gets** OPcache, tuned (lsphp's OPcache package is now part of each PHP version; PHP 8.5 has it built in), uploads up to 64 MB, and old sessions cleaned up.
- **MariaDB** writes down queries slower than 2 seconds; on servers with 2 GB or less, its MyISAM and Aria caches shrink from 128 MB each. **Valkey** gets a memory cap sized to the server (64 to 256 MB) and drops only keys that expire. Both change without a restart.

**Fixed**
- Browsers didn't keep scripts or most fonts: OpenLiteSpeed names JavaScript `text/javascript` and fonts `application/x-font-*`, which the caching rule didn't list.
- PHP's idle setting for each site was set as `PHP_LSAPI_MAX_IDLE`, which PHP doesn't read; it's `LSAPI_MAX_IDLE`.
- Old PHP sessions were never removed from sites' `tmp` folders (`session.gc_probability` is 0 in lsphp's php.ini).
- Uploads were capped at 2 MB, smaller than a phone photo.

## v0.17.0 (2026-11-30)

**Added**
- **Any game server, through LinuxGSM.** A new app, "Game server (LinuxGSM)", offers over a hundred dedicated servers from [LinuxGSM](https://linuxgsm.com): Valheim, Counter-Strike 2, Rust, Palworld, Project Zomboid, Satisfactory, Factorio, ARK, Garry's Mod, Team Fortress 2, Luanti and more, picked from a searchable list. LinuxGSM downloads the game and keeps it up to date; Project OWN pins each image to a digest, runs it with the server's own network, waits until LinuxGSM has finished its first start, asks it which ports it uses and opens exactly those in the firewall (and closes them when it's removed). One of each game per server, since each has its own ports. The console sends commands to games that take them; backups keep worlds and settings and leave out the game's own files. Games that need a Steam account to download aren't offered. The list is made by `tools/lgsm-gen`.
- **Your own Docker apps.** Paste a compose file (or start from an image on Docker Hub, and Project OWN writes one), name the service and port that serve the page, and it gets its own site with HTTPS like any catalogue app. Before anything runs, Docker Compose reads the file on the server and the helper holds it to strict rules: images only, no privileged mode, added capabilities, devices, host network, host processes or IPC, other runtimes, sysctls or relaxed security profiles, no folders mounted from outside the app's own folder (so never `/` or the Docker socket), no external networks or volume driver options. Its own published ports are replaced by one on 127.0.0.1. It updates (pulling newer images), backs up and comes back from the recovery kit like the catalogue's apps.
- **Community apps**: an app store anyone can add to by pull request, at [own-community-apps](https://github.com/zaimzamzuri/own-community-apps) ([browse](https://zaimzamzuri.github.io/own-community-apps/)). Eleven to start (IT Tools, Excalidraw, Memos, ntfy, Navidrome, Audiobookshelf, FreshRSS, File Browser, PrivateBin, Gotify, Stirling-PDF), each pinned to a version; its CI starts every app and waits for its page before a template can be merged. They install as your own apps, through the same checks.
- **A runtime version for each site, and more runtimes.** App sites now come in seven kinds: Node.js (20, 22, 24), Python (3.11 to 3.14), Bun, Deno, Go (built from Git), Java (Temurin 17, 21, 25) and any command. Each version is an official build, downloaded the first time a site needs it, checked against its published SHA-256 and kept where only root can change it; switching a site's version restarts it on the new one (a Python site's environment is made again). Node.js and Python can still run on the server's own packages. The builds are pinned by `tools/runtimes-gen`.
- **Bots and workers**: an app site with no website, such as a Discord or Telegram bot or a queue worker. It runs, restarts and deploys from Git like any app, keeps its token in its settings, and has no domain, web server config, DNS check or certificate.
- **One-click PHP apps**, like Softaculous but open: WordPress, Joomla, MediaWiki and Nextcloud install completely into an empty PHP site (the official release, checked against a pinned SHA-256, a database and an admin account made for you, the password shown once); Drupal and Matomo are unpacked with their database ready, to finish in the browser. Installers get their passwords on standard input through a small wrapper, never on a command line, where other users on the server could see them. Pinned by `tools/phpapps-gen`.
- **Offsite copies to Google Drive and OneDrive**, as well as S3 and SFTP. Connect from your own computer with `rclone authorize`, and paste the token. With Google Drive, Project OWN can only see the files it made (the `drive.file` scope).

**Security**
- **Database passwords no longer show in the process list.** Making a database (or a database user) ran `mariadb -e "… IDENTIFIED BY '<password>'"`, so for the second it ran, any user on the server could see the new password with `ps`, including other sites' PHP. The SQL now goes in on standard input. Affected every version since v0.1.0. If other people can run code on your server, change the passwords of databases made before this release (Databases → the database → New password). Advisory: [GHSA-v8q7-hrfq-9p48](https://github.com/zaimzamzuri/project-own/security/advisories/GHSA-v8q7-hrfq-9p48).

**Fixed**
- Backups of game servers that find their own ports were refused for having no fixed port.
- Removing an app, or an app or site that failed to install, left its site's folder in `/srv/own/sites` (its Linux user was removed). The folder now goes too.
- A new game server's first scheduled backup ran within a minute of the install. A backup stops a game for a moment, so it cut into the game's first start (LinuxGSM's console then said the server wasn't running). The first backup now comes a day after the install.

## v0.16.0 (2026-11-30)

**Changed**
- **Game Route is now Riftline**, with a home of its own: [github.com/zaimzamzuri/riftline](https://github.com/zaimzamzuri/riftline) and [its website](https://zaimzamzuri.github.io/riftline/). The Windows app installs in one line (`irm https://zaimzamzuri.github.io/riftline/win | iex`), and so does a relay on any Linux server without Project OWN.
- The app catalogue's relay is now **Riftline relay**, and its codes start with `rift1:`. Relays installed by 0.15.0 (as "Game Route relay") keep working, show as Riftline relays, and their codes come out in the new form; Riftline reads the old `gr1:` codes too. The relay program is Riftline's own copy, which also learned to find the server's public address over STUN.
- The relay's install note says how to get Riftline, and its website link goes to Riftline's site.
- The Go package `gameroute` is now `riftline`.

**Fixed**
- The README's release list was missing v0.15.0.

## v0.15.0 (2026-11-30)

**Added**
- **Game Route relay**, in the app catalogue under Games: lower, steadier ping in online games. Game Route, a Windows app, sends a game's traffic through a relay you run, on a better path than your internet provider's; this is that relay, on your own server. Install it with no settings and no licence to accept. The panel opens UDP port 29870 (or the next free one, for a second relay) and shows a **relay code**, `gr1:` with the server's address, the port and a random key, to paste into Game Route's Add relay. **Relay code** on the Apps page shows it again, for a friend; the key is read back from the root-only file on the server, never kept in the panel's data.
  - It carries game packets only: apps must send its key, each session goes to one game server, private addresses (the server itself included) and ports below 1024 are refused, and each session is held to 1,500 packets and 1 MB a second. It can echo probes and ping a game server's address, so Game Route can pick the fastest path.
  - It's one small standard-library Python program ([gameroute/relay.py](gameroute/relay.py)), run from the official Python image as `nobody` with every privilege dropped, in about 14 MB of memory, with Docker's log for it capped. It runs without Project OWN too; [gameroute](gameroute) explains how, and documents the protocol.
  - It isn't offered on Project OWN Desktop: a relay on the player's own PC can't give the game a better path.
- Game servers can come with no licence to accept; the install dialog asks only when there is one.

## v0.14.0 (2026-11-30)

**Added**
- **Project OWN Desktop**, for Windows: the same stack as your server on your own PC, for building sites locally. `OwnDesktop.exe` (in each release, with its SHA-256) runs Project OWN in WSL, Windows' built-in Linux:
  - **Set up** turns on WSL if it's off (Windows asks once, then restarts), installs Debian from Microsoft's WSL catalogue as its own system called `ProjectOWN`, turns on systemd there, and runs the normal installer with `--desktop`.
  - **Open panel** signs you in with a one-time link: no password or two-factor code, because the panel only answers this PC.
  - **Sites at `NAME.localhost`**, such as `http://shop.localhost`: browsers send `.localhost` to this computer and WSL passes it on, with no hosts file to edit.
  - **Start and Stop** (it uses memory only while running), the **Sites folder**, a **Terminal**, starting with Windows in the tray, and **Remove from this PC** (after asking twice). It names any program on Windows already holding port 80 or 443, such as XAMPP, Laragon, Herd or IIS.
  - One C# file built with the compiler that ships with Windows; CI builds it on every change.
- **Desktop mode** (`install.sh --desktop`, remembered for upgrades): the panel listens on 127.0.0.1 only, over plain HTTP, since browsers trust `http://localhost` (no certificate warning); `sudo own desktop-link [NAME]` makes the owner the first time and prints a sign-in link that works once, for two minutes (only the root command line can ask, and only in desktop mode); no two-factor requirement; the setup wizard carries on from the starting set. Sites ending in `.localhost` skip Doctor's DNS and certificate checks, and Let's Encrypt explains why it can't reach them. The panel shows "On this PC", and suggests `.localhost` names when adding a site. On a Linux desktop, `--desktop` works without the app.

## v0.13.0 (2026-11-30)

**Added**
- **A spam filter for email**, as an optional package: Rspamd checks the mail that arrives. What looks like spam goes to the mailbox's Junk folder (Dovecot files it with a Sieve script), obvious spam is refused, and every message gets an `X-Spam-Status` header saying how it scored. Install it from Packages or the Email page; it takes about 100 MB of memory (one Rspamd process of each kind, not one per processor), and it isn't offered below 1 GB. It checks block lists, SPF, DKIM, DMARC and Rspamd's shared fingerprints of known spam (hashes, never the mail itself). Without Redis it doesn't learn from you yet. Mail you send, and mail the server makes itself, isn't held back. Removing it takes it out of the way first, so mail keeps flowing.
- **Webmail: Roundcube** in the app catalogue (new category, Email). Read and send mail in the browser with a mailbox's address and password. It needs email installed, and a server has one. It reaches the server's mail over a private Docker network of its own, so fail2ban can tell it apart: wrong passwords typed into webmail ban the person typing them (Roundcube answers them with 401 in the web server's log), never the webmail itself.
- The Email page shows whether the spam filter is on and where webmail is, with buttons to add them.
- Apps can need a package first (webmail needs email) or be one per server; the catalogue says why one can't be installed yet.

**Changed**
- The Security page names the mail jails ("Sending mail", "Reading mail"), and the web jail is now "WordPress and webmail logins".
- **A new website.** Rebuilt from scratch, in its own look: a replay of what the installer really prints, what OWN (Open Web Node) stands for, a feature explorer with screenshots, a diagram of how the panel and helper fit together, the 1 GB memory budget measured on a real server, a filterable app catalogue, the live tests on all four systems (and what isn't tested yet), the releases so far, and the questions people ask. Light and dark, phone to desktop, no tracking, and its fonts (Geist and JetBrains Mono, SIL OFL) are served from the site itself. Sharing it shows a proper card.
- **A new look for the panel**, to match: paper, ink and a signal red in Geist; a sidebar with icons in three groups; you at the bottom with a light and dark switch; the dashboard as big tiles (memory, disk, sites, health); calmer cards, tables, buttons, notices and wizards; the sign-in page on the website's grid; and on phones, the menu as a strip and tiles two to a row. The fonts come with the panel, so no font service sees who uses it.
- **The README** is folded into sections by category, so it reads simply at first and opens up where you need detail, with more of it: every package, the setup wizard, where things live on the server, how to leave, the security model in short, every live test suite, the release history and a FAQ.

**Fixed**
- **Removing a package never takes other software with it.** The helper first asks apt what each removal would take along, and keeps what other software needs. (On Debian 13, Dovecot depends on dovecot-sieve, so removing the new spam filter would otherwise have removed the mail server. Caught by the live tests before release.)
- The spam filter's live test passed three checks with no mail to look at when its mail tool failed to install; the checks now need the message to be there.

## v0.12.0 (2026-11-30)

**Added**
- **Importing from cPanel brings email over**, when email is installed: for each domain imported, its email accounts with their passwords, their mail (every folder) and size limits, and its forwarders. Passwords cPanel kept as SHA512-CRYPT, SHA256-CRYPT or bcrypt keep working; an account with an older kind of hash gets a new password, shown once. The hashes are read from the backup on the server, never sent to the browser.

**Fixed (security)**
- A crafted cPanel backup could have the import copy files from anywhere on the server into the new site (since v0.9.0). tar can make links that point anywhere, and the import followed a link in the backup, such as a home folder that is a link to `/`, while copying as root. Every folder the import reads or copies from must now be inside the backup with no link on the way; links inside a site's own files are still copied as links, and links inside mail are dropped. Only owners can import, but backups often come from someone else, such as a client moving in. If you imported a backup you didn't make yourself, check its sites' folders for files that don't belong there. Advisory: [GHSA-r9f2-vx4m-gh69](https://github.com/zaimzamzuri/project-own/security/advisories/GHSA-r9f2-vx4m-gh69).

## v0.11.0 (2026-11-30)

**Added**
- **Email** for your sites' domains, as an optional package: Postfix sends and receives, Dovecot keeps the mailboxes, OpenDKIM signs. All three come from the system's own packages, and take about 40 MB of memory together when idle.
  - Turn email on for a site on the new **Email** page. Mailboxes get a made password (shown once) and an optional size limit; forwards send an address on to mailboxes here or anywhere.
  - Any mail app works: IMAP on 993, sending on 465 (TLS) or 587 (STARTTLS), with the site's own certificate (Let's Encrypt once it has one). The username is the whole address.
  - Outgoing mail is DKIM-signed, including what the site's own software sends (PHP's `mail()`). The Email page lists each domain's DNS records (MX, SPF, DKIM, DMARC) with a button to check them, and Doctor warns when MX or DKIM is missing.
  - Only signed-in people can send elsewhere, only as their own address or a forward that comes to them, and fail2ban (when installed) bans addresses that guess mail passwords.
  - A site's email is in its backups, and can be restored on its own ("Email only"). Restoring the site itself never touches its mail.
  - Each domain's mail log, for people who manage it; AI assistants get `mail_status` and `mail_log` tools.
  - Works with Dovecot 2.3 (Debian 12, Ubuntu 22.04 and 24.04) and Dovecot 2.4, whose settings language is new (Debian 13).
- Not yet: a spam filter, webmail, and bringing mailboxes over from cPanel.

## v0.10.0 (2026-11-30)

**Added**
- **AI assistants, through MCP.** Project OWN has an MCP (Model Context Protocol) server, so Claude or any other assistant that speaks MCP can help look after the server: "why does my site show error 500?" It reads the site's logs, runs Doctor and explains the fix.
  - 15 tools to look (the server, Doctor, sites, logs, backups, deploys, databases, apps, security, the firewall, the activity log, the email check) and 6 to change things (back up a site or app, deploy, roll back, restart an app, get a certificate). Nothing that deletes or restores.
  - Two ready-made prompts: **Troubleshoot a site** and **Server check-up**.
  - Through SSH: `ssh -T root@my-server own mcp`. It looks but changes nothing unless started with `--allow-changes`; `--token-file` limits it to an API token's access.
  - Over HTTPS: `POST /api/mcp` with an API token, never a browser session.
  - Each tool is a call to the panel's own API with the caller's access, so the same checks apply, and changes are in the activity log marked "via MCP". Project OWN itself sends nothing to any AI company.
  - The **API tokens** page shows how to connect Claude Code, Claude Desktop and others, with the server's address filled in.
- **Read-only API tokens.** They can look at everything their owner can, and change nothing.
- **Site logs.** A site's page shows its PHP errors, web server errors and visits (and its app's output for Node.js and Python sites), also at `GET /api/sites/{id}/logs`.

**Fixed**
- PHP's errors and warnings were written nowhere (since v0.1.0): with no `error_log` set, PHP under OpenLiteSpeed's LSAPI dropped them. They now go to the system journal, where each line carries the site's own Linux user, so each site's are kept apart. After this update, the panel rewrites every site's web server settings once, so existing sites get it too.

**Changed**
- `SECURITY.md` no longer says there's no release yet.

## v0.9.0 (2026-11-30)

**Added**
- **Move in from cPanel.** Upload a cPanel account backup (a full backup, or a cpmove file from WHM), see what's in it, choose, import:
  - Each domain becomes a site with its files: the main domain with its www and parked domains, addon domains and subdomains. Each keeps its PHP version where Project OWN offers it, or gets the current default (the import says which to check).
  - Each database comes over with its users and their password hashes, so WordPress and similar apps keep working without touching their settings. A database is matched to the site whose `wp-config.php` names it.
  - Users whose password MariaDB can't take (MySQL 8's newer kind) get a new one, shown once.
  - Email accounts aren't brought over yet; the import counts them, so you know to move them first.
  - Backups up to 50 GB can be uploaded from the browser. The panel checks there's room before it starts, and cleans up after.

**Changed**
- Messages count properly: "1 site", not "1 site(s)".

## v0.8.0 (2026-11-30)

**Added**
- **Backups of apps and game servers**, like a site's: on a schedule or by hand, each in its own encrypted store, with a keep rule, restore, offsite copies and the recovery kit.
  - An app stops for the moment of its backup and starts again straight after, so its databases are copied at rest and a restore is a plain copy of files.
  - A Minecraft Java server keeps running: its saving pauses for the backup, so nobody is disconnected.
  - Folders that are made again or kept elsewhere are left out, and the app says so: Immich's thumbnails and converted videos, Jellyfin's media library, caches.
  - A restore takes a safety backup first, keeps the current files until the restored app runs, and puts them back if it won't start.
  - Backups start off for web apps, since some hold a lot (such as a photo library) and backups share the disk first, and daily for game servers.
- **Bringing apps back on a new server**: the recovery kit now lists apps and game servers too, and bringing one back restores its data and saved passwords, gives it a port on the new server and starts it.

**Changed**
- The panel, website and README say what OWN means: **Open Web Node**, your own server on the open web, run with open software nobody can take away from you.
- The Minecraft cards show measured memory: about 1.2 GB for Java (with up to 1 GB for the game) and 350 MB for Bedrock.

**Fixed**
- **On Ubuntu 22.04, backups of real-sized sites were reported as failed** (since v0.1.0), though they were saved. Its restic (0.12) prints a line per file even when asked to be quiet, and the backup's ID comes last; Project OWN kept only the first 64 KB of a command's output, so a site with more than a few thousand files (any WordPress site) lost the ID. It now keeps the start and the end of long output, which also keeps the error lines of long commands that fail. The test sites were small, so this showed only when a Minecraft server was backed up; the backup suite now backs up a site of 5000 files.
- Bringing a site back on a new server (since v0.5.0) used the newest backup of any kind. If the newest was the safety backup taken before a restore, that is the state the restore had replaced, so the site came back as it was before the restore. Recovery now uses the newest regular backup, and a safety backup only if there's nothing else. Found by the new app backup test.

## v0.7.0 (2026-11-30)

**Added**
- **Minecraft servers**, from the app catalogue:
  - **Java Edition**, for PCs and Macs: Paper (fast, with plugins), plain Vanilla or Fabric (mods), any version.
  - **Bedrock Edition**, for phones, tablets, Windows and consoles.
  - Choose the game mode, difficulty, number of players, the server's name, the memory for Java, and whether only invited players may join (the default).
  - The Minecraft licence (EULA) is accepted in the panel before installing.
- Game servers have no site. Players connect to the server's address and the game's port, which the firewall opens while the server exists and closes when it's removed. A second server takes the next free port.
- A **console** in the panel sends commands to the game, such as `whitelist add`, `op` or `say`. Each command is in the activity log.

**Found by testing before release**
- Minecraft's own port, 25565, sits among the ports kept for apps, so the first Java server was refused. The panel already keeps a game's port clear of apps and sites, so that rule went.
- Java claimed its whole heap at the start: two idle servers with 1 GB each used 3.3 GB. The heap now starts at 512 MB and grows when players need it; an idle server uses about 1.1 GB.

**Tested on** fresh Debian 12 and 13 and Ubuntu 22.04 and 24.04. The new suite installs a real Paper server and checks:
- its port in the firewall;
- Minecraft's own status answer (with its name and player limit);
- the console and its logging, and the whitelist;
- the heap it was given;
- a second server on the next port;
- Bedrock's UDP port;
- that removing them closes their ports.

## v0.6.0 (2026-11-29)

**Added**
- **Node.js and Python apps**, as new kinds of site. Project OWN runs the app for you:
  - as the site's own Linux user, in a hardened service that can only write to its own folder;
  - on a port inside the server that the site forwards to, WebSockets included;
  - restarting it if it stops, and after each deploy.
- Deploys from Git restart the app on the new code. If the new version won't start, the site goes back to the release that worked.
- Python sites get their own environment (venv); build commands such as `pip install -r requirements.txt` install into it.
- Each app's settings (environment variables) are kept in a root-only file. Its log, a restart and a stop are on the site's page.
- Node.js 22 (LTS) and Python 3 as packages. Node.js comes from NodeSource's repository with its key pinned; it's installed with the first Node.js site if needed.
- Doctor reports an app that keeps failing.
- The recovery kit carries each app's start command and settings, so Node.js and Python sites come back on a new server too.

**Changed**
- Ports 30000 to 39999 are now kept for Node.js and Python apps, so a site for an app you run yourself can't use them (20000 to 29999 were already kept for the app catalogue).

**Tested on** fresh Debian 12 and 13 and Ubuntu 22.04 and 24.04. The new suite deploys a Node.js and a Python app from Git and checks:
- the user they run as, the runtime and the venv;
- that settings reach the app, but not the panel's state or log;
- that an app comes back after being killed;
- that a broken deploy goes back to the release that worked;
- stopping and starting;
- that deleting the site removes everything.

A minimal app used about 47 MB (Node.js) and 17 MB (Python).

## v0.5.0 (2026-11-29)

**Added**
- **Offsite copies of backups.** Right after each backup, each site's backups are copied to one place off the server:
  - S3-compatible storage: AWS, Backblaze B2, Cloudflare R2, Wasabi, MinIO and others.
  - Another server, a NAS or a PC over SFTP, signing in with a key the server makes.
  - They're encrypted before they leave, the secret key stays in a root-only file, and the settings are tried before they're saved.
  - Doctor warns when copies fail or fall behind. A Copy now button is on the new Backups page.
- **Recovery kit:** one file with every site's backup key, for owners to keep somewhere safe. Doctor reminds you to download it, and again when sites are newer than your copy.
- **Bring sites back on a new server:** connect the same offsite place, choose the kit, pick the sites. Each comes back with its files and databases, and its database users get the same passwords, so WordPress and other apps connect straight away. Files are handed to the new server's site users, and each site is checked to load.
- Backups now keep each database user's password hash (never the password), so restoring onto another server keeps the site's database password working.

**Changed**
- One backup, restore, clean-up or offsite copy runs at a time for each site, so a copy can never catch a store halfway through a clean-up.

**Fixed**
- Deleting a site for good from the bin failed if its PHP had run in the last few minutes: PHP keeps running for a while after the last visit, and removing the site's user was refused while it did. Its processes are now ended first. Found by the recovery test, which deletes a site straight after visiting it.

**Tested on** fresh Debian 12 and 13 and Ubuntu 22.04 and 24.04, with every earlier suite. The new one plays out losing a server:
- A site's page reads a database row using its generated password.
- The site is backed up and copied over SFTP, then deleted with its database, database user, backups and key.
- Recovering from the kit must show the same row again.

It also tests S3 copies, wrong settings being refused, and that no secret reaches the panel's state or log.

## v0.4.0 (2026-11-29)

**Added**
- **Security check-up** (Lynis, optional): a score out of 100 for the server's security settings, with warnings and suggestions, each linked to an explanation. It takes a minute or two.
- **Malware scan** (ClamAV, optional, for servers with 2 GB or more): reads every site's files, at low priority, and lists anything that looks like malware, such as a PHP web shell planted through an old plugin. Its virus definitions update by themselves. It only reports; it never deletes a file.
- Both can run **every week** at night. Doctor and the Dashboard show malware found and the check-up's warnings.
- Packages can say what size of server they need. The Packages page shows it, and installing refuses a server that's too small.

**Changed**
- The app catalogue marks apps that are already installed; their button reads "Install another".
- Doctor counts in plain words ("1 warning", not "1 warning(s)").
- The website shows the Apps, Doctor and Security pages.

**Tested on** fresh Debian 12 and 13 and Ubuntu 22.04 and 24.04. The new suite installs both tools, runs the check-up, and plants the standard EICAR test file in a site and in its logs: the scan must find the first, skip the second, and Doctor must report it, then come back clean once it's gone.

## v0.3.0 (2026-11-29)

**Added**
- **Apps.** A catalogue of popular open-source apps, each installed with one click:
  - Immich, Nextcloud, OnlyOffice, code-server, Vaultwarden, Jellyfin, Forgejo, n8n, Paperless-ngx and Uptime Kuma.
  - Each app gets its own site, so it has its own address, certificate and place in the firewall. The app itself listens only inside the server.
  - Apps run with Docker Compose at pinned versions. Docker is installed from its own repository the first time, with its signing key pinned.
  - Generated passwords and tokens are shown once, then kept only in a root-only file.
  - Each card shows the memory and disk the app needs, measured. The panel warns before installing an app the server has too little memory for, and refuses one that would leave less than 1 GB of disk free.
  - **Update** moves an app to the catalogue's newer version, keeping its data and passwords, and deletes the old version's files. Doctor lists apps with updates and apps that stopped.
  - Remove an app and keep its data, or delete everything. Either way its program files (up to 5 GB) are deleted.
- **Sites for your own apps.** A site can forward to a program you run on a local port, such as a Node.js or Python app, WebSockets included.
- The website has screenshots, a diagram of how the parts fit together and a memory chart.

**Fixed**
- The release workflow now waits for the website to update, and retries once. Once, after v0.2.2, GitHub couldn't yet see the website's files, and the site kept serving the previous installer until the next change.

**Found by testing before release**
- Uptime Kuma 2 first asks which database to use, on a page that answers every address. That hid it from the WebSocket test; it now uses its built-in database from the start.
- Removed apps left their images behind: 23 GB after trying all ten. Removing or updating an app now deletes images nothing else uses.
- The disk sizes on the cards were guesses, up to six times too small. They're now measured, and installs check free disk.
- Servers report less memory than they're sold with, so a real 2 GB server would have been called too small for 2 GB apps.

**Tested on** fresh Debian 12 and 13 and Ubuntu 22.04 and 24.04: the apps suite on each (Docker from its own repository, WebSockets, update, removal). All ten apps were installed, reached through their sites and removed on Ubuntu 24.04, with their memory measured.

## v0.2.2 (2026-11-29)

**Fixed**
- The word "null" showed up in some cards, such as next to "Deploy now". It happened wherever a card left out a part the viewer can't use. The panel now skips empty parts everywhere, instead of relying on each card to do it. Found while taking screenshots for the website.

## v0.2.1 (2026-11-29)

Found by upgrading the real Oracle Cloud server with the one-line installer.

**Fixed**
- **Upgrading by re-running the installer left the old helper running.** The new panel then asked it for actions it didn't have, so new features failed until a restart. The installer now restarts the helper too. (Updating from the panel or with `own update` was already fine.)
- **Installing packages failed if automatic updates held the package lock,** which is common on a freshly started cloud server. Project OWN and the installer now wait for it, for up to 10 minutes.

**Changed**
- Doctor and the dashboard group sites whose domain doesn't point here yet into one item. They only suggest a free certificate once the domain points here, since the certificate needs that first. Before, each new site showed two warnings.
- Package signing keys can now be ASCII-armored as well as binary (needed for Docker's repository).

## v0.2.0 (2026-11-29)

**Added**
- **Deploy from Git.**
  - Connect a site to GitHub, GitLab, Gitea, Forgejo or any Git server.
  - Each deploy is a fresh copy in its own release folder. Build commands run as the site's own user.
  - The site switches over in one step, and the last five releases are kept for one-click rollback.
  - Shared files (`.env`, uploads) survive deploys.
  - Deploy by hand, on every push (signed webhooks), or from CI with a deploy-level API token.
  - Private repositories use a read-only deploy key made for each site.
- **SFTP for site files.** Each site has its own sign-in, by password (shown once) or SSH key, with files only and no shell.
- **fail2ban** (optional package): bans addresses that keep guessing passwords on SSH, the panel's sign-in and WordPress login pages. A new Security page lists bans and unbans with one click.
- **Updates from the panel** (owner only), or with `sudo own update`. Each update is checked against the release's checksums, keeps the previous program, and nobody is signed out. GitHub is asked only on a click, or daily if the owner opts in.
- **Email check** on the Doctor page: can this server send email that arrives? It looks at port 25, reverse DNS and spam blocklists.
- A clear message when SFTP is turned on but the server has no SSH server.

**Fixed along the way** (found by the live tests before release)
- fail2ban's journal lines need its standard prefix pattern.
- fail2ban's WordPress filter has to allow for the date it cuts out of each line.
- On systems whose fail2ban defaults to the journal, the WordPress jail is told to read files.
- Deploys passed git's settings in the wrong place.
- On Ubuntu 24.04, SSH's settings check needs a folder that only exists once SSH has started.

## v0.1.2 (2026-11-29)

Found by installing on a real Oracle Cloud server.

**Fixed**
- **Sites couldn't be reached on servers whose cloud image ships its own firewall rules.** Oracle Cloud's Ubuntu, for one, ends its iptables rules with "reject everything else". Every packet must pass both firewalls, so that rule blocked web traffic even with the ports open here. Once Project OWN's firewall is in charge, it now removes that last rule:
  - at once in memory
  - on disk only after you confirm the change
  - put back by the 90-second undo if you don't
  - with the original file kept as a backup
- **The setup link wouldn't load on such servers.** The installer now lets the panel's port through until setup takes over.
- **The 90-second undo could take up to two and a half minutes.** System timers are only accurate to within a minute by default. It now fires on time.
- **Removing a package left its ports open.** For example, Tailscale's port after removing Tailscale.

**Added**
- Ports the server's old firewall allowed to everyone are kept open during setup, so an existing VPN or game server isn't cut off.
- On Oracle Cloud, AWS, Google Cloud and Azure, the installer and the Firewall page say where to open the ports in the provider's own firewall.
- Doctor warns when UFW is also on, or another firewall still rejects traffic.

**Tested on** a real Oracle Cloud server (1 GB, Ubuntu 24.04), installed with the public one-line command, plus the four test systems.

## v0.1.1 (2026-11-29)

**Fixed**
- **The one-line install failed on every server.** The installer read the system's `/etc/os-release`, whose `VERSION` setting replaced the installer's own, so it asked GitHub for a release called "24.04.5 LTS (Noble Numbat)". It now reads that file in a subshell. Found by the first real install, on an Oracle Cloud server; earlier tests had used a local build of the program.

**Added**
- `--download-only=DIR`: download and check the program on a machine with internet access, then install it on a server without, using `--binary`.
- CI and every release now run the installer's real download path, so this can't break silently again.
- Live tests take the owner password from `OWN_TEST_PASSWORD`, for test servers the internet can reach.

## v0.1.0 (2026-11-29): first public beta

The core panel: from a fresh Debian or Ubuntu server to live sites.

**Install and setup**
- One-line installer: checks the server, installs only what the panel needs, prints a one-time setup link. Safe to run again.
- Setup wizard: the owner account, two-factor sign-in, then a starting set (WordPress, Laravel, Static or Bare minimum).

**Sites, databases and certificates**
- Sites on OpenLiteSpeed, each with its own Linux user and folder. Each site's PHP (8.1 to 8.5) runs as that user, and switching versions takes effect on the next request.
- MariaDB databases, each with its own user limited to that database and to the server itself.
- Free Let's Encrypt certificates, renewed by themselves.
- A bin that keeps deleted sites for 7 days.

**Backups**
- Encrypted restic snapshots of each site's files and databases, on a schedule or on demand.
- Restore takes a safety snapshot first, checks the site still loads, and puts it back automatically if it doesn't.

**Remote access**
- Tailscale for your own devices: the panel's private address with a QR code, and an option to hide the panel from the internet.
- Cloudflare Tunnel with your own domain, without opening ports.
- Share links: a temporary public address for any site, with a QR code, no account needed.

**Safety**
- Firewall (nftables) that keeps SSH open and undoes a change after 90 seconds if it cuts the panel off.
- Two processes: an unprivileged panel and a root helper with a fixed list of checked actions.
- Owners, admins and members with per-site levels; API tokens limited to chosen sites; an append-only activity log.
- Package repositories pinned by key fingerprint.

**Packages and health**
- A package manager showing measured memory and disk use for each package. Redis stands in for Valkey where the system doesn't package Valkey.
- Doctor: a check-up with the fix for each problem.

**Project**
- CI on every change: vet, race-checked tests, amd64 and arm64 builds, arm64 tests under emulation, shellcheck.
- Releases built by GitHub Actions with SHA-256 checksums; the website at https://zaimzamzuri.github.io/project-own serves the installer.
- Contributions under the Developer Certificate of Origin.

**Tested on:** fresh Debian 12 and 13 and Ubuntu 22.04 and 24.04 (113 live checks each), and Debian 13 limited to 1 GB of memory.

## Development history

Everything before v0.1.0 happened on 2026-11-29, in this order:

1. **Groundwork.** The privileged helper, the OpenLiteSpeed config generator, MariaDB and backups.
2. **Firewall.** SSH safeguard and automatic undo; fixed backup retention.
3. **Web panel.** API, sign-in with two-factor, roles, API tokens, background jobs, Doctor and the interface.
4. **Installer and certificates.** The one-line installer and Let's Encrypt.
5. **First browser walkthrough.** It found and fixed:
   - confirm dialogs that never confirmed
   - styles blocked by the panel's own security policy
   - a PHP switch that applied late
   - packages that could be removed while still in use
6. **Docs and live tests.** README, security policy, third-party notices.
7. **Remote access, saved sessions, release pipeline, website and DCO.** Saved sessions mean a restart no longer signs everyone out. The panel's memory dropped from 59 MB to 19 MB by handing back password-hashing memory.
8. **Second browser walkthrough.** It found and fixed a button that wouldn't hide and stray "null" text.
9. **Testing on four systems.** It found and fixed:
   - short backup IDs from the older restic on Ubuntu 22.04, which would have broken the automatic undo of a failed restore
   - a scheduled backup that ran right after a manual one
10. **1 GB test.** Every live test passed in a machine limited to 1 GB of memory.
