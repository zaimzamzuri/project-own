# Project OWN Desktop

**Project OWN (Open Web Node), on your own PC or Mac**, for building sites locally with the same stack as your server: OpenLiteSpeed, PHP 8.1 to 8.5, MariaDB, Valkey, Node.js, Python and the same panel. When a site is ready, share it with a link or a tunnel, or deploy it to your server from Git. Or **host your sites from this computer**: an old Windows laptop, a spare PC or a Mac mini serves them to the whole internet, as it is, with nothing to wipe for Linux and no router settings.

> **Status: early beta, for Windows 10 and 11, and for Macs with Apple silicon.** (On a Linux desktop you can run the installer with `--desktop`.)

- [Install on Windows](#install-on-windows)
- [Install on a Mac](#install-on-a-mac)
- [How it works](#how-it-works)
- [Host sites from this computer](#host-sites-from-this-computer)
- [Build](#build)

## Install on Windows

In PowerShell:

```powershell
irm https://zaimzamzuri.my/project-own/win | iex
```

It downloads `OwnDesktop.exe` from the latest release, checks it against the release's SHA-256, puts it in `%LOCALAPPDATA%\Programs\Project OWN Desktop` (no administrator rights), adds it to the Start menu and to Settings › Apps, and opens it. Nothing else on the PC changes until you click **Set up**. Run it again to update the app; your sites keep running meanwhile. Read it first at [site/win](../site/win).

Or download [OwnDesktop.exe](https://github.com/zaimzamzuri/project-own/releases/latest/download/OwnDesktop.exe) yourself. It isn't signed with a paid certificate yet, so Windows may say "Windows protected your PC" when you open a downloaded copy: **More info**, then **Run anyway**.

It needs what WSL 2 needs: 64-bit Windows 11, or Windows 10 version 2004 or newer, with virtualization switched on in the PC's firmware (BIOS).

## Install on a Mac

In Terminal:

```sh
curl -fsSL https://zaimzamzuri.my/project-own/mac | sh
```

It downloads `OwnDesktop-mac.zip` from the latest release, checks it against the release's SHA-256, puts **Project OWN Desktop** in Applications (no password asked; in your own Applications folder if your account can't change the shared one) and opens it. Nothing else on the Mac changes until you click **Set up**. Run it again to update the app; sites that were running come back by themselves, seconds later. Read it first at [site/mac](../site/mac).

It needs a Mac with Apple silicon (M1 or newer) and macOS 13 or newer. Set up downloads about 215 MB of Linux, then Project OWN.

Or download [OwnDesktop-mac.zip](https://github.com/zaimzamzuri/project-own/releases/latest/download/OwnDesktop-mac.zip) yourself. It isn't signed with a paid Apple certificate yet, so macOS stops a copy that came through a browser: open it once, then allow it in **System Settings › Privacy & Security** with **Open Anyway**. The line in Terminal doesn't run into that.

## How it works

```text
Windows                                          macOS
 ├── OwnDesktop.exe, the window                   ├── Project OWN Desktop.app, the window
 │   and tray icon                                │   and menu bar icon
 └── WSL, Windows' built-in Linux                 └── a small Linux system, run by macOS itself
      └── "ProjectOWN": Debian, from                   └── Debian's own image for
          Microsoft's WSL catalogue                        virtual machines
           └── Project OWN, installed                       └── Project OWN, installed
               with --desktop                                   with --desktop

                 the panel, on localhost:8443 only
                 your sites, at http://NAME.localhost
```

- **Nothing to configure.** On Windows, Set up turns on WSL if it's off (Windows asks for permission and a restart once), installs Debian as its own WSL system called `ProjectOWN` and turns on systemd there. On a Mac, it downloads Debian's official image, checks it against its SHA-512, and starts it. Then it runs Project OWN's normal installer with `--desktop`. It all takes a few minutes, most of it downloading.
- **No passwords to remember, no certificate warning.** In desktop mode the panel only answers this computer, at `http://localhost:8443` (browsers trust plain HTTP on localhost), so it needs no setup link, certificate or two-factor sign-in. **Open panel** signs you in with a one-time link (from `sudo own desktop-link`), which works once, for two minutes.
- **Sites at NAME.localhost.** Browsers send every `*.localhost` name to the computer they run on, and the app or WSL passes it on to Project OWN, so `http://shop.localhost` just works, with no hosts file to edit. A real domain works too, through a share link or Cloudflare Tunnel.
- **Your files** are behind the **Sites folder** button: `\\wsl.localhost\ProjectOWN\srv\own\sites` on Windows, and **Project OWN Sites** in your home folder on a Mac, there while Project OWN runs. Edit them with the programs you have; the site shows a change at once. **Terminal** opens a shell in the Linux system.
- **Uses memory only while running.** Stop shuts the Linux system down. Starting with Windows, or when you log in to the Mac, is a tick box.
- **Light or dark.** The window looks as your computer does, and changes along with it. **Theme**, at its top, keeps it light or dark instead.
- **Remove from this PC**, or **this Mac**, deletes the Linux system with everything in it, after asking twice.

If another program on the computer already uses port 80 or 443 (another local web server, or IIS), stop it, or sites won't open at `http://NAME.localhost`. The panel still works.

### On a Mac, in more detail

- The Linux system is a virtual machine made with Apple's [Virtualization framework](https://developer.apple.com/documentation/virtualization), so there's no Docker or other program to install. It runs only while the app is open; closing the window leaves both running, with an icon in the menu bar, and **Quit** there stops them.
- The app and Linux talk over a virtual socket, not a network. The app listens on ports 80, 443 and 8443 and passes on only what comes from this Mac: other computers on your network can't reach the panel or the sites, until you share one.
- The sites folder is a network folder (NFS) through a socket only you can open. A new site shows up in it by itself.
- **Memory** in the window is how much Linux may use: automatic is a quarter of the Mac's, from 2 to 4 GB, and it's taken only as it's needed. Its disk grows as you fill it, up to 64 GB.
- Everything it keeps is in `~/Library/Application Support/Project OWN Desktop`, which Remove empties. To remove the app too, drag it to the Trash.

## Host sites from this computer

An old Windows laptop, a spare PC or a Mac mini can be your server, as it is:

1. Tick **Start with Windows** and **Keep this PC awake while it runs** (on a Mac, **Open at login** and **Keep this Mac awake while it runs**), and keep it plugged in. Keep awake asks the system not to sleep while Project OWN runs (the screen still turns off); it changes no settings and needs no admin rights.
2. In the panel, add each site with its own domain.
3. On the panel's **Remote access** page, install **Cloudflare Tunnel** and connect it (your domain's DNS at Cloudflare, with a free account; see [Remote access](https://zaimzamzuri.my/project-own/docs/security.html#tunnel)). Visitors reach your sites through Cloudflare, which gives them a certificate; the computer opens the connection itself, so nothing is opened on your router and no fixed IP address is needed.

The panel stays on that computer only, in desktop mode: nobody on the internet can reach it. **Host sites from this PC…** (or **this Mac…**) in the window says the same.

Good to know: closing a laptop's lid still puts it to sleep, on Windows unless the power options say *Do nothing*, and on a MacBook unless a screen is connected. System updates restart the computer now and then; Project OWN comes back when you sign in.

## Build

On Windows:

```bat
desktop\windows\build.bat
```

It uses the C# compiler that ships with Windows (.NET Framework 4), so there's nothing to install. The program is one file, [windows/OwnDesktop.cs](windows/OwnDesktop.cs), written in C# 5 for that compiler.

On a Mac, with Apple's command line tools (`xcode-select --install`):

```sh
sh desktop/mac/build.sh
```

The program is one file too, [mac/OwnDesktop.swift](mac/OwnDesktop.swift), with no dependencies.

## Desktop mode, for the curious

`install.sh --desktop` (remembered in `/etc/own/desktop` for later upgrades; the Mac app uses `--desktop=mac`) makes the panel listen on 127.0.0.1 only, over plain HTTP (browsers trust http://localhost, so there is no certificate warning), and turns on:

- `sudo own desktop-link [NAME]`: a one-time sign-in link, making the owner (called NAME, or `owner`) the first time
- no two-factor requirement, since nothing but this computer can reach the panel
- `.localhost` sites at plain `http://`, without the DNS and certificate steps that only make sense on a server

Everything else is the same Project OWN as on a server.
