#!/bin/bash
# End-to-end test on a fresh Debian: the browser flow done with curl.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){ # wait for a job, print its last lines
  local id=$1 st
  for _ in $(seq 1 900); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -4 | sed 's/^/     | /'
  [ "$st" = "done" ]
}

command -v oathtool >/dev/null || DEBIAN_FRONTEND=noninteractive apt-get install -y -q oathtool >/dev/null 2>&1
check "panel answers over HTTPS" "c $P/api/health | jq -e '.status==\"ok\"' >/dev/null"
check "fresh panel has no owner" "c $P/api/setup/status | jq -e '.hasOwner==false' >/dev/null"
check "index page served" "c $P/ | grep -q app.js"
check "panel runs as the own user, not root" "ps -o user=,args= -C own | grep -q '^own .*own panel' && ! ps -o user=,args= -C own | grep -q '^root .*own panel'"

TOKEN=$(cat /var/lib/own/setup-token)
code=$(curl -sk -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' -X POST $P/api/setup/begin -d '{"token":"nope"}')
check "wrong setup token refused" "[ $code = 403 ]"
check "setup link accepted" "post POST /api/setup/begin '{\"token\":\"$TOKEN\"}' | jq -e .ok >/dev/null"
# On a server the internet can reach, set OWN_TEST_PASSWORD to something random.
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
OWNER=$(post POST /api/setup/owner "{\"username\":\"boss\",\"password\":\"$PW\"}")
SECRET=$(echo "$OWNER" | jq -r .secret)
check "owner created with a QR code" "echo '$OWNER' | jq -e '.qr|startswith(\"data:image/png\")' >/dev/null"
CODE=$(oathtool --totp -b "$SECRET")
CSRF=$(post POST /api/setup/totp "{\"code\":\"$CODE\"}" | jq -r .csrf)
check "two-factor turned on, signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
check "me" "c $P/api/me | jq -e '.username==\"boss\" and .role==\"owner\"' >/dev/null"

echo "-- installing the WordPress preset (several minutes)"
JOB=$(post POST /api/setup/preset '{"preset":"wordpress"}' | jq -r .job)
if job "$JOB"; then ok "preset installed"; else bad "preset install"; fi
FIN=$(post POST /api/setup/finish '{}')
check "setup finished, firewall applied" "echo '$FIN' | jq -e '.confirmWithin==90' >/dev/null"
check "firewall confirmed" "post POST /api/firewall/confirm '{}' | jq -e .ok >/dev/null"
check "firewall rules loaded" "nft list table inet own_filter | grep -q 'dport 80 accept'"
check "setup token removed" "[ ! -f /var/lib/own/setup-token ]"

SITE=$(post POST /api/sites '{"domain":"blog.example.test","www":true,"kind":"php","phpVersion":"8.4","database":true}')
SID=$(echo "$SITE" | jq -r .siteId)
if job "$(echo "$SITE" | jq -r .job)"; then ok "site created"; else bad "site create"; fi
check "site serves its welcome page" "curl -fsS -H 'Host: blog.example.test' http://127.0.0.1/ | grep -q 'blog.example.test is ready'"
check "www alias works" "curl -fsS -H 'Host: www.blog.example.test' http://127.0.0.1/ | grep -q ready"
DB=$(c "$P/api/sites/$SID" | jq -r '.databases[0]')
check "site has its database ($DB)" "[ -n \"$DB\" ] && [ \"$DB\" != null ] && mariadb -N -e 'SHOW DATABASES' | grep -qx \"$DB\""
cat > /srv/own/sites/blog.example.test/public/hi.php <<'EOF'
<?php echo "PHP " . PHP_VERSION . " as " . get_current_user();
EOF
chown "own_$SID":nogroup /srv/own/sites/blog.example.test/public/hi.php
check "PHP 8.4 runs as the site user" "curl -fsS -H 'Host: blog.example.test' http://127.0.0.1/hi.php | grep -q 'PHP 8.4.* as own_$SID'"
# hidden files, as a deploy or an app leaves them, are never served; /.well-known/ is
W=/srv/own/sites/blog.example.test/public
mkdir -p $W/.git $W/.well-known && echo 'DB_PASSWORD=never-served' > $W/.env && echo '[core] never-served' > $W/.git/config && echo 'Contact: own-test' > $W/.well-known/security.txt
chown -R "own_$SID":nogroup $W/.env $W/.git $W/.well-known
check "hidden files (.env, .git) are never served" "! curl -s -H 'Host: blog.example.test' http://127.0.0.1/.env | grep -q never-served && ! curl -s -H 'Host: blog.example.test' http://127.0.0.1/.git/config | grep -q never-served"
check "but /.well-known/ is" "curl -fsS -H 'Host: blog.example.test' http://127.0.0.1/.well-known/security.txt | grep -q own-test"
rm -rf $W/.env $W/.git $W/.well-known
# a new .htaccess rule (as a WordPress plugin or an SFTP upload adds one) works
# with nothing done in the panel: OpenLiteSpeed is restarted gently when one
# changes, Apache reads them anyway, Nginx never does
if [ "$(cat /etc/own/webserver 2>/dev/null || echo openlitespeed)" != nginx ]; then
  printf 'RewriteEngine On\nRewriteRule ^own-htaccess-check$ hi.php [L]\n' > $W/.htaccess
  chown "own_$SID":nogroup $W/.htaccess
  HT=0
  for _ in $(seq 1 50); do
    [ "$(curl -s -o /dev/null -w '%{http_code}' -H 'Host: blog.example.test' http://127.0.0.1/own-htaccess-check)" = 200 ] && { HT=1; break; }
    sleep 1
  done
  check "a new .htaccess rule works within a minute, with nothing done in the panel" "[ $HT = 1 ]"
  rm -f $W/.htaccess
fi
# OpenLiteSpeed brings a basic PHP of its own (8.3 on Debian 13); it shows as "basic".
BASIC=$(c $P/api/packages | jq -r '.partial | keys[]' | sed -n 's/^php//p' | head -1)
hi() { curl -fsS -H 'Host: blog.example.test' http://127.0.0.1/hi.php; }
if [ -n "$BASIC" ]; then
  ok "PHP $BASIC that came with OpenLiteSpeed shows as basic"
  post PATCH "/api/sites/$SID" "{\"phpVersion\":\"$BASIC\"}" >/dev/null
  check "switch to PHP $BASIC works on the very next request" "hi | grep -q 'PHP $BASIC'"
  post PATCH "/api/sites/$SID" '{"phpVersion":"8.4"}' >/dev/null
  check "and straight back to 8.4" "hi | grep -q 'PHP 8.4'"
else
  echo "     (OpenLiteSpeed brought no extra PHP here, so the switch test is skipped)"
fi
code=$(c -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -H "X-CSRF-Token: $CSRF" "$P/api/packages/remove" -d '{"name":"php8.4"}')
check "PHP 8.4 can't be removed while the site uses it" "[ $code = 409 ]"

R=$(post POST "/api/sites/$SID/backups" '{}')
# Once (Debian 12, 2026-11-30) this answer wasn't JSON and didn't happen again: show it if so.
BJ=$(echo "$R" | jq -r .job 2>/dev/null) || echo "     not JSON: $(echo "$R" | head -c 300)"
if job "$BJ"; then ok "backup ran"; else bad "backup"; fi
check "backup listed" "c $P/api/sites/$SID/backups | jq -e '.backups | map(select(.kind==\"manual\")) | length == 1' >/dev/null"  # the scheduler may also have taken the first daily one

echo "-- Doctor says:"
c "$P/api/doctor" | jq -r '.[] | "     [\(.level)] \(.title)"'
check "doctor reports services fine" "! c $P/api/doctor | jq -e '.[] | select(.id|startswith(\"service-\"))' >/dev/null"
check "doctor lists the running services" "c $P/api/doctor | jq -e '.[] | select(.id==\"services\") | .detail | test(\"lsws|lshttpd|nginx|apache2\")' >/dev/null"
echo "-- own status:"
own status | sed 's/^/     /'
echo "-- memory used (RSS, MB):"
ps -eo rss=,comm= | awk '{m[$2]+=$1} END {for (k in m) if (m[k]>2048) printf "     %-16s %d\n", k, m[k]/1024}' | sort -k2 -nr | head -12
free -m | awk 'NR==2 {print "     total used: " $3 " MB of " $2 " MB"}'
echo "== $pass passed, $fail failed"
