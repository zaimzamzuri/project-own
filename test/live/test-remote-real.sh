#!/bin/bash
# Remote access with real accounts. Skips what it isn't given.
#   OWN_TEST_CF_TOKEN     a Cloudflare Tunnel's token (or its install command,
#                         as Cloudflare shows it); the tunnel's public hostname
#                         should send HTTP to localhost:80. OWN_TEST_CF_HOSTNAME
#                         names it, else it's read from cloudflared's log.
#   OWN_TEST_TS_AUTHKEY   a Tailscale auth key, reusable (a second node joins
#                         to reach the panel through the tailnet).
# The tunnel: connected with the real token, a site served at its hostname
# through Cloudflare with no port opened, gone when the tunnel is turned off.
# Tailscale: the server joins with the key; a second node (userspace, on this
# machine) reaches the panel through the tailnet, signs in there and limits
# the panel to Tailscale; an outside address (a network namespace) is then
# shut out while the tailnet still gets in. Secrets are never printed, and
# must not show up in the activity log, the panel's state or the journal.
# Run after e2e.sh. Leaves no tunnel running and both nodes logged out.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
skip() { echo "SKIP $*"; }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-rreal; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local st
  for _ in $(seq 1 900); do st=$(c "$P/api/jobs/$1" | jq -r .status); [ "$st" != running ] && break; sleep 1; done
  test "$st" = "done"
}
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
login(){ # jar, base URL, curl options...: signs in, prints the CSRF token
  local jar=$1 base=$2; shift 2
  for _ in 1 2; do
    local t
    t=$(curl -sk "$@" -b "$jar" -c "$jar" -X POST -H 'Content-Type: application/json' "$base/api/login" \
      -d "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
    [ -n "$t" ] && [ "$t" != null ] && { echo "$t"; return; }
    sleep $(( 31 - $(date +%s) % 30 ))
  done
}
CSRF=$(login $J $P)
check "signed in" "[ -n \"$CSRF\" ]"
noleak(){ # secret: not in the activity log, the panel's state or the journal
  ! grep -qF "$1" /var/lib/own/audit.log /var/lib/own/state.json 2>/dev/null && ! journalctl --no-pager -q --since '-30min' | grep -qF "$1"
}

if [ -n "${OWN_TEST_CF_TOKEN:-}" ]; then
  echo "-- Cloudflare Tunnel, with a real tunnel"
  TOKEN=${OWN_TEST_CF_TOKEN##* }   # the token alone, for the leak checks
  job "$(post POST /api/packages/install '{"names":["cloudflared"]}' | jq -r .job)"
  check "cloudflared installed" "command -v cloudflared >/dev/null"
  # pasted as Cloudflare shows it for Windows, the way people copy it
  R=$(post PUT /api/remote/tunnel "$(jq -n --arg t "cloudflared.exe service install $TOKEN" '{token:$t}')")
  echo "$R" | jq -e .error >/dev/null && echo "   $(echo "$R" | jq -r .error)"
  for _ in $(seq 1 90); do c $P/api/remote | jq -e '.tunnel.connected' >/dev/null && break; sleep 1; done
  check "the tunnel connects to Cloudflare" "c $P/api/remote | jq -e '.tunnel.connected and .tunnel.running' >/dev/null"
  check "its token is kept root-only, out of the logs and the panel's state" "[ \"\$(stat -c '%a %U' /etc/own/cloudflared.env)\" = '600 root' ] && noleak '$TOKEN'"
  HOST=${OWN_TEST_CF_HOSTNAME:-}
  if [ -z "$HOST" ]; then
    for _ in $(seq 1 20); do
      HOST=$(journalctl -u own-tunnel --no-pager -q | grep -o 'hostname[^,]*' | head -1 | tr -cd 'a-z0-9.\n-' | sed 's/^hostname//')
      [ -n "$HOST" ] && break; sleep 1
    done
  fi
  if [ -z "$HOST" ]; then
    skip "a site through the tunnel: the tunnel has no public hostname (add one in Cloudflare: HTTP, localhost:80)"
  else
    echo "   its public hostname: $HOST"
    S=$(post POST /api/sites "$(jq -n --arg d "$HOST" '{domain:$d,kind:"static"}')")
    job "$(echo "$S" | jq -r .job)"; SID=$(echo "$S" | jq -r .siteId)
    MARK="served through the tunnel $RANDOM$RANDOM"
    ROOT=/srv/own/sites/$HOST/public
    echo "<p>$MARK</p>" > "$ROOT/index.html"; chown "$(stat -c %U "$ROOT")": "$ROOT/index.html"
    for _ in $(seq 1 60); do curl -s -m 10 "https://$HOST/" | grep -qF "$MARK" && break; sleep 2; done
    check "the site answers at https://$HOST through Cloudflare" "curl -s -m 10 'https://$HOST/' | grep -qF '$MARK'"
    post DELETE /api/remote/tunnel '' >/dev/null
    for _ in $(seq 1 30); do curl -s -m 10 "https://$HOST/" | grep -qF "$MARK" || break; sleep 2; done
    check "turned off, it's gone from the internet, and its token with it" "! curl -s -m 10 'https://$HOST/' | grep -qF '$MARK' && [ ! -e /etc/own/cloudflared.env ] && ! systemctl is-active --quiet own-tunnel"
    c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" >/dev/null
  fi
  post DELETE /api/remote/tunnel '' >/dev/null
else
  skip "Cloudflare Tunnel: OWN_TEST_CF_TOKEN not given"
fi

if [ -n "${OWN_TEST_TS_AUTHKEY:-}" ]; then
  echo "-- Tailscale, with a real tailnet"
  KEY=$OWN_TEST_TS_AUTHKEY
  job "$(post POST /api/packages/install '{"names":["tailscale"]}' | jq -r .job)"
  R=$(post POST /api/remote/tailscale "$(jq -n --arg k "$KEY" '{authKey:$k}')")
  echo "$R" | jq -e .error >/dev/null && echo "   $(echo "$R" | jq -r .error)"
  for _ in $(seq 1 60); do c $P/api/remote | jq -e '.tailscale.state=="Running"' >/dev/null && break; sleep 1; done
  T=$(c $P/api/remote | jq -c .tailscale)
  TSIP=$(echo "$T" | jq -r '[.ips[]? | select(startswith("100."))][0] // empty')
  echo "   joined as $(echo "$T" | jq -r .name) at $TSIP"
  check "the server joins the tailnet with the key" "[ -n '$TSIP' ] && echo '$T' | jq -e '.state==\"Running\" and (.tailnet|length>0)' >/dev/null"
  check "the key isn't kept or logged" "noleak '$KEY' && ! grep -rqF '$KEY' /etc/own 2>/dev/null"
  # a second node on this machine, in userspace, reaching the server through the tailnet
  B=/tmp/own-ts-peer; rm -rf $B; mkdir -p $B
  systemctl stop own-ts-peer 2>/dev/null
  systemd-run --quiet --unit=own-ts-peer tailscaled --tun=userspace-networking --socks5-server=127.0.0.1:1055 \
    --state=$B/state --socket=$B/sock --port=0
  sleep 3
  if timeout 60 tailscale --socket=$B/sock up --auth-key="$KEY" --hostname=own-test-peer --accept-dns=false >$B/up.log 2>&1; then
    PB="https://$TSIP:8443"; JB=$B/jar
    viab(){ curl -sk -m 10 --socks5-hostname 127.0.0.1:1055 "$@"; }
    for _ in $(seq 1 30); do viab -o /dev/null "$PB/api/health" && break; sleep 2; done
    check "another node reaches the panel through the tailnet" "viab -o /dev/null -w '%{http_code}' '$PB/api/health' | grep -qx 200"
    CB=$(login "$JB" "$PB" -m 10 --socks5-hostname 127.0.0.1:1055)
    check "and signs in there" "[ -n \"$CB\" ]"
    setb(){ viab -b "$JB" -c "$JB" -X PUT -H 'Content-Type: application/json' -H "X-CSRF-Token: $CB" "$PB/api/remote/panel-access" -d "{\"tailscaleOnly\":$1}"; }
    check "limiting the panel to Tailscale is refused from outside the tailnet" "[ \"\$(post PUT /api/remote/panel-access '{\"tailscaleOnly\":true}' | jq -r .error)\" != null ]"
    setb true >/dev/null
    check "and allowed from inside it" "c $P/api/firewall | jq -e '.panelFrom == [\"tailscale\"]' >/dev/null"
    # an outside address: a network namespace joined to this server
    ip netns del own-out 2>/dev/null; ip link del own-out0 2>/dev/null
    ip netns add own-out; ip link add own-out0 type veth peer name own-out1; ip link set own-out1 netns own-out
    ip addr add 10.251.0.1/30 dev own-out0; ip link set own-out0 up
    ip netns exec own-out ip addr add 10.251.0.2/30 dev own-out1; ip netns exec own-out ip link set own-out1 up
    check "an outside address is shut out" "! ip netns exec own-out curl -sk -m 5 -o /dev/null https://10.251.0.1:8443/api/health"
    check "while the tailnet still gets in" "viab -o /dev/null -w '%{http_code}' '$PB/api/health' | grep -qx 200"
    setb false >/dev/null
    check "opened again from the tailnet" "c $P/api/firewall | jq -e '(.panelFrom // []) | length == 0' >/dev/null && ip netns exec own-out curl -sk -m 5 -o /dev/null https://10.251.0.1:8443/api/health"
    ip netns del own-out 2>/dev/null; ip link del own-out0 2>/dev/null
    tailscale --socket=$B/sock logout >/dev/null 2>&1
  else
    skip "the second node couldn't join ($(tail -1 $B/up.log)): use a reusable key to test the tailnet path"
  fi
  systemctl stop own-ts-peer 2>/dev/null
  post PUT /api/remote/panel-access '{"tailscaleOnly":false}' >/dev/null
  post POST /api/remote/tailscale/logout '{}' >/dev/null
  for _ in $(seq 1 20); do c $P/api/remote | jq -e '.tailscale.state!="Running"' >/dev/null && break; sleep 1; done
  check "the server logs out of the tailnet" "c $P/api/remote | jq -e '.tailscale.state!=\"Running\"' >/dev/null"
else
  skip "Tailscale: OWN_TEST_TS_AUTHKEY not given"
fi
echo "== $pass passed, $fail failed"
