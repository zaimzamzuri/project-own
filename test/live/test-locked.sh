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
PREFIX=own-live-$(date +%s)-$RANDOM
# The test's own look at the bucket uses Backblaze's native API (JSON, no
# request signing: older curls sign S3 query strings wrongly); the panel
# itself uses the S3 API.
AUTH=$(curl -s -u "$B2_KEY_ID:$B2_APP_KEY" https://api.backblazeb2.com/b2api/v3/b2_authorize_account)
API=$(echo "$AUTH" | jq -r .apiInfo.storageApi.apiUrl); TOKEN=$(echo "$AUTH" | jq -r .authorizationToken)
ACCOUNT=$(echo "$AUTH" | jq -r .accountId); BUCKET_ID=$(echo "$AUTH" | jq -r .apiInfo.storageApi.bucketId)
unset AUTH
b2(){ curl -s -H "Authorization: $TOKEN" -X POST "$API/b2api/v3/$1" -d "$2"; }
# retention MODE DAYS: the bucket's default lock on new files ("none" for none)
retention(){
  local r='{"mode":null}'
  [ "$1" = none ] || r=$(jq -nc --arg m "$1" --argjson d "$2" '{mode:$m,period:{duration:$d,unit:"days"}}')
  b2 b2_update_bucket "$(jq -nc --arg a "$ACCOUNT" --arg b "$BUCKET_ID" --argjson r "$r" '{accountId:$a,bucketId:$b,defaultRetention:$r}')" | jq -r '.fileLockConfiguration.value.defaultRetention.mode // "none"'
}
# versions PREFIX: "upload|hide NAME ID" for every version under PREFIX
versions(){ b2 b2_list_file_versions "$(jq -nc --arg b "$BUCKET_ID" --arg p "$1" '{bucketId:$b,prefix:$p,maxFileCount:1000}')" | jq -r '.files[]? | "\(.action) \(.fileName) \(.fileId)"'; }
# unversion NAME ID [bypass]: delete one version for good
unversion(){ b2 b2_delete_file_version "$(jq -nc --arg n "$1" --arg i "$2" --argjson by "${3:-false}" '{fileName:$n,fileId:$i,bypassGovernance:$by}')"; }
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
# what an earlier run cut short left in the bucket
for old in $(versions own-live- | awk '{print $2}' | cut -d/ -f1 | sort -u); do
  versions "$old/" | while read -r _ n i; do unversion "$n" "$i" true >/dev/null; done
done
check "Object Lock's default retention set" "[ \"\$(retention governance 1)\" = governance ]"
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
check "the copy is in the bucket" "versions $PREFIX/$SITE/config | grep -q '^upload '"
c "$P/api/backups/kit" > /tmp/own-kit-locked.json
sleep 3; BEFORE=$(date -u +%Y-%m-%dT%H:%M:%SZ); sleep 3

echo "-- an \"attack\" with the server's own key"
# deleting every file, as the offsite copy deletes what the keep rule removed
rclone --config /etc/own/offsite.conf delete "own-offsite:$B2_BUCKET/$PREFIX/$SITE" > /tmp/own-locked-wipe.log 2>&1 || sed 's/^/   delete: /' /tmp/own-locked-wipe.log | tail -3
LEFT=$(rclone --config /etc/own/offsite.conf lsf -R "own-offsite:$B2_BUCKET/$PREFIX/$SITE" 2>/dev/null | head -3)
[ -z "$LEFT" ] || echo "   still listed after deleting: $LEFT"
check "deleting the copies with the server's key leaves nothing to see" "[ -z \"\$LEFT\" ]"
check "but only hid them: the versions are all there" "versions $PREFIX/$SITE/config | grep -q '^upload '"
# going after the versions themselves
VID=$(versions "$PREFIX/$SITE/config" | awk '$1=="upload"{print $3; exit}')
check "a locked version can't be deleted for good (without the bypass)" "unversion $PREFIX/$SITE/config $VID false | jq -e '.status >= 400' >/dev/null && versions $PREFIX/$SITE/config | grep -q \" $VID\$\""
# rclone 1.59 and newer purge versions too (and are refused for locked ones);
# older ones only hide files
rclone --config /etc/own/offsite.conf purge "own-offsite:$B2_BUCKET/$PREFIX/$SITE" > /tmp/own-locked-purge.log 2>&1
check "after rclone purge, every locked version is still there" "versions $PREFIX/$SITE/config | grep -q \" $VID\$\""

echo "-- the site, lost here too, comes back as it was before"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SITE" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$SITE" >/dev/null
rm -rf "/var/backups/own/$SITE" "/etc/own/backup-keys/$SITE.key"
check "gone" "[ ! -e /srv/own/sites/$D ] && [ ! -e /var/backups/own/$SITE ]"
RJ=$(post POST /api/backups/recover "{\"kit\":$(cat /tmp/own-kit-locked.json),\"sites\":[\"$SITE\"],\"at\":\"$BEFORE\"}" | jq -r .job)
if rclone version 2>/dev/null | head -1 | grep -qE 'v1\.(5[0-8]|[1-4][0-9])\.'; then
  check "an old rclone (Ubuntu 22.04) says it can't go back in time" "! job $RJ >/dev/null && c $P/api/jobs/$RJ | jq -r '[.error, .log, (.result.sites[]?.error)] | map(select(. != null)) | join(\" \")' | grep -q 'rclone 1.59 or newer'"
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
sleep 5 # a copy still under way finishes
for _ in 1 2 3 4 5 6 7 8; do
  list=$(versions "$PREFIX/")
  [ -z "$list" ] && break
  echo "$list" | while read -r _ n i; do unversion "$n" "$i" true >/dev/null; done
  sleep 2
done
LEFT=$(versions "$PREFIX/")
if [ -n "$LEFT" ]; then
  echo "   left: $(echo "$LEFT" | head -3 | tr '\n' ' ')"
  echo "$LEFT" | head -1 | { read -r _ n i; echo "   deleting it says: $(unversion "$n" "$i" true | tr -d '\n' | cut -c1-200)"; }
fi
check "nothing of the test is left in the bucket" "[ -z \"\$LEFT\" ]"
check "the bucket's lock settings are back as they were" "[ \"\$(retention none)\" = none ]"
rm -f /tmp/own-kit-locked.json
echo "== $pass passed, $fail failed"
