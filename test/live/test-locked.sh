#!/bin/bash
# Offsite copies a hacked server can't delete: S3 storage that keeps
# versions, with Object Lock. Against a real bucket (Backblaze B2), given in
# a file of B2_ENDPOINT, B2_BUCKET, B2_KEY_ID and B2_APP_KEY (OWN_TEST_B2);
# skipped without one. The panel says how protected the copies are; with
# the server's own key, wiping them only hides them and a locked version
# can't be deleted; and the site comes back on a clean slate as it was
# before the "attack". Everything it wrote is deleted afterwards, and the
# bucket's lock settings put back. Run after e2e.sh. Keys are never printed.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
B2ENV=${OWN_TEST_B2:-/mnt/c/Users/Zaim/AppData/Local/ProjectOWN-test/b2.env}
if [ ! -r "$B2ENV" ]; then
  echo "SKIP no test bucket: set OWN_TEST_B2 to a file with B2_ENDPOINT, B2_BUCKET, B2_KEY_ID and B2_APP_KEY"
  echo "== 0 passed, 0 failed, 1 skipped"; exit 0
fi
set -a
# shellcheck disable=SC1090
. "$B2ENV"
set +a
EP=https://${B2_ENDPOINT#https://}
REGION=$(echo "$EP" | sed -E 's#^https://s3\.([a-z0-9-]+)\..*#\1#')
PREFIX=own-live-$(date +%s)-$RANDOM
s3(){ local m=$1 path=$2; shift 2; curl -s --aws-sigv4 "aws:amz:$REGION:s3" --user "$B2_KEY_ID:$B2_APP_KEY" -X "$m" "$@" "$EP/$B2_BUCKET$path"; }
lockconf(){ local md5; md5=$(printf '%s' "$1" | openssl md5 -binary | base64); s3 PUT '/?object-lock' -H "Content-MD5: $md5" -H 'Content-Type: application/xml' --data-binary "$1" -o /dev/null -w '%{http_code}'; }
versions(){ s3 GET "/?versions&prefix=$1" | perl -ne 'while (/<(Version|DeleteMarker)>(.*?)<\/\1>/gs) { my $x = $2; my ($k) = $x =~ /<Key>(.*?)<\/Key>/; my ($v) = $x =~ /<VersionId>(.*?)<\/VersionId>/; print "$1 $k $v\n" }'; }
P=https://127.0.0.1:8443
J=/tmp/jar-locked; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 1800); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
via(){ curl -s -H "Host: $1" "http://127.0.0.1$2"; }
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- the bucket keeps versions and locks them (Governance mode, 1 day, for this test)"
check "Object Lock's default retention set" "[ \"\$(lockconf '<ObjectLockConfiguration xmlns=\"http://s3.amazonaws.com/doc/2006-03-01/\"><ObjectLockEnabled>Enabled</ObjectLockEnabled><Rule><DefaultRetention><Mode>GOVERNANCE</Mode><Days>1</Days></DefaultRetention></Rule></ObjectLockConfiguration>')\" = 200 ]"
D=locked.own.test
for old in $(c $P/api/sites | jq -r --arg d $D '.[] | select(.domain == $d) | .id'); do
  c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$old" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$old" >/dev/null
