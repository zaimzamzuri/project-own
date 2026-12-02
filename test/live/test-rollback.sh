#!/bin/bash
# An update that doesn't work is undone by itself. A program that answers
# "own version" but can't run the panel or the helper stands in for a bad
# release, put in place the way an update does it; the program it replaced
# watches, puts itself back, starts the panel and the helper again and writes
# down why, and the panel shows it, logs it and lists it in Doctor. Then an
# update that works is left alone, and the note goes. Run after e2e.sh.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-rollback; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
up(){ for _ in $(seq 1 90); do c $P/api/health | jq -e '.status=="ok"' >/dev/null 2>&1 && return 0; sleep 1; done; return 1; }
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

B=/usr/local/bin/own
CUR=v$(own version | awk '{print $3}')
W=/tmp/own-rollback-test; rm -rf $W; mkdir -p $W
cp -a $B $W/own.safe
# whatever happens, leave the server on the program it started with
restore(){
  rm -f $B.failed
  if ! cmp -s $B $W/own.safe; then
    systemctl stop own-panel own-helper; cp -a $W/own.safe $B
    systemctl reset-failed own-panel own-helper 2>/dev/null; systemctl start own-helper own-panel
  fi
}
trap restore EXIT
# what the helper does once a release is checked: the running program set
# aside, the new one in place, the watcher started from the program set
# aside, and the restart a few seconds later
update_to(){ # program, its tag
  mv $B $B.previous; install -m 0755 "$1" $B
  systemd-run --quiet --unit=own-update-watch-test$RANDOM --collect --property=SyslogIdentifier=own-update-watch $B.previous update-watch "$CUR" "$2"
  systemd-run --quiet --unit=own-update-restart-test$RANDOM --on-active=3 --timer-property=RemainAfterElapse=no --collect /bin/systemctl restart own-helper.service own-panel.service
}
since=$(date '+%Y-%m-%d %H:%M:%S')

echo "-- an update that doesn't work"
cat > $W/own-bad <<'EOS'
#!/bin/sh
case "$1" in
  version) echo "Project OWN 9.9.9" ;;
  *) echo "own: this release can't read its settings (a stand-in for a bad release)" >&2; exit 1 ;;
esac
EOS
t0=$(date +%s)
update_to $W/own-bad v9.9.9
for _ in $(seq 1 240); do
  [ -f /var/lib/own/update-rollback.json ] && ! systemctl list-units --no-legend --state=active,activating 'own-update-watch-*' | grep -q . && break
  sleep 1
done
took=$(( $(date +%s) - t0 ))
check "it was undone by itself" "[ -f /var/lib/own/update-rollback.json ]"
check "in under a minute (${took}s): a program that stops at once isn't waited on" "[ $took -lt 60 ]"
check "the previous program is back" "cmp -s $B $W/own.safe && own version | grep -qF '${CUR#v}'"
check "the one that didn't work is kept aside" "grep -q 'stand-in for a bad release' $B.failed"
check "the panel and the helper run again" "up && systemctl is-active --quiet own-panel own-helper"
check "why is written down, for the panel only" "jq -e '.to==\"v9.9.9\" and .from==\"$CUR\" and .back and (.reason|length>0)' /var/lib/own/update-rollback.json >/dev/null && [ \"\$(stat -c '%a %G' /var/lib/own/update-rollback.json)\" = '640 own' ]"
check "with what they last wrote" "jq -r .log /var/lib/own/update-rollback.json | grep -q 'stand-in for a bad release'"
echo "   why: $(jq -r .reason /var/lib/own/update-rollback.json 2>/dev/null)"
check "still signed in" "c $P/api/me | jq -e '.username==\"boss\"' >/dev/null"
check "the Dashboard says so" "c $P/api/update | jq -e '.undone.to==\"v9.9.9\" and .undone.back' >/dev/null"
check "Doctor lists it" "c $P/api/doctor | jq -e 'any(.[]; .id==\"update-undone\" and .level==\"warn\")' >/dev/null"
check "it's in the activity log" "grep -q '\"action\":\"update.undone\"' /var/lib/own/audit.log"
check "the watcher's own log says what it did" "journalctl -t own-update-watch --since '$since' --no-pager | grep -q \"didn't work\""

echo "-- an update while the last one is still being checked"
systemd-run --quiet --unit=own-update-watch-hold --collect sleep 60
JOB=$(post POST /api/update '{"tag":"v0.29.0"}' | jq -r .job)
for _ in $(seq 1 30); do st=$(c "$P/api/jobs/$JOB" | jq -r .status); case $st in failed|done) break ;; esac; sleep 1; done
check "is refused until it's done" "[ \"$st\" = failed ] && c $P/api/jobs/$JOB | jq -r .error | grep -q 'still being checked' && cmp -s $B $W/own.safe"
systemctl stop own-update-watch-hold 2>/dev/null

echo "-- an update that works"
cp -a $B $W/own-good
since=$(date '+%Y-%m-%d %H:%M:%S')
update_to $W/own-good "$CUR"
for _ in $(seq 1 120); do
  journalctl -t own-update-watch --since "$since" --no-pager | grep -q "$CUR is working" && break
  sleep 1
done
check "the watcher found it working" "journalctl -t own-update-watch --since '$since' --no-pager | grep -q '$CUR is working'"
check "and left it alone" "cmp -s $B $W/own-good && [ -x $B.previous ] && systemctl is-active --quiet own-panel own-helper"
check "the note about the undone one is gone" "[ ! -e /var/lib/own/update-rollback.json ] && up && c $P/api/update | jq -e '.undone == null' >/dev/null"
echo "== $pass passed, $fail failed"
