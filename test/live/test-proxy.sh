#!/bin/bash
# A server that reaches the internet only through an HTTP proxy. Squid runs
# here as the proxy, and everything else's web traffic out is blocked; the
# installer is run again with --proxy, and apt, the update check and Docker
# must all get through it. Then --proxy=off takes it all away again. Run
# after e2e.sh, with OWN_TEST_BINARY (default /tmp/own-src/own) and the
# installer at /tmp/own-src/install/install.sh.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
SRC=${OWN_SRC_DIR:-/tmp/own-src}
BIN=${OWN_TEST_BINARY:-$SRC/own}
PX=http://127.0.0.1:3128
P=https://127.0.0.1:8443
J=/tmp/jar-proxy; rm -f $J
c()  { curl -sk --noproxy '*' -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 900); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
login(){
  local SECRET PW
  SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
  PW="${OWN_TEST_PASSWORD:-correct horse battery}"
  for _ in 1 2; do
    CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
    [ -n "$CSRF" ] && [ "$CSRF" != null ] && return 0
    sleep $(( 31 - $(date +%s) % 30 ))
  done
  return 1
}
unblock(){ nft delete table inet own_test_egress 2>/dev/null; }
trap unblock EXIT

echo "-- a proxy, and no other way out"
DEBIAN_FRONTEND=noninteractive apt-get install -y -q squid >/dev/null 2>&1
systemctl restart squid; sleep 2
check "Squid answers on 3128" "curl -s -o /dev/null -x $PX -w '%{http_code}' https://api.github.com/zen | grep -q 200"
unblock
nft -f - <<'EOF'
table inet own_test_egress {
  chain output {
    type filter hook output priority 0; policy accept;
    meta skuid "proxy" accept
    ip daddr 127.0.0.0/8 accept
    ip6 daddr ::1 accept
    tcp dport { 80, 443 } reject
  }
}
EOF
check "web traffic out is blocked, except through the proxy" "! curl -s -m 10 -o /dev/null https://api.github.com/zen && curl -s -m 20 -o /dev/null -x $PX https://api.github.com/zen"

echo "-- the installer, again, with --proxy"
if bash "$SRC/install/install.sh" --binary="$BIN" --proxy=$PX > /tmp/own-proxy-install.log 2>&1; then ok "installed through the proxy"; else bad "install through the proxy"; tail -5 /tmp/own-proxy-install.log; fi
check "apt goes through it" "grep -q '$PX' /etc/apt/apt.conf.d/90own-proxy"
check "and the panel and helper do" "systemctl show own-helper -p Environment | grep -q 'HTTPS_PROXY=$PX' && systemctl show own-panel -p Environment | grep -q 'HTTPS_PROXY=$PX'"
check "it's kept for next time" "[ \"\$(cat /etc/own/proxy)\" = $PX ]"
login
check "signed in" "[ -n \"${CSRF:-}\" ]"
LATEST=""
for _ in 1 2 3; do
  LATEST=$(post POST /api/update/check '{}' | jq -r '.latest.tag // empty')
  [ -n "$LATEST" ] && break
  sleep 3
done
check "the update check reaches GitHub through the proxy ($LATEST)" "echo '$LATEST' | grep -Eq '^v[0-9]+\.' && grep -q 'github.com:443' /var/log/squid/access.log"
if job "$(post POST /api/packages/install '{"names":["restic"]}' | jq -r .job)"; then ok "a package installs through the proxy"; else bad "install a package"; fi
if job "$(post POST /api/packages/install '{"names":["docker"]}' | jq -r .job)"; then ok "Docker installs through the proxy"; else bad "install Docker"; fi
check "and pulls images through it" "grep -q 'HTTPS_PROXY=$PX' /etc/systemd/system/docker.service.d/90-own-proxy.conf && docker pull -q hello-world >/dev/null 2>&1"
docker rmi hello-world >/dev/null 2>&1

echo "-- the proxy off again"
unblock
if bash "$SRC/install/install.sh" --binary="$BIN" --proxy=off > /tmp/own-proxy-install.log 2>&1; then ok "installed again with --proxy=off"; else bad "install with --proxy=off"; tail -5 /tmp/own-proxy-install.log; fi
check "nothing points at the proxy" "[ ! -e /etc/apt/apt.conf.d/90own-proxy ] && [ ! -e /etc/own/proxy ] && [ ! -e /etc/systemd/system/docker.service.d/90-own-proxy.conf ] && ! systemctl show own-helper -p Environment | grep -q PROXY"
check "the panel is up" "curl -sk --noproxy '*' -o /dev/null -w '%{http_code}' $P/api/health | grep -q 200"
systemctl disable --now squid >/dev/null 2>&1
echo "== $pass passed, $fail failed"
