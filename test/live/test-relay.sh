#!/bin/bash
# The Riftline relay app: installed with no licence to accept, it opens
# its UDP port, runs locked down (as nobody, with no privileges), and
# gives a relay code that can be shown again. Then a client speaks Game
# Route's protocol to it: a wrong key, a private address and a low port are
# refused; a real session carries a STUN request to Google and back; a
# stranger can't use someone else's session; and a ping through the relay
# answers. Run after e2e.sh. Internet access.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-relay; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 1200); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -2 | sed 's/^/     | /'
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- installing"
R=$(post POST /api/apps '{"name":"riftline-relay"}')
ID=$(echo "$R" | jq -r .appId)
JOB=$(echo "$R" | jq -r .job)
if job "$JOB"; then ok "installed, with no licence to accept"; else bad "install the relay"; echo "     $R"; fi
CODE=$(c "$P/api/jobs/$JOB" | jq -r '.result.relayCode // ""')
KEY=${CODE##*:}
PUB=$(jq -r --arg id "$ID" '.apps[] | select(.id==$id) | .public' /var/lib/own/state.json)
check "it took the usual port ($PUB)" "[ \"$PUB\" = 29870/udp ]"
check "the firewall opens that port" "nft list table inet own_filter | grep -Eq 'udp dport 29870 accept'"
check "the relay code has the address the panel was opened at, the port and the key" "echo '$CODE' | grep -Eq '^rift1:127\.0\.0\.1:29870:[A-Za-z0-9_-]{16,64}$'"
check "the code can be shown again, the same" "[ \"\$(c $P/api/apps/$ID/relay-code | jq -r .code)\" = '$CODE' ]"
check "the panel lists it, running, as a relay" "c $P/api/apps | jq -e --arg id $ID '.installed[] | select(.id==\$id) | .status.running and .relay and .public == \"29870/udp\"' >/dev/null"
check "the key isn't in the panel's state" "[ -n '$KEY' ] && ! grep -qF -- '$KEY' /var/lib/own/state.json"
CT=$(docker ps -q --filter "label=com.docker.compose.project=own-$ID" | head -1)
check "it runs as nobody, with no privileges" \
  "docker inspect -f '{{.Config.User}} {{.HostConfig.CapDrop}} {{.HostConfig.SecurityOpt}}' $CT | grep -Eq '^65534:65534 \[(ALL|all)\] \[no-new-privileges(:true)?\]$'"
check "and can't change the program" "! docker exec $CT sh -c 'echo x >> /relay/relay.py' 2>/dev/null"
for _ in $(seq 1 20); do docker logs "$CT" 2>&1 | grep -q 'listening on UDP' && break; sleep 1; done
check "the relay started" "docker logs $CT 2>&1 | grep -q 'listening on UDP 0.0.0.0:29870'"

echo "-- a Riftline client"
IMAGE=$(docker inspect -f '{{.Config.Image}}' "$CT")
cat > /tmp/relay-client.py <<'EOF'
import os, socket, struct, sys, time
PORT, KEY = int(sys.argv[1]), sys.argv[2].encode()
CAN_PING = sys.argv[3] == "1"
H = struct.Struct("!2sBBQI")
OPEN, OPENED, REFUSED, DATA, PROBE, PING, PING_RESULT, CLOSE = range(1, 9)
at = ("127.0.0.1", PORT)
c = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
c.settimeout(3.0)

def recv(s=c):
    try:
        return s.recvfrom(65535)[0]
    except socket.timeout:
        return None

def target(kind, sid, flags, key, ip, port):
    return H.pack(b"GR", 1, kind, sid, 0) + bytes([flags, len(key)]) + key + bytes([4]) + socket.inet_aton(ip) + struct.pack("!H", port)

def check(name, cond):
    print(("PASS " if cond else "FAIL ") + name, flush=True)

def kind(d):
    return H.unpack_from(d)[2] if d and len(d) >= H.size else None

c.sendto(H.pack(b"GR", 1, PROBE, 77, 3) + b"12345678", at)
d = recv()
check("it echoes a probe (for measuring the path)", kind(d) == PROBE and d[16:] == b"12345678")

stun = socket.gethostbyname("stun.l.google.com")
c.sendto(target(OPEN, 1, 0, b"not-the-key", stun, 19302), at)
d = recv()
check("a wrong key is refused", kind(d) == REFUSED and b"wrong key" in d)
c.sendto(target(OPEN, 2, 0, KEY, stun, 53), at)
d = recv()
check("ports below 1024 are refused (no DNS, mail or web)", kind(d) == REFUSED and b"below 1024" in d)
c.sendto(target(OPEN, 3, 0, KEY, "192.168.1.1", 7000), at)
d = recv()
check("private addresses are refused (nothing inside the server's network)", kind(d) == REFUSED and b"public" in d)
c.sendto(target(OPEN, 4, 0, KEY, "172.17.0.1", 8443), at)
d = recv()
check("so is the server itself, seen from Docker", kind(d) == REFUSED and b"public" in d)

c.sendto(target(OPEN, 42, 0, KEY, stun, 19302), at)
d = recv()
check("a session to a public game server opens", kind(d) == OPENED)
tid = os.urandom(12)
c.sendto(H.pack(b"GR", 1, DATA, 42, 1) + struct.pack("!HHI", 1, 0, 0x2112A442) + tid, at)
d = recv()
body = d[16:] if kind(d) == DATA else b""
check("it carries a packet there and the answer back (STUN, from Google)", body[:2] == b"\x01\x01" and body[8:20] == tid)

s2 = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s2.settimeout(1.5)
s2.sendto(H.pack(b"GR", 1, DATA, 42, 2) + struct.pack("!HHI", 1, 0, 0x2112A442) + os.urandom(12), at)
check("a stranger can't use someone else's session", recv(s2) is None and recv() is None)

c.settimeout(10.0)
c.sendto(target(PING, 99, 4, KEY, "1.1.1.1", 0), at)
d = recv()
if kind(d) == PING_RESULT:
    n = d[16]
    rtts = [struct.unpack("!H", d[17 + 2 * i:19 + 2 * i])[0] for i in range(n)]
    print("     ping to 1.1.1.1 through the relay:", [None if r == 0xFFFF else r / 10 for r in rtts], "ms", flush=True)
    check("it answers a ping request with a time for each ping", n == 4)
    if CAN_PING:
        check("a ping through the relay answers (for choosing the best path)", any(r != 0xFFFF for r in rtts))
    else:
        print("     skipped whether the pings come back: this server itself can't ping 1.1.1.1 (its network blocks ping, or it has no ping program to find out)", flush=True)
else:
    check("it answers a ping request with a time for each ping", False)
c.sendto(H.pack(b"GR", 1, CLOSE, 42, 0), at)
time.sleep(0.5)
EOF
# Some networks (GitHub's and other cloud test machines) block ping outright;
# there, only whether the relay answers a ping request can be checked.
CAN_PING=1
if ! command -v ping >/dev/null || ! ping -c 2 -W 3 1.1.1.1 >/dev/null 2>&1; then CAN_PING=0; fi
OUT=$(docker run --rm --network host -v /tmp/relay-client.py:/client.py:ro "$IMAGE" python /client.py 29870 "$KEY" "$CAN_PING" 2>&1)
echo "$OUT" | grep -v '^PASS\|^FAIL'
while read -r line; do
  case $line in PASS*) ok "${line#PASS }" ;; FAIL*) bad "${line#FAIL }" ;; esac
done <<< "$(echo "$OUT" | grep '^PASS\|^FAIL')"
check "the relay logged the session opening and closing" "docker logs $CT 2>&1 | grep -q 'open  ' && docker logs $CT 2>&1 | grep -q 'close '"
echo "-- memory: $(docker stats --no-stream --format '{{.MemUsage}}' "$CT")"

echo "-- removing"
RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$ID?deleteData=1" | jq -r .job)
job "$RJ" >/dev/null
check "removed, and the port closed" "! nft list table inet own_filter | grep -Eq 'udp dport 29870 accept'"
check "nothing of it is left" "[ ! -e /srv/own/apps/$ID ] && ! docker ps -a --format '{{.Names}}' | grep -q own-$ID"
echo "== $pass passed, $fail failed"
