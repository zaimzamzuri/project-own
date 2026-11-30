#!/bin/bash
# Project OWN Desktop: a fresh install with --desktop (as the Windows app
# does inside WSL). The panel must answer only on localhost; `own
# desktop-link` makes the owner and a sign-in link that works once; no
# two-factor is asked; the setup wizard carries on (a starting set, the
# firewall); and a NAME.localhost site opens, without DNS or certificate
# nags. Run on a fresh machine, instead of e2e.sh.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=http://127.0.0.1:8443
J=/tmp/jar-desk; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 1200); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
IP=$(hostname -I | awk '{print $1}')

echo "-- installed for a desktop"
check "it remembers it's a desktop" "[ -f /etc/own/desktop ]"
check "the panel answers on localhost, over plain HTTP (no certificate warning)" "curl -sk -o /dev/null -w '%{http_code}' $P/api/health | grep -q 200"
check "and only there" "! curl -sk -m 5 -o /dev/null http://$IP:8443/api/health"
check "the page says it's a desktop with no owner yet" "c $P/api/setup/status | jq -e '.desktop == true and .hasOwner == false' >/dev/null"
check "a browser can't ask for a sign-in link" "[ \"\$(c -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' $P/api/desktop/link -d '{}')\" = 401 ]"
check "nor can a user who isn't root" "! su -s /bin/sh nobody -c 'own desktop-link' >/dev/null 2>&1"

echo "-- signing in"
OUT=$(own desktop-link zaim)
URL=$(echo "$OUT" | grep -o 'http://localhost:8443/#/link/[A-Za-z0-9_-]*')
check "own desktop-link prints a link" "[ -n \"$URL\" ]"
TOKEN=${URL##*/}
CSRF=$(post POST /api/login/link "{\"token\":\"$TOKEN\"}" | jq -r .csrf)
check "the link signs in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
check "as the owner, named after the PC's user, with no two-factor asked" "c $P/api/me | jq -e '.username == \"zaim\" and .role == \"owner\" and .needTotpSetup == false and .desktop == true' >/dev/null"
check "the link works only once" "[ \"\$(curl -sk -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' $P/api/login/link -d '{\"token\":\"$TOKEN\"}')\" = 403 ]"
check "a second link doesn't make a second owner" "own desktop-link >/dev/null && [ \"\$(jq '[.users[] | select(.role==\"owner\")] | length' /var/lib/own/state.json)\" = 1 ]"

echo "-- the wizard carries on"
if job "$(post POST /api/setup/preset '{"preset":"static"}' | jq -r .job)"; then ok "a starting set installs"; else bad "starting set"; fi
check "setup finishes with the firewall" "post POST /api/setup/finish '{}' | jq -e '.firewall' >/dev/null && post POST /api/firewall/confirm '{}' >/dev/null"

echo "-- a site at NAME.localhost"
OUT=$(post POST /api/sites '{"domain":"shop.localhost","kind":"static"}')
SITE=$(echo "$OUT" | jq -r .siteId)
if job "$(echo "$OUT" | jq -r .job)"; then ok "made shop.localhost"; else bad "make shop.localhost"; echo "$OUT"; fi
echo '<h1>hello from the desktop</h1>' > /srv/own/sites/shop.localhost/public/index.html 2>/dev/null || true
check "it opens at http://shop.localhost" "curl -s --resolve shop.localhost:80:127.0.0.1 http://shop.localhost/ | grep -q 'hello from the desktop'"
check "Let's Encrypt isn't offered for it" "[ \"\$(c -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -H \"X-CSRF-Token: $CSRF\" $P/api/sites/$SITE/ssl -d '{}')\" = 409 ]"
check "Doctor doesn't nag about its DNS or two-factor" "! c $P/api/doctor | jq -r '.[].title' | grep -qiE 'shop.localhost|two-factor'"
check "the activity log has the desktop link" "grep -q 'desktop.link' /var/lib/own/audit.log"
echo "== $pass passed, $fail failed"
