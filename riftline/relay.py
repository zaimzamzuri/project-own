#!/usr/bin/env python3
"""Riftline relay.

Carries a game's UDP traffic to one game server per session and sends the
server's replies back. It serves only clients that know its key, refuses
private addresses and ports below 1024, and is rate-limited, so it can't be
used as an open proxy or for web traffic.

Install it on a Linux server with one line (it sets up a service, makes a
key and prints the relay code):

  curl -fsSL https://zaimzamzuri.github.io/riftline/relay | sudo bash

On Project OWN (Open Web Node) it's the "Riftline relay" app instead. Or run
it by hand:

  python3 relay.py --new-key > relay.key
  python3 relay.py --key-file relay.key

Standard library only. Python 3.7 or newer. MIT License.
https://github.com/zaimzamzuri/riftline
"""

import argparse
import ipaddress
import os
import re
import secrets
import selectors
import socket
import struct
import subprocess
import sys
import threading
import time

VERSION = "1.0.0"
DEFAULT_PORT = 29870
MAGIC = b"GR"
PROTOCOL = 1
# magic, protocol version, kind, session, sequence: 16 bytes
HEADER = struct.Struct("!2sBBQI")
OPEN, OPENED, REFUSED, DATA, PROBE, PING, PING_RESULT, CLOSE = range(1, 9)

SESSION_PPS = 1500          # packets a second, per session
SESSION_BYTES = 1_000_000   # bytes a second, per session (8 Mbit/s)


def log(text):
    print(time.strftime("%Y-%m-%d %H:%M:%S"), text, flush=True)


def public_address(text):
    """The address if it's a public unicast address, else None."""
    try:
        a = ipaddress.ip_address(text)
    except ValueError:
        return None
    if a.version == 6 and a.ipv4_mapped:
        a = a.ipv4_mapped
    if not a.is_global or a.is_multicast:
        return None
    return a


class Bucket:
    """Token bucket: `rate` a second, up to `burst` saved up."""

    def __init__(self, rate, burst):
        self.rate, self.burst = rate, burst
        self.tokens, self.at = burst, time.monotonic()

    def take(self, amount=1.0):
        now = time.monotonic()
        self.tokens = min(self.burst, self.tokens + (now - self.at) * self.rate)
        self.at = now
        if self.tokens < amount:
            return False
        self.tokens -= amount
        return True


class Dedup:
    """Keeps the first copy of each sequence number in a sliding window."""

    WINDOW = 2048
    FULL = (1 << WINDOW) - 1

    def __init__(self):
        self.top = None
        self.seen = 0  # bit n set: top - n has arrived

    def accept(self, seq):
        if self.top is None or seq > self.top:
            shift = self.WINDOW if self.top is None else seq - self.top
            self.seen = ((self.seen << shift) | 1) & self.FULL if shift < self.WINDOW else 1
            self.top = seq
            return True
        back = self.top - seq
        if back >= self.WINDOW or (self.seen >> back) & 1:
            return False
        self.seen |= 1 << back
        return True


class Session:
    def __init__(self, sid, target, client, upstream, twice):
        self.sid = sid
        self.target = target
        self.paths = [client]
        self.upstream = upstream
        self.twice = twice
        self.dedup = Dedup()
        self.seq = 0
        self.last = time.monotonic()
        self.packets = Bucket(SESSION_PPS, SESSION_PPS / 4)
        self.bytes = Bucket(SESSION_BYTES, SESSION_BYTES / 4)


