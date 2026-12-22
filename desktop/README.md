# Project OWN Desktop

**Project OWN (Open Web Node), on your own PC**, for building sites locally with the same stack as your server: OpenLiteSpeed, PHP 8.1 to 8.5, MariaDB, Valkey, Node.js, Python and the same panel. When a site is ready, share it with a link or a tunnel, or deploy it to your server from Git. Or **host your sites from this PC**: an old Windows laptop or a spare PC serves them to the whole internet, as it is, with nothing to wipe for Linux and no router settings.

> **Status: early beta, for Windows 10 and 11.** A Mac version is planned. (On a Linux desktop you can already run the installer with `--desktop`.)

## Install

In PowerShell:

```powershell
irm https://zaimzamzuri.my/project-own/win | iex
```

It downloads `OwnDesktop.exe` from the latest release, checks it against the release's SHA-256, puts it in `%LOCALAPPDATA%\Programs\Project OWN Desktop` (no administrator rights), adds it to the Start menu and to Settings › Apps, and opens it. Nothing else on the PC changes until you click **Set up**. Run it again to update the app; read it first at [site/win](../site/win).

Or download [OwnDesktop.exe](https://github.com/zaimzamzuri/project-own/releases/latest/download/OwnDesktop.exe) yourself. It isn't signed with a paid certificate yet, so Windows may say "Windows protected your PC" when you open a downloaded copy: **More info**, then **Run anyway**.

It needs what WSL 2 needs: 64-bit Windows 11, or Windows 10 version 2004 or newer, with virtualization switched on in the PC's firmware (BIOS).

## How it works

```text
Windows
 ├── OwnDesktop.exe        the window and tray icon: set up, start, stop, open the panel
 └── WSL (Windows' built-in Linux)
      └── "ProjectOWN"     Debian, from Microsoft's WSL catalogue
           └── Project OWN, installed with --desktop
                ├── the panel, on localhost:8443 only
                └── your sites, at http://NAME.localhost
```

- **Nothing to configure.** Set up turns on WSL if it's off (Windows asks for permission and a restart once), installs Debian as its own WSL system called `ProjectOWN`, turns on systemd there, and runs Project OWN's normal installer with `--desktop`.
- **No passwords to remember, no certificate warning.** In desktop mode the panel only answers this PC, at `http://localhost:8443` (browsers trust plain HTTP on localhost), so it needs no setup link, certificate or two-factor sign-in. **Open panel** signs you in with a one-time link (from `sudo own desktop-link`), which works once, for two minutes.
- **Sites at NAME.localhost.** Browsers send every `*.localhost` name to the computer they run on, and WSL passes it on to Project OWN, so `http://shop.localhost` just works, with no hosts file to edit. A real domain works too, through a share link or Cloudflare Tunnel.
- **Uses memory only while running.** Stop shuts the Linux system down. Start with Windows (in the tray) is a tick box.
- **Your files** are in the **Sites folder** (`\\wsl.localhost\ProjectOWN\srv\own\sites`), and **Terminal** opens a shell there.
- **Remove from this PC** deletes the `ProjectOWN` WSL system with everything in it, after asking twice.

If another program on Windows already uses port 80 or 443 (another local web server, or IIS), stop it, or sites won't open at `http://NAME.localhost`. The panel still works.

## Host sites from this PC

An old Windows laptop or a spare PC can be your server, as it is:

1. Tick **Start with Windows** and **Keep this PC awake while it runs**, and keep it plugged in. Keep awake asks Windows not to sleep while Project OWN runs (the screen still turns off); it changes no settings and needs no admin rights.
2. In the panel, add each site with its own domain.
3. On the panel's **Remote access** page, install **Cloudflare Tunnel** and connect it (your domain's DNS at Cloudflare, with a free account; see [Remote access](https://zaimzamzuri.my/project-own/docs/security.html#tunnel)). Visitors reach your sites through Cloudflare, which gives them a certificate; the PC opens the connection itself, so nothing is opened on your router and no fixed IP address is needed.

The panel stays on the PC only, in desktop mode: nobody on the internet can reach it. **Host sites from this PC…** in the window says the same. Good to know: closing a laptop's lid still puts it to sleep unless Windows' power options say *Do nothing*, and Windows Update restarts the PC now and then; Project OWN comes back when you sign in.

## Build

```bat
desktop\windows\build.bat
```

It uses the C# compiler that ships with Windows (.NET Framework 4), so there's nothing to install. The program is one file, [windows/OwnDesktop.cs](windows/OwnDesktop.cs), written in C# 5 for that compiler.

## Desktop mode, for the curious

`install.sh --desktop` (remembered in `/etc/own/desktop` for later upgrades) makes the panel listen on 127.0.0.1 only, over plain HTTP (browsers trust http://localhost, so there is no certificate warning), and turns on:

- `sudo own desktop-link [NAME]`: a one-time sign-in link, making the owner (called NAME, or `owner`) the first time
- no two-factor requirement, since nothing but this PC can reach the panel
- `.localhost` sites skip the DNS and certificate checks that only make sense on a server

Everything else is the same Project OWN as on a server.
