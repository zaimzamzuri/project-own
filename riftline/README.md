# Riftline relay

**[Riftline](https://github.com/zaimzamzuri/riftline)** is a free Windows app for lower, steadier ping in online games. It sends a game's traffic through a relay you run, on a better path than your internet provider's: a server closer to the game's servers, or one that goes around a congested route. The **relay** is the server side, and on Project OWN (Open Web Node) it's an app you install with one click.

The relay is [`relay.py`](relay.py): one small program in standard-library Python, kept the same as [Riftline's own copy](https://github.com/zaimzamzuri/riftline/blob/main/relay/relay.py).

## On Project OWN

1. In the panel, open **Apps**, find **Riftline relay** under Games, and choose **Install**. There are no settings to choose and no licence to accept.
2. The panel shows the **relay code**, such as `rift1:203.0.113.7:29870:Xq3...`. It holds the server's address, the relay's port and its key.
3. On your Windows PC, get Riftline (in PowerShell: `irm https://zaimzamzuri.github.io/riftline/win | iex`), choose **Add relay** and paste the code.

What the panel does for you:

- Opens **UDP port 29870** in the firewall (or the next free port, for a second relay) and closes it when the relay is removed. At a cloud provider (Oracle, AWS, Google, Azure), open the same port in the provider's own firewall too.
- Makes a **random key** and keeps it in a root-only file on the server, never in the panel's own data. **Relay code** on the Apps page shows the code again whenever you need it, for example for a friend. Anyone with the code can use the relay, so share it only with people you know. To change the key, remove the relay and install it again.
- Runs it in Docker from the official Python image, pinned to a version, as the `nobody` user with every privilege dropped. Docker's log for it is capped at 30 MB.
- Uses about 14 MB of memory (measured on Debian 13) and 75 MB of disk for the Python image, so it fits on the smallest server.
- The code uses the address you opened the panel at, so open the panel by the server's public address or name before copying it. (Riftline reads names and IPv4 addresses.)

A relay doesn't belong on Project OWN Desktop: a relay on your own PC can't give the game a better path, so the panel doesn't offer it there.

Riftline was called **Game Route** while it was being built, and Project OWN 0.15.0 installed it as "Game Route relay" with `gr1:` codes. Those relays keep working and now show as Riftline relays; Riftline reads both kinds of code.

## Without Project OWN

Any Linux server with systemd can run it in one line, which installs it as a locked-down service and prints the code:

```sh
curl -fsSL https://zaimzamzuri.github.io/riftline/relay | sudo bash
```

What it will and won't carry, its protocol and its options are in [Riftline's relay README](https://github.com/zaimzamzuri/riftline/blob/main/relay/README.md). In short: it serves only apps that send its key, carries each session to one game server, refuses private addresses (the server itself included) and ports below 1024, and holds each session to 1,500 packets and 1 MB a second.

The live test, [`test/live/test-relay.sh`](../test/live/test-relay.sh), speaks Riftline's protocol to a freshly installed relay: it checks the refusals, carries a real STUN request to Google and back, makes sure a stranger can't use someone else's session, and pings through it.

## Licence

`relay.py` is Riftline's, under the MIT License; its notice is in [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md). The rest of Project OWN, this package's Go code included, is AGPL-3.0.
