#!/bin/bash
# Remote access on a real server: Tailscale and Cloudflare Tunnel.
# Run after e2e.sh, on the same server (it signs in as the owner e2e.sh made
# and shares the site it created). A Cloudflare quick tunnel really goes
# online for a minute, so the test site is briefly reachable from the internet.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-remote; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
code(){ c -o /tmp/body -w '%{http_code}' -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 900); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -3 | sed 's/^/     | /'
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
# A two-factor code works only once, so if the previous test just used it, wait for the next.
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in as the owner" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
SID=$(c $P/api/sites | jq -r '.[] | select(.domain=="blog.example.test") | .id')
check "found the e2e site" "[ -n \"$SID\" ]"

echo "-- installing Tailscale and Cloudflare Tunnel"
JOB=$(post POST /api/packages/install '{"names":["tailscale","cloudflared"]}' | jq -r .job)
if job "$JOB"; then ok "both installed"; else bad "install"; fi
check "Tailscale repository added with its pinned key" "grep -q 'signed-by=/etc/apt/keyrings/own-tailscale.gpg' /etc/apt/sources.list.d/own-tailscale.list && [ -s /etc/apt/keyrings/own-tailscale.gpg ]"
check "Cloudflare repository added with its pinned key" "grep -q 'pkg.cloudflare.com/cloudflared any main' /etc/apt/sources.list.d/own-cloudflare.list && [ -s /etc/apt/keyrings/own-cloudflare.gpg ]"
check "tailscaled is running" "systemctl is-active --quiet tailscaled"
check "firewall opened Tailscale's direct-connection port" "nft list table inet own_filter | grep -q 'udp dport 41641 accept'"

R=$(c $P/api/remote)
check "remote access page sees both" "echo '$R' | jq -e '.tailscale.installed and .tunnel.installed' >/dev/null"
check "Tailscale waits for a sign-in" "echo '$R' | jq -e '.tailscale.state != \"Running\"' >/dev/null"

echo "-- Tailscale sign-in link"
T=$(post POST /api/remote/tailscale '{}')
check "connect gives a sign-in link" "echo '$T' | jq -e '.tailscale.authUrl | startswith(\"https://login.tailscale.com/\")' >/dev/null"
check "with a QR code for phones" "echo '$T' | jq -e '.authQr | startswith(\"data:image/png\")' >/dev/null"
check "a bad auth key is refused" "[ \$(code POST /api/remote/tailscale '{\"authKey\":\"tskey bad; rm -rf /\"}') = 400 ]"
check "a plain-http control server is refused" "[ \$(code POST /api/remote/tailscale '{\"loginServer\":\"http://example.com\"}') = 400 ]"
check "hiding the panel from outside Tailscale is refused (would lock out)" "[ \$(code PUT /api/remote/panel-access '{\"tailscaleOnly\":true}') = 409 ]"

echo "-- Cloudflare Tunnel with your own domain"
check "a junk token is refused" "[ \$(code PUT /api/remote/tunnel '{\"token\":\"hello world\"}') = 400 ]"
FAKE=$(printf '{"a":"0123456789abcdef0123456789abcdef","t":"6ff42ae2-765d-4adf-8112-31c55c1551ef","s":"%s"}' "$(head -c 32 /dev/urandom | base64 -w0)" | base64 -w0)
U=$(post PUT /api/remote/tunnel "{\"token\":\"sudo cloudflared service install $FAKE\"}")
check "a well-formed token is saved (pasted with its install command)" "echo '$U' | jq -e '.tunnel.configured and .tunnel.tunnelId==\"6ff42ae2-765d-4adf-8112-31c55c1551ef\"' >/dev/null"
check "the token file is readable only by root" "[ \"\$(stat -c '%a %U' /etc/own/cloudflared.env)\" = '600 root' ]"
check "the token isn't in the unit file" "! grep -qF -- '$FAKE' /etc/systemd/system/own-tunnel.service"
check "the tunnel runs as a throwaway user" "grep -q '^DynamicUser=yes' /etc/systemd/system/own-tunnel.service"
check "the token isn't in the activity log" "! grep -q '${FAKE:0:24}' /var/lib/own/audit.log"
check "a made-up tunnel doesn't claim to be connected" "c $P/api/remote | jq -e '.tunnel.connected==false' >/dev/null"
post DELETE /api/remote/tunnel '' >/dev/null
check "turning the tunnel off removes its token and unit" "[ ! -e /etc/own/cloudflared.env ] && [ ! -e /etc/systemd/system/own-tunnel.service ]"

