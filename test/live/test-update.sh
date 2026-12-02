#!/bin/bash
# Updating Project OWN from the panel: check for updates, install a release
# from GitHub (verified against its checksum), restart, and stay signed in.
# Run after e2e.sh. It installs the release named in OWN_TEST_UPDATE_TO
# (default: the latest), so run it last; reinstall your build afterwards.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-upd; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
# A two-factor code works only once, so if the previous test just used it, wait for the next.
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

# Re-running the installer is how people upgrade by hand: both the panel and
# the helper must come back on the new program (not keep running the old one).
if [ -n "${OWN_TEST_INSTALLER:-}" ] && [ -n "${OWN_TEST_BINARY:-}" ]; then
  hpid=$(systemctl show -p MainPID --value own-helper); ppid=$(systemctl show -p MainPID --value own-panel)
  bash "$OWN_TEST_INSTALLER" --binary="$OWN_TEST_BINARY" >/dev/null 2>&1
  check "re-running the installer restarted the helper" "[ \"\$(systemctl show -p MainPID --value own-helper)\" != '$hpid' ]"
  check "and the panel" "[ \"\$(systemctl show -p MainPID --value own-panel)\" != '$ppid' ]"
  check "neither runs a deleted old program" "! readlink /proc/\$(systemctl show -p MainPID --value own-helper)/exe | grep -q deleted && ! readlink /proc/\$(systemctl show -p MainPID --value own-panel)/exe | grep -q deleted"
  check "still signed in" "c $P/api/me | jq -e '.username==\"boss\"' >/dev/null"
fi
check "nothing asked GitHub before anyone clicked" "c $P/api/update | jq -e '.latest == null' >/dev/null"
# (the helper may still be starting after the installer ran again)
for _ in $(seq 1 10); do
  U=$(post POST /api/update/check '{}')
  LATEST=$(echo "$U" | jq -r '.latest.tag // empty')
  [ -n "$LATEST" ] && break
  sleep 5
done
if [ -z "$LATEST" ] && echo "$U" | grep -q "couldn't reach GitHub"; then
  # Now and then a GitHub test machine gets a certificate for no name at all
  # from api.github.com. Show what this server itself gets; when it can't
  # reach GitHub either, nothing here can test updating, so it's skipped.
  echo "     what this server gets from api.github.com:"
  getent ahosts api.github.com | awk '{print $1}' | sort -u | head -4 | sed 's/^/     | address /'
  curl -sv --max-time 15 -o /dev/null https://api.github.com/ 2>&1 | grep -E '^\* +(Connected|SSL connection|subject|issuer|subjectAltName|SSL certificate)|^curl' | sed 's/^/     | /'
  if ! curl -s --max-time 15 -o /dev/null https://api.github.com/; then
    echo "SKIP updating: this server can't reach api.github.com either (${U})"
    echo "== $pass passed, $fail failed, 1 skipped"
    exit 0
  fi
fi
check "check for updates finds the latest release (${LATEST:-none: $U})" "echo \"\$LATEST\" | grep -Eq '^v[0-9]+\\.[0-9]+\\.[0-9]+'"
TO="${OWN_TEST_UPDATE_TO:-$LATEST}"
BJ=$(post POST /api/update '{"tag":"v1; rm -rf /"}' | jq -r .job); sleep 2
check "a bad release name is refused" "c $P/api/jobs/$BJ | jq -e '.status==\"failed\"' >/dev/null"
before=$(stat -c %Y /usr/local/bin/own)
since=$(date '+%Y-%m-%d %H:%M:%S')
touch /tmp/own-update-start
JOB=$(post POST /api/update "{\"tag\":\"$TO\"}" | jq -r .job)
for _ in $(seq 1 120); do
  st=$(c "$P/api/jobs/$JOB" | jq -r .status 2>/dev/null)
  [ "$st" = "done" ] || [ "$st" = "failed" ] && break
  sleep 1
done
check "the update job finished" "[ \"$st\" = done ]"
case "$TO" in
  v0.[0-9].*|v0.1[0-9].*|v0.20.*|v0.21.0) ;; # made before releases were signed
  *) check "the release's signature was checked" "c $P/api/jobs/$JOB | jq -r .log | grep -q 'Signature checked'" ;;
esac
sleep 8
check "the program is now $TO" "own version | grep -qF '${TO#v}'"
check "the previous program is kept for a rollback" "[ -x /usr/local/bin/own.previous ]"
check "panel and helper restarted" "[ \$(stat -c %Y /usr/local/bin/own) -gt $before ] && systemctl is-active --quiet own-panel own-helper"
check "still signed in after the restart" "c $P/api/me | jq -e '.username==\"boss\"' >/dev/null"
check "the update is in the activity log" "grep -q '\"action\":\"update.install\"' /var/lib/own/audit.log"
# the program it replaced (this build) watches the new one, and leaves it alone when it works
for _ in $(seq 1 90); do journalctl -t own-update-watch --since "$since" --no-pager | grep -qF "$TO is working" && break; sleep 1; done
check "the program it replaced checked it and left it" "journalctl -t own-update-watch --since '$since' --no-pager | grep -qF '$TO is working' && own version | grep -qF '${TO#v}' && [ -z \"\$(find /usr/local/bin -maxdepth 1 -name own.failed -newer /tmp/own-update-start)\" ]"
echo "== $pass passed, $fail failed"
