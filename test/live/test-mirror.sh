#!/bin/bash
# A copy of the backups pulled from the server, as OWN DevKit keeps one on a
# PC: with a read-only token, the backup stores and their files are listed
# and fetched (each file's SHA-256 is its name; a file comes in parts);
# locks and keys stay behind; and with no offsite copies at all, a lost
# site comes back from its store put back on the server with the recovery
# kit. Run after e2e.sh.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-mirror; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){ local id=$1 st; for _ in $(seq 1 600); do st=$(c "$P/api/jobs/$id" | jq -r .status); [ "$st" != running ] && break; sleep 1; done; [ "$st" = "done" ]; }
via(){ curl -s -H "Host: $1" "http://127.0.0.1$2"; }
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
D=pulled.own.test
for old in $(c $P/api/sites | jq -r --arg d $D '.[] | select(.domain == $d) | .id'); do
  c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$old" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$old" >/dev/null
done
R=$(post POST /api/sites "{\"domain\":\"$D\",\"kind\":\"static\"}")
SID=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)"
echo "pulled page $SID" > /srv/own/sites/$D/public/index.html
chown "own_$SID:$(stat -c %G /srv/own/sites/$D/public)" /srv/own/sites/$D/public/index.html
if job "$(post POST "/api/sites/$SID/backups" '{}' | jq -r .job)"; then ok "backed up"; else bad "backup"; fi
TOK=$(post POST /api/tokens '{"name":"home copy","readOnly":true}' | jq -r .token)
t(){ curl -sk -H "Authorization: Bearer $TOK" "$@"; }

echo "-- the stores and their files, with a read-only token"
# shellcheck disable=SC2034 # read in the checks
S=$(t $P/api/mirror)
check "the store is listed" "jq -e --arg id $SID '.stores[] | select(.id == \$id and .kind == \"site\")' <<<\"\$S\" >/dev/null"
F=$(t $P/api/mirror/$SID/files)
check "its files are listed, locks and nothing else left out" "jq -e '[.files[].path] | (index(\"config\") != null) and (map(select(startswith(\"locks/\"))) | length == 0) and (map(select(startswith(\"data/\"))) | length > 0)' <<<\"\$F\" >/dev/null"
W=/tmp/own-mirror-copy; rm -rf $W; mkdir -p $W
okall=yes
for row in $(jq -r '.files[] | "\(.path)|\(.size)"' <<<"$F"); do
  pth=${row%|*}; sz=${row#*|}
  mkdir -p "$W/$(dirname "$pth")"
  t -o "$W/$pth" "$P/api/mirror/$SID/file?path=$pth"
  [ "$(stat -c %s "$W/$pth")" = "$sz" ] || okall=no
  [ "$pth" = config ] || [ "$(sha256sum "$W/$pth" | cut -c1-64)" = "$(basename "$pth")" ] || okall=no
done
check "every file fetched whole, each one's SHA-256 its name" "[ $okall = yes ]"
PACK=$(jq -r '[.files[].path | select(startswith("data/"))][0]' <<<"$F")
check "a file comes in parts, as a copy carries on after a break" "[ \"\$(t -o /dev/null -w '%{http_code}' -H 'Range: bytes=10-' '$P/api/mirror/$SID/file?path=$PACK')\" = 206 ]"
check "the copy opens with the site's key from the kit (restic)" "restic -r $W -p /etc/own/backup-keys/$SID.key snapshots --json 2>/dev/null | jq -e 'length >= 1' >/dev/null"
check "keys and locks aren't served" "[ \"\$(t -o /dev/null -w '%{http_code}' '$P/api/mirror/$SID/file?path=../../../etc/own/backup-keys/$SID.key')\" = 400 ]"
check "the keys stay root's alone" "[ \"\$(stat -c %a /etc/own/backup-keys/$SID.key)\" = 600 ] && ! su -s /bin/sh -c 'cat /etc/own/backup-keys/$SID.key' own >/dev/null 2>&1"
check "a site user can't read the stores" "! su -s /bin/sh -c 'ls /var/backups/own/$SID' own_$SID >/dev/null 2>&1"

echo "-- a lost site, back from its store put on the server again, with no offsite copies"
c "$P/api/backups/kit" > /tmp/own-kit-mirror.json
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$SID" >/dev/null
rm -rf "/var/backups/own/$SID" "/etc/own/backup-keys/$SID.key"
check "gone, store and all" "[ ! -e /srv/own/sites/$D ] && [ ! -e /var/backups/own/$SID ]"
check "with no offsite copies and no store, it's refused" "[ \"\$(post POST /api/backups/recover \"{\\\"kit\\\":\$(cat /tmp/own-kit-mirror.json),\\\"sites\\\":[\\\"$SID\\\"]}\" | jq -r .error)\" != null ]"
cp -a $W "/var/backups/own/$SID"  # the copy from the PC, put back
check "the page sees the store" "c $P/api/backups/offsite/sites | jq -e --arg id $SID '.ids | index(\$id) != null' >/dev/null"
RJ=$(post POST /api/backups/recover "{\"kit\":$(cat /tmp/own-kit-mirror.json),\"sites\":[\"$SID\"]}" | jq -r .job)
if job "$RJ"; then ok "brought back from the copy"; else bad "bring back from the copy"; fi
check "the page is back" "[ \"\$(via $D /)\" = 'pulled page $SID' ]"

c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$SID" >/dev/null
rm -rf $W /tmp/own-kit-mirror.json
echo "== $pass passed, $fail failed"
