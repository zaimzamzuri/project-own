#!/bin/bash
# Project OWN Desktop: a fresh install with --desktop (as the Windows app
# does inside WSL). The panel must answer only on localhost; `own
# desktop-link` makes the owner and a sign-in link that works once; no
# two-factor is asked; the setup wizard carries on (a starting set, the
# firewall); a NAME.localhost site opens, without DNS or certificate nags,
# and so does a one-click WordPress there, over plain http all the way. Then
# the same as the Mac app installs it. Run on a fresh machine, instead of
# e2e.sh.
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
if job "$(post POST /api/setup/preset '{"preset":"wordpress"}' | jq -r .job)"; then ok "a starting set installs"; else bad "starting set"; fi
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

echo "-- one-click WordPress at NAME.localhost"
D=/srv/own/sites/blog.localhost/public
OUT=$(post POST /api/sites '{"domain":"blog.localhost","kind":"php"}')
SITE=$(echo "$OUT" | jq -r .siteId)
if job "$(echo "$OUT" | jq -r .job)"; then ok "made blog.localhost"; else bad "make blog.localhost"; echo "$OUT"; fi
JOB=$(post POST /api/sites/$SITE/phpapp '{"app":"wordpress","title":"Blog","email":"me@example.com"}' | jq -r .job)
if job "$JOB"; then ok "WordPress installs"; else bad "WordPress installs"; fi
check "the panel gives its address as http" "c $P/api/jobs/$JOB | jq -r '.result.url' | grep -qx 'http://blog.localhost/'"
WPUSER=$(stat -c %U $D/wp-config.php)
WPPHP=$(ls /usr/local/lsws/lsphp8*/bin/php 2>/dev/null | tail -1)
wpo(){ runuser -u "$WPUSER" -- "${WPPHP:-php}" "$(ls /opt/own/tools/wp-cli-*.phar | head -1)" --path=$D --skip-plugins --skip-themes option "$@" 2>/dev/null; }
b(){ curl -s -m 20 --resolve blog.localhost:80:127.0.0.1 "$@"; }
check "so does WordPress" "[ \"\$(wpo get siteurl) \$(wpo get home)\" = 'http://blog.localhost http://blog.localhost' ]"
check "its sign-in form posts to http, so no certificate warning" "b http://blog.localhost/wp-login.php | grep -q 'action=\"http://blog.localhost/wp-login.php\"'"
WPPW=$(c $P/api/jobs/$JOB | jq -r '.result.login[] | select(.label=="password") | .value')
WPNAME=$(c $P/api/jobs/$JOB | jq -r '.result.login[] | select(.label!="password") | .value' | head -1)
rm -f /tmp/jar-wp; b -c /tmp/jar-wp -o /dev/null http://blog.localhost/wp-login.php
TO=$(b -b /tmp/jar-wp -c /tmp/jar-wp -o /dev/null -w '%{redirect_url}' --data-urlencode "log=$WPNAME" --data-urlencode "pwd=$WPPW" -d testcookie=1 http://blog.localhost/wp-login.php)
check "its owner signs in, and stays on http" "[ \"$TO\" = http://blog.localhost/wp-admin/ ] && b -b /tmp/jar-wp http://blog.localhost/wp-admin/ | grep -q wpadminbar"
check "none of its links say https" "! b http://blog.localhost/ | grep -q 'https://blog.localhost'"
wpo update siteurl https://blog.localhost >/dev/null; wpo update home https://blog.localhost >/dev/null
SJ=$(jq -c '.sites[] | select(.domain=="blog.localhost") | {id, domain, kind, phpVersion, sysUser}' /var/lib/own/state.json)
WAS=$(wpo get siteurl); own helper-run wordpress.healurl "{\"site\":$SJ}" >/dev/null 2>&1
check "one that versions before v0.32.0 gave https is put right" "[ \"$WAS\" = https://blog.localhost ] && [ \"\$(wpo get siteurl) \$(wpo get home)\" = 'http://blog.localhost http://blog.localhost' ]"

echo "-- on a Mac"
bash "$(dirname "$0")/../../install/install.sh" --desktop=mac --binary="$(command -v own)" > /tmp/own-desk-mac.log 2>&1
check "the installer says so" "grep -q 'installed on this Mac' /tmp/own-desk-mac.log && grep -qx 'on=mac' /etc/own/desktop"
sleep 2
check "the panel says so too" "curl -s $P/api/setup/status | jq -e '.desktop == true and .mac == true' >/dev/null"
bash "$(dirname "$0")/../../install/install.sh" --binary="$(command -v own)" > /tmp/own-desk-mac.log 2>&1; sleep 2
check "and stays so after an upgrade" "curl -s $P/api/setup/status | jq -e '.desktop == true and .mac == true' >/dev/null"
echo "== $pass passed, $fail failed"