done
R=$(post POST /api/sites "{\"domain\":\"$D\",\"kind\":\"static\"}")
SITE=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)" >/dev/null
echo "version one" > /srv/own/sites/$D/public/index.html
chown "own_$SITE:$(stat -c %G /srv/own/sites/$D/public)" /srv/own/sites/$D/public/index.html
check "the site answers" "[ \"\$(via $D /)\" = 'version one' ]"
OFF=$(jq -n --arg ep "$EP" --arg b "$B2_BUCKET" --arg k "$B2_KEY_ID" --arg s "$B2_APP_KEY" --arg p "$PREFIX" '{kind:"s3",endpoint:$ep,bucket:$b,accessKey:$k,secretKey:$s,path:$p}')
if job "$(post PUT /api/backups/offsite "$OFF" | jq -r .job)"; then ok "offsite copies go to the bucket"; else bad "connect to the bucket"; fi
unset OFF
G=$(c $P/api/backups/offsite)
check "the page says: partly protected (Governance mode, 1 day)" "echo '$G' | jq -e '.protection | .checked and .versioning == \"Enabled\" and .locked and .mode == \"GOVERNANCE\" and .days == 1 and .partly and (.protected | not)' >/dev/null"
check "the secret key isn't in the panel's state or log" "! grep -qF \"\$B2_APP_KEY\" /var/lib/own/state.json /var/lib/own/audit.log"
if job "$(post POST "/api/sites/$SITE/backups" '{}' | jq -r .job)"; then ok "backed up and copied"; else bad "backup"; fi
check "the copy is in the bucket" "versions $PREFIX/$SITE/config | grep -q '^Version '"
c "$P/api/backups/kit" > /tmp/own-kit-locked.json
sleep 3; BEFORE=$(date -u +%Y-%m-%dT%H:%M:%SZ); sleep 3

echo "-- an \"attack\" with the server's own key"
rclone --config /etc/own/offsite.conf purge "own-offsite:$B2_BUCKET/$PREFIX/$SITE" >/dev/null 2>&1
check "wiping the copies only hides them" "[ -z \"\$(rclone --config /etc/own/offsite.conf lsf own-offsite:$B2_BUCKET/$PREFIX/$SITE 2>/dev/null)\" ] && versions $PREFIX/$SITE/config | grep -q '^Version '"
VID=$(versions "$PREFIX/$SITE/config" | awk '$1=="Version"{print $3; exit}')
check "a locked version can't be deleted with the server's key" "[ \"\$(s3 DELETE \"/$PREFIX/$SITE/config?versionId=$VID\" -o /dev/null -w '%{http_code}')\" != 204 ] && versions $PREFIX/$SITE/config | grep -q \" $VID\$\""

echo "-- the site, lost here too, comes back as it was before"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SITE" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$SITE" >/dev/null
rm -rf "/var/backups/own/$SITE" "/etc/own/backup-keys/$SITE.key"
check "gone" "[ ! -e /srv/own/sites/$D ] && [ ! -e /var/backups/own/$SITE ]"
RJ=$(post POST /api/backups/recover "{\"kit\":$(cat /tmp/own-kit-locked.json),\"sites\":[\"$SITE\"],\"at\":\"$BEFORE\"}" | jq -r .job)
if rclone version 2>/dev/null | head -1 | grep -qE 'v1\.(5[0-8]|[1-4][0-9])\.'; then
  check "an old rclone (Ubuntu 22.04) says it can't go back in time" "! job $RJ >/dev/null && c $P/api/jobs/$RJ | jq -r .error | grep -q 'rclone 1.59 or newer'"
else
  if job "$RJ"; then ok "brought back as it was at $BEFORE"; else bad "recover as it was"; fi
  check "the page is back" "[ \"\$(via $D /)\" = 'version one' ]"
fi
grep -q '"backup.recover"' /var/lib/own/audit.log && ok "the recovery is in the activity log" || bad "the recovery is in the activity log"

echo "-- clean up: everything this test wrote, and the bucket's lock settings"
for id in $(c $P/api/sites | jq -r --arg d $D '.[] | select(.domain == $d) | .id'); do
  c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$id" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$id" >/dev/null
done
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/backups/offsite" >/dev/null
for _ in 1 2 3 4 5; do
  list=$(versions "$PREFIX/")
  [ -z "$list" ] && break
  echo "$list" | while read -r _ k v; do s3 DELETE "/$k?versionId=$v" -H 'x-amz-bypass-governance-retention: true' -o /dev/null; done
done
check "nothing of the test is left in the bucket" "[ -z \"\$(versions $PREFIX/)\" ]"
check "the bucket's lock settings are back as they were" "[ \"\$(lockconf '<ObjectLockConfiguration xmlns=\"http://s3.amazonaws.com/doc/2006-03-01/\"><ObjectLockEnabled>Enabled</ObjectLockEnabled></ObjectLockConfiguration>')\" = 200 ]"
rm -f /tmp/own-kit-locked.json
echo "== $pass passed, $fail failed"
