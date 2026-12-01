#!/bin/bash
# A site's scheduled tasks through the API: one every minute really runs,
# as the site's own user, in its public folder, with its PHP on PATH; its
# output and exit code are shown; one that fails says so; the sandbox keeps
# it out of the rest of the system; run now; off, deleted, and following
# the site into the bin and back. Run after e2e.sh.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-tasks; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 600); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ]
}
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

R=$(post POST /api/sites '{"domain":"tasks.own.test","kind":"php","phpVersion":"8.4"}')
SID=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)"
ROOT=/srv/own/sites/tasks.own.test
U=$(stat -c %U $ROOT)
B=/api/sites/$SID/tasks

echo "-- a task every minute"
T=$(post POST $B '{"command":"echo \"$(id -un) in $(pwd) with $(php -r \"echo PHP_MAJOR_VERSION.PHP_MINOR_VERSION;\")\" >> ../ran.txt; echo out-$((40+2))","every":"minute"}')
TID=$(echo "$T" | jq -r '.tasks[0].id')
UNIT=own-task-$SID-$TID
check "added" "[ -n \"$TID\" ] && [ \"$TID\" != null ]"
check "its timer is on" "systemctl is-enabled --quiet $UNIT.timer && systemctl is-active --quiet $UNIT.timer"
check "the command is in a script, not the unit (no systemd expansions)" "grep -qF 'out-\$((40+2))' /etc/own/tasks/$SID-$TID.sh && ! grep -qF 'id -un' /etc/systemd/system/$UNIT.service"
for _ in $(seq 1 45); do [ -s $ROOT/ran.txt ] && break; sleep 2; done
check "it ran on its own within a minute and a half" "[ -s $ROOT/ran.txt ]"
check "as the site's user, in its public folder, with its PHP" "grep -qx \"$U in $ROOT/public with 84\" $ROOT/ran.txt"
check "what it wrote is the site's" "[ \"\$(stat -c %U $ROOT/ran.txt)\" = \"$U\" ]"
sleep 2
S=$(c $P$B)
check "the page shows it ran OK, with its output and next run" "echo '$S' | jq -e '.tasks[0].status | .lastExit == 0 and (.output | contains(\"out-42\")) and .next != null' >/dev/null"

echo "-- one that fails, and the sandbox"
F=$(post POST $B '{"command":"touch /etc/own-task-was-here; echo tried; exit 3","every":"daily","at":"04:00"}')
FID=$(echo "$F" | jq -r '.tasks[1].id')
post POST $B/$FID/run '{}' >/dev/null
sleep 4
S=$(c $P$B)
check "run now runs it" "echo '$S' | jq -e --arg id $FID '.tasks[] | select(.id==\$id) | .status.lastRun != null' >/dev/null"
check "it says it failed, with its exit code and output" "echo '$S' | jq -e --arg id $FID '.tasks[] | select(.id==\$id) | .status | .lastExit == 3 and (.output | contains(\"tried\"))' >/dev/null"
check "it couldn't write outside the site" "[ ! -e /etc/own-task-was-here ]"
check "its next run is the daily time" "echo '$S' | jq -e --arg id $FID '.tasks[] | select(.id==\$id) | .status.next | contains(\"T\")' >/dev/null"

echo "-- off, bin, back, deleted"
post PUT $B/$TID '{"off":true}' >/dev/null
check "off: its timer is gone, the task kept" "[ ! -e /etc/systemd/system/$UNIT.timer ] && c $P$B | jq -e --arg id $TID '.tasks[] | select(.id==\$id) | .off' >/dev/null"
post PUT $B/$TID '{"off":false}' >/dev/null
check "on again" "systemctl is-active --quiet $UNIT.timer"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" >/dev/null
check "a site in the bin runs no tasks" "[ ! -e /etc/systemd/system/$UNIT.timer ] && [ ! -e /etc/own/tasks/$SID-$TID.sh ]"
job "$(post POST "/api/bin/$SID/restore" '{}' | jq -r '.job // empty')" >/dev/null 2>&1 || true
for _ in $(seq 1 30); do [ -e /etc/systemd/system/$UNIT.timer ] && break; sleep 1; done
check "brought back, its tasks run again" "systemctl is-active --quiet $UNIT.timer"
post DELETE $B/$TID '' >/dev/null
check "deleted: its units and script are gone" "[ ! -e /etc/systemd/system/$UNIT.timer ] && [ ! -e /etc/systemd/system/$UNIT.service ] && [ ! -e /etc/own/tasks/$SID-$TID.sh ]"
check "only schedules in the activity log" "grep -q '\"task.add\"' /var/lib/own/audit.log && ! grep -q 'own-task-was-here' /var/lib/own/audit.log"

c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$SID" >/dev/null
check "removing the site removes its tasks" "! ls /etc/systemd/system/own-task-$SID-* >/dev/null 2>&1"
echo "== $pass passed, $fail failed"