echo "-- a share link (goes online for about a minute)"
# Quick tunnels are Cloudflare's free, best-effort service: it sometimes
# gives no link at all, or a link its edge never serves (HTTP 530, or a
# name never published), most of all to shared machines like GitHub's.
# That's tried once more, then reported as skipped with its reason; a link
# that answers with anything but the site still fails.
skipped=0
skip(){ echo "SKIP $*"; skipped=$((skipped+1)); }
share(){ # makes a link, then waits up to ~2 minutes for the site through it
  post DELETE "/api/sites/$SID/share" '' >/dev/null
  S=$(post POST "/api/sites/$SID/share" '{}')
  URL=$(echo "$S" | jq -r '.url // ("no link: " + (.error // tostring))')
  got=""; last="no address"
  echo "$URL" | grep -Eq '^https://[a-z0-9-]+\.trycloudflare\.com$' || return 1
  # The machine's own resolver may have cached "no such name" from a lookup
  # made before Cloudflare published the link's name, and keep it for
  # minutes: ask Cloudflare's public DNS (over HTTPS) instead, then go to
  # that address over the internet as any visitor would.
  H=${URL#https://}
  for _ in $(seq 1 30); do
    ip=$(curl -s --max-time 8 -H 'accept: application/dns-json' "https://cloudflare-dns.com/dns-query?name=$H&type=A" | jq -r '[.Answer[]? | select(.type == 1) | .data][0] // empty')
    if [ -n "$ip" ]; then
      last=$(curl -s -o /tmp/share-body -w '%{http_code}' --max-time 10 --resolve "$H:443:$ip" "$URL/hi.php")
      [ "$last" = 200 ] && { got=$(cat /tmp/share-body); return 0; }
    fi
    sleep 3
  done
  return 1
}
share || { echo "     (Cloudflare: $URL, last answer $last; trying once more in a minute)"; sleep 60; share; }
cf_refused(){ # Cloudflare's side: no link, no published name, or its "tunnel not available" page
  ! echo "$URL" | grep -q '^https://' || [ "$last" = "no address" ] || [ "$last" = 530 ] || [ "$last" = 000 ]
}
if echo "$URL" | grep -Eq '^https://[a-z0-9-]+\.trycloudflare\.com$'; then
  ok "share link made ($URL)"
  check "the link runs as a throwaway user, not root" "ps -C cloudflared >/dev/null && ! ps -o user= -C cloudflared | grep -qx root"
  check "it stops by itself after a day" "systemctl show -p RuntimeMaxUSec --value own-share-$SID | grep -q '1d'"
  if [ -n "$got" ] || ! cf_refused; then
    check "the site answers through the link from the internet" "echo '$got' | grep -q 'as own_$SID'"
  else
    skip "the site answers through the link from the internet (Cloudflare never served the link: last answer $last)"
  fi
  check "the remote access page lists it" "c $P/api/remote | jq -e --arg u \"\$URL\" '.shares[] | select(.url==\$u)' >/dev/null"
  check "the site page shows it with a QR code" "c $P/api/sites/$SID/share | jq -e '.qr | startswith(\"data:image/png\")' >/dev/null"
elif echo "$URL" | grep -q "Cloudflare didn't give a share link"; then
  skip "share link (Cloudflare gave none, twice: $URL)"
else
  bad "share link made ($URL)"
fi
echo "-- memory while running (RSS, MB):"
ps -o rss=,comm= -C tailscaled,cloudflared | awk '{printf "     %-12s %d\n", $2, $1/1024}'
post DELETE "/api/sites/$SID/share" '' >/dev/null
check "stopping the link stops it" "! systemctl is-active --quiet own-share-$SID"
check "and the page no longer lists it" "c $P/api/sites/$SID/share | jq -e '.url == null' >/dev/null"

echo "-- removing both"
check "Tailscale can be removed when not connected through it" "J2=\$(post POST /api/packages/remove '{\"name\":\"tailscale\"}' | jq -r .job) && job \$J2"
check "Cloudflare Tunnel can be removed" "J3=\$(post POST /api/packages/remove '{\"name\":\"cloudflared\"}' | jq -r .job) && job \$J3"
check "nothing of the share is left running" "! systemctl list-units --plain --no-legend 'own-share-*' | grep -q ."
check "removing Tailscale closed its port again" "! nft list table inet own_filter | grep -q 'dport 41641'"
[ "$skipped" -gt 0 ] && sk=", $skipped skipped" || sk=""
echo "== $pass passed, $fail failed$sk"