def icmp_checksum(data):
    if len(data) % 2:
        data += b"\0"
    total = sum(struct.unpack("!%dH" % (len(data) // 2), data))
    total = (total >> 16) + (total & 0xFFFF)
    total += total >> 16
    return ~total & 0xFFFF


def ping_many(ip, count, gap=0.15, timeout=1.0, ifindex=None):
    """Round trips to `ip` in ms (None when lost), with ICMP echo."""
    sock, raw = None, False
    for kind in ("dgram", "raw"):
        try:
            if kind == "dgram":
                sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM, socket.IPPROTO_ICMP)
            else:
                sock = socket.socket(socket.AF_INET, socket.SOCK_RAW, socket.IPPROTO_ICMP)
                raw = True
            break
        except OSError:
            sock = None
    if sock is None:
        return ping_command(ip, count, gap, timeout)
    try:
        if ifindex and sys.platform == "win32":
            sock.setsockopt(socket.IPPROTO_IP, 31, socket.htonl(ifindex))  # IP_UNICAST_IF
        if raw and sys.platform == "win32":
            sock.bind(("0.0.0.0", 0))
        ident = os.getpid() & 0xFFFF
        base = secrets.randbelow(0xF000)
        results = []
        for i in range(count):
            seq = (base + i) & 0xFFFF
            body = struct.pack("!d", time.time()) + b"riftline!"
            head = struct.pack("!BBHHH", 8, 0, 0, ident, seq)
            packet = struct.pack("!BBHHH", 8, 0, icmp_checksum(head + body), ident, seq) + body
            start = time.perf_counter()
            rtt = None
            try:
                sock.sendto(packet, (ip, 0))
                deadline = start + timeout
                while True:
                    left = deadline - time.perf_counter()
                    if left <= 0:
                        break
                    sock.settimeout(left)
                    try:
                        data, addr = sock.recvfrom(2048)
                    except socket.timeout:
                        break
                    if raw:
                        data = data[(data[0] & 0x0F) * 4:]
                    if len(data) < 8 or data[0] != 0 or addr[0] != ip:
                        continue
                    got_id, got_seq = struct.unpack("!HH", data[4:8])
                    if got_seq == seq and (not raw or got_id == ident):  # the kernel picks the id for dgram sockets
                        rtt = (time.perf_counter() - start) * 1000.0
                        break
            except OSError:
                pass
            results.append(rtt)
            rest = gap - (time.perf_counter() - start)
            if rest > 0 and i + 1 < count:
                time.sleep(rest)
        return results
    finally:
        sock.close()


def ping_command(ip, count, gap, timeout):
    """Fallback when ICMP sockets aren't allowed: the system's ping command."""
    results = []
    for _ in range(count):
        if sys.platform == "win32":
            cmd = ["ping", "-n", "1", "-w", str(int(timeout * 1000)), ip]
        else:
            cmd = ["ping", "-c", "1", "-W", str(max(1, round(timeout))), ip]
        try:
            text = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout + 2).stdout
        except (OSError, subprocess.SubprocessError):
            text = ""
        m = re.search(r"time[=<]\s*([\d.]+)\s*ms", text)
        results.append(float(m.group(1)) if m else None)
        time.sleep(gap)
    return results


def parse_target(body):
    """flags (1), key length (1), key, address length (1), address, port (2)."""
    try:
        flags, key_len = body[0], body[1]
        key = bytes(body[2:2 + key_len])
        at = 2 + key_len
        addr_len = body[at]
        raw = bytes(body[at + 1:at + 1 + addr_len])
        at += 1 + addr_len
        (port,) = struct.unpack("!H", body[at:at + 2])
        family = socket.AF_INET if addr_len == 4 else socket.AF_INET6
        return flags, key, socket.inet_ntop(family, raw), port
    except (IndexError, ValueError, OSError, struct.error):
        return None


class Relay:
    def __init__(self, args, key):
        self.key = key.encode()
        self.max_sessions = args.max_sessions
        self.per_client = args.per_client
        self.idle = args.idle
        self.allow_private = args.allow_private
        self.ifindex = args.bind_ifindex
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
        self.sock.bind((args.listen, args.port))
        if sys.platform == "win32":
            try:  # don't let an ICMP "port unreachable" turn into an error on the next read
                self.sock.ioctl(socket.SIO_UDP_CONNRESET, False)
            except (AttributeError, OSError):
                pass
        self.selector = selectors.DefaultSelector()
        self.selector.register(self.sock, selectors.EVENT_READ, None)
        self.sessions = {}
        self.probe_limits = {}
        self.ping_limits = {}

    def send(self, data, addr):
        try:
            self.sock.sendto(data, addr)
        except OSError:
            pass

    def reply(self, kind, sid, text, addr):
        self.send(HEADER.pack(MAGIC, PROTOCOL, kind, sid, 0) + text.encode(), addr)

    def allow(self, limits, ip, rate, burst):
        bucket = limits.get(ip)
        if bucket is None:
            bucket = limits[ip] = Bucket(rate, burst)
        return bucket.take()

    def serve(self):
        swept = time.monotonic()
        while True:
            for key, _ in self.selector.select(timeout=1.0):
                if key.data is None:
                    self.from_client()
                else:
                    self.from_server(key.data)
            now = time.monotonic()
            if now - swept >= 5:
                self.sweep(now)
                swept = now

    def from_client(self):
        try:
            data, addr = self.sock.recvfrom(65535)
        except OSError:
            return
        if len(data) < HEADER.size:
            return
        magic, proto, kind, sid, seq = HEADER.unpack_from(data)
        if magic != MAGIC or proto != PROTOCOL:
            return
        body = memoryview(data)[HEADER.size:]
        if kind == DATA:
            s = self.sessions.get(sid)
            if s is None or addr not in s.paths:
                return
            s.last = time.monotonic()
            if not s.dedup.accept(seq):
                return
            if not s.packets.take() or not s.bytes.take(len(body)):
                return
            try:
                s.upstream.send(body)
            except OSError:
                pass
        elif kind == PROBE:
            if self.allow(self.probe_limits, addr[0], 60, 120):
                self.send(data, addr)
        elif kind == OPEN:
            self.open(sid, body, addr)
        elif kind == PING:
            self.ping(sid, body, addr)
        elif kind == CLOSE:
            s = self.sessions.get(sid)
            if s is not None and addr in s.paths:
                self.close(s)

    def open(self, sid, body, addr):
        target = parse_target(body)
        if target is None:
            return
        flags, key, ip, port = target
        if not secrets.compare_digest(key, self.key):
            return self.reply(REFUSED, sid, "wrong key", addr)
        s = self.sessions.get(sid)
        if s is not None:  # the same session again, or from a second path
            if s.target != (ip, port):
                return self.reply(REFUSED, sid, "a session has one game server", addr)
            if addr not in s.paths:
                if len(s.paths) >= 2:
                    return self.reply(REFUSED, sid, "a session has at most two paths", addr)
                s.paths.append(addr)
            s.last = time.monotonic()
            return self.reply(OPENED, sid, "ok", addr)
        if port < 1024:
            return self.reply(REFUSED, sid, "ports below 1024 are not relayed", addr)
        if not self.allow_private and public_address(ip) is None:
            return self.reply(REFUSED, sid, "not a public address", addr)
        mine = sum(1 for x in self.sessions.values() if x.paths[0][0] == addr[0])
        if len(self.sessions) >= self.max_sessions or mine >= self.per_client:
            return self.reply(REFUSED, sid, "too many sessions", addr)
        family = socket.AF_INET6 if ":" in ip else socket.AF_INET
        upstream = socket.socket(family, socket.SOCK_DGRAM)
        try:
            if self.ifindex and sys.platform == "win32" and family == socket.AF_INET:
                upstream.setsockopt(socket.IPPROTO_IP, 31, socket.htonl(self.ifindex))
            upstream.connect((ip, port))
            upstream.setblocking(False)
        except OSError as e:
            upstream.close()
            return self.reply(REFUSED, sid, "can't reach the server: %s" % e.strerror, addr)
        s = Session(sid, (ip, port), addr, upstream, bool(flags & 1))
        self.sessions[sid] = s
        self.selector.register(upstream, selectors.EVENT_READ, s)
        log("open  %016x  %s -> %s:%d%s" % (sid, addr[0], ip, port, "  (every packet twice)" if s.twice else ""))
        self.reply(OPENED, sid, "ok", addr)

    def from_server(self, s):
        try:
            data = s.upstream.recv(65535)
        except OSError:
            return
        s.seq = (s.seq + 1) & 0xFFFFFFFF
        packet = HEADER.pack(MAGIC, PROTOCOL, DATA, s.sid, s.seq) + data
        for path in s.paths:
            self.send(packet, path)
            if s.twice:
                self.send(packet, path)

    def ping(self, sid, body, addr):
        target = parse_target(body)
        if target is None:
            return
        count, key, ip, _ = target
        if not secrets.compare_digest(key, self.key):
            return
        if not self.allow(self.ping_limits, addr[0], 2, 6):
            return
        if not self.allow_private and public_address(ip) is None:
            return
        count = max(1, min(count, 10))

        def work():
            rtts = ping_many(ip, count, ifindex=self.ifindex)
            out = bytes([len(rtts)]) + b"".join(
                struct.pack("!H", 0xFFFF if r is None else min(0xFFFE, int(round(r * 10)))) for r in rtts)
            self.send(HEADER.pack(MAGIC, PROTOCOL, PING_RESULT, sid, 0) + out, addr)

        threading.Thread(target=work, daemon=True).start()

    def close(self, s):
        self.sessions.pop(s.sid, None)
        try:
            self.selector.unregister(s.upstream)
        except (KeyError, ValueError):
            pass
        s.upstream.close()
        log("close %016x" % s.sid)

    def sweep(self, now):
        for s in [x for x in self.sessions.values() if now - x.last > self.idle]:
            self.close(s)
        for limits in (self.probe_limits, self.ping_limits):
            for ip in [k for k, b in limits.items() if now - b.at > 60]:
                del limits[ip]


def public_ipv4():
    """This server's public IPv4 address, as a STUN server sees it (no web
    service involved), or None."""
    for host, port in (("stun.l.google.com", 19302), ("stun.cloudflare.com", 3478)):
        try:
            with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as s:
                s.settimeout(2.0)
                tid = secrets.token_bytes(12)
                s.sendto(struct.pack("!HHI", 1, 0, 0x2112A442) + tid, (socket.gethostbyname(host), port))
                data = s.recv(2048)
        except OSError:
            continue
        if len(data) < 20 or data[:2] != b"\x01\x01" or data[8:20] != tid:
            continue
        at = 20
        while at + 4 <= len(data):
            kind, length = struct.unpack("!HH", data[at:at + 4])
            value = data[at + 4:at + 4 + length]
            if kind == 0x0020 and length >= 8 and value[1] == 1:  # XOR-MAPPED-ADDRESS, IPv4
                return socket.inet_ntoa(struct.pack("!I", struct.unpack("!I", value[4:8])[0] ^ 0x2112A442))
            if kind == 0x0001 and length >= 8 and value[1] == 1:  # MAPPED-ADDRESS
                return socket.inet_ntoa(value[4:8])
            at += 4 + length + (-length % 4)
    return None


def main():
    ap = argparse.ArgumentParser(description="Riftline relay %s" % VERSION)
    ap.add_argument("--port", type=int, default=int(os.environ.get("GR_PORT", DEFAULT_PORT)))
    ap.add_argument("--listen", default="0.0.0.0")
    ap.add_argument("--key", default=os.environ.get("GR_KEY"), help="the key clients must send")
    ap.add_argument("--key-file", help="read the key from this file")
    ap.add_argument("--max-sessions", type=int, default=64)
    ap.add_argument("--per-client", type=int, default=8, help="sessions per client address")
    ap.add_argument("--idle", type=int, default=60, help="seconds of silence before a session closes")
    ap.add_argument("--new-key", action="store_true", help="print a new random key and exit")
    ap.add_argument("--public-ip", action="store_true", help="print this server's public IPv4 address (asked over STUN) and exit")
    ap.add_argument("--allow-private", action="store_true", help=argparse.SUPPRESS)  # tests on one machine only
    ap.add_argument("--bind-ifindex", type=int, help=argparse.SUPPRESS)  # Windows tests: send out this interface
    args = ap.parse_args()

    if args.new_key:
        print(secrets.token_urlsafe(18))
        return
    if args.public_ip:
        ip = public_ipv4()
        if ip is None:
            sys.exit("riftline-relay: couldn't learn the public address over STUN")
        print(ip)
        return
    key = args.key
    if args.key_file:
        with open(args.key_file, encoding="utf-8") as f:
            key = f.read().strip()
    if not key or len(key) < 8:
        sys.exit("riftline-relay: give a key of at least 8 characters with --key or --key-file")
    if not re.fullmatch(r"[A-Za-z0-9_\-]+", key):
        sys.exit("riftline-relay: use only letters, digits, - and _ in the key")

    relay = Relay(args, key)
    log("Riftline relay %s listening on UDP %s:%d" % (VERSION, args.listen, args.port))
    try:
        relay.serve()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
