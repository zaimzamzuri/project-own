# Game Route relay

**Game Route** is a Windows app for lower, steadier ping in online games. It sends a game's traffic through a relay you run, on a better path than your internet provider's: a server closer to the game's servers, or one that goes around a congested route. The **relay** is the server side, and on Project OWN (Open Web Node) it's an app you install with one click.

The relay is [`relay.py`](relay.py): one small program in standard-library Python, with nothing else to install.

## On Project OWN

1. In the panel, open **Apps**, find **Game Route relay** under Games, and choose **Install**. There are no settings to choose and no licence to accept.
2. The panel shows the **relay code**, such as `gr1:203.0.113.7:29870:Xq3...`. It holds the server's address, the relay's port and its key.
3. In Game Route, choose **Add relay** and paste the code.

What the panel does for you:

- Opens **UDP port 29870** in the firewall (or the next free port, for a second relay) and closes it when the relay is removed. At a cloud provider (Oracle, AWS, Google, Azure), open the same port in the provider's own firewall too.
- Makes a **random key** and keeps it in a root-only file on the server, never in the panel's own data. **Relay code** on the Apps page shows the code again whenever you need it, for example for a friend. Anyone with the code can use the relay, so share it only with people you know. To change the key, remove the relay and install it again.
- Runs it in Docker from the official Python image, pinned to a version, as the `nobody` user with every privilege dropped. Docker's log for it is capped at 30 MB.
- Uses about 14 MB of memory (measured on Debian 13) and 75 MB of disk for the Python image, so it fits on the smallest server.
- The code uses the address you opened the panel at, so open the panel by the server's public address or name before copying it. (Game Route reads names and IPv4 addresses.)

A relay doesn't belong on Project OWN Desktop: a relay on your own PC can't give the game a better path, so the panel doesn't offer it there.

## Anywhere else

Any Linux server with Python 3.7 or newer can run it:

```sh
python3 relay.py --new-key > /etc/gameroute-relay.key   # make a key
python3 relay.py --key-file /etc/gameroute-relay.key     # listens on UDP 29870
```

Then open UDP 29870 in the firewall, and give Game Route the code `gr1:SERVER:29870:KEY`. Options: `--port`, `--listen`, `--max-sessions` (64), `--per-client` (8 sessions per player address) and `--idle` (60 seconds before a quiet session closes). The key can also come from `GR_KEY`.

## What it will and won't carry

The relay is built so that it can't be used as an open proxy:

- It answers only apps that send its key. A wrong key gets a refusal and nothing else.
- Each session carries one game's packets to **one game server** and its replies back, on up to two paths from the player (two internet connections, for a backup path).
- It refuses **private addresses** (nothing inside the server's own network, including the server itself) and **ports below 1024**, so no web, mail or DNS traffic.
- Each session is limited to 1,500 packets and 1 MB a second, plenty for any game. There are at most 64 sessions, 8 from one player address.
- It can measure a path for Game Route: it echoes probe packets back, and pings a game server's public address (up to 10 echoes at a time, and at most twice a second for each player) so Game Route can pick the fastest relay.
- It logs when sessions open and close, with the player's address and the game server's. It never logs what's in the packets.

## The protocol

Every packet starts with a 16-byte header: `GR`, the protocol version (1), the kind of packet, a 64-bit session number and a 32-bit sequence number, all big-endian.

| Kind | Direction | What it is |
|---|---|---|
| 1 `OPEN` | to the relay | Open a session: flags (bit 0: send every reply twice), the key's length and the key, the game server's address (4 or 16 bytes, after its length) and port |
| 2 `OPENED` | from the relay | The session is open |
| 3 `REFUSED` | from the relay | Why not, in plain text: a wrong key, a private address, a low port, too many sessions |
| 4 `DATA` | both ways | One of the game's packets. The relay drops copies of a packet it has already passed on (a window of 2,048), so a player can send each one twice on bad connections |
| 5 `PROBE` | both ways | Echoed back as it is, to measure the path |
| 6 `PING` | to the relay | Ping this address: the same body as `OPEN`, with the count in place of the flags |
| 7 `PING_RESULT` | from the relay | The count, then each round trip in tenths of a millisecond (65535 if lost) |
| 8 `CLOSE` | to the relay | Close the session. Quiet sessions close by themselves after a minute |

The live test, [`test/live/test-relay.sh`](../test/live/test-relay.sh), speaks this protocol to a freshly installed relay: it checks the refusals, carries a real STUN request to Google and back, makes sure a stranger can't use someone else's session, and pings through it.

## Licence

`relay.py` is under the MIT License, like the Game Route app it came from, so either project can carry it; its notice is in [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md). The rest of Project OWN, this package's Go code included, is AGPL-3.0.
