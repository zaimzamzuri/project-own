#!/bin/bash
# A site's preview address: it answers at SITEID.A-B-C-D.sslip.io (which
# public DNS sends to the address in the name, this server's public one)
# before its domain points here, then at a name under the owner's own
# wildcard domain, and not at all once turned off. Run after e2e.sh.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-preview; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){ local id=$1 st; for _ in $(seq 1 300); do st=$(c "$P/api/jobs/$id" | jq -r .status); [ "$st" != running ] && break; sleep 1; done; [ "$st" = "done" ]; }
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
D=previewme.own.test
for old in $(c $P/api/sites | jq -r --arg d $D '.[] | select(.domain == $d) | .id'); do
  c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$old" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$old" >/dev/null
done
R=$(post POST /api/sites "{\"domain\":\"$D\",\"kind\":\"static\"}")
SID=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)"
echo "the preview page $SID" > /srv/own/sites/$D/public/index.html
chown "own_$SID:$(stat -c %G /srv/own/sites/$D/public)" /srv/own/sites/$D/public/index.html
via(){ curl -s -m 20 -H "Host: $1" http://127.0.0.1/; }

echo "-- at sslip.io"
H=$(post POST /api/sites/$SID/preview '{"on":true}' | jq -r .preview)
check "it has a preview address ($H)" "echo '$H' | grep -Eq '^$SID\.[0-9]+-[0-9]+-[0-9]+-[0-9]+\.sslip\.io$'"
check "the site answers there" "[ \"\$(via $H)\" = 'the preview page $SID' ]"
IP=$(echo "$H" | cut -d. -f2 | tr - .)
check "public DNS sends the name to this server's public address" "getent ahostsv4 $H | awk '{print \$1; exit}' | grep -qx '$IP'"
check "the page lists it" "c $P/api/sites/$SID | jq -e --arg h $H '.preview == \$h' >/dev/null"
check "no certificate is asked for it" "! ls /etc/own/ssl | grep -q sslip"

echo "-- under the owner's own wildcard domain"
post PUT /api/settings/preview '{"domain":"preview.own.test"}' >/dev/null
check "the preview moved there" "[ \"\$(c $P/api/sites/$SID | jq -r .preview)\" = '$SID.preview.own.test' ] && [ \"\$(via $SID.preview.own.test)\" = 'the preview page $SID' ]"
check "and the old name answers no more" "[ \"\$(via $H)\" != 'the preview page $SID' ]"
post PUT /api/settings/preview '{"domain":""}' >/dev/null

echo "-- off"
post POST /api/sites/$SID/preview '{"on":false}' >/dev/null
check "no preview address any more" "[ \"\$(c $P/api/sites/$SID | jq -r '.preview // empty')\" = '' ] && [ \"\$(via $H)\" != 'the preview page $SID' ]"
check "the site still answers at its domain" "[ \"\$(via $D)\" = 'the preview page $SID' ]"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$SID" >/dev/null
echo "== $pass passed, $fail failed"
