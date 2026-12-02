#!/bin/bash
# Upgrading from an older release. The old release is installed with its own
# installer and filled by its own end-to-end test (an owner, sites, a
# database, a backup), as a real server of that time would be. Then it's
# upgraded the way people do: with a build given in OWN_UPGRADE_BINARY, the
# installer is run again with it; without one, the panel's own update (or,
# for releases before it had one, the installer) takes the latest release
# from GitHub. Everything the old server had must still be there and work,
# and the new release's own settings must reach the old sites.
#
#   OWN_UPGRADE_FROM=v0.20.0 [OWN_UPGRADE_BINARY=./own] bash test-upgrade.sh
#
# Run as root on a fresh server (it installs Project OWN).
set -u
export LC_ALL=C DEBIAN_FRONTEND=noninteractive
FROM=${OWN_UPGRADE_FROM:?set OWN_UPGRADE_FROM to a release, such as v0.20.0}
BIN=${OWN_UPGRADE_BINARY:-}
NEW_SRC=${OWN_SRC_DIR:-$(cd "$(dirname "$0")/../.." && pwd)}
REPO=zaimzamzuri/project-own
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-upgrade
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 900); do
    st=$(c "$P/api/jobs/$id" | jq -r .status 2>/dev/null)
    [ "$st" = running ] || [ -z "$st" ] || break
    sleep 1
  done
  [ "$st" = "done" ]
}
login(){
  rm -f $J
  local secret pw
  secret=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
  pw="${OWN_TEST_PASSWORD:-correct horse battery}"
  for _ in 1 2 3; do
    CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$pw\",\"code\":\"$(oathtool --totp -b "$secret")\"}" | jq -r .csrf)
    [ -n "$CSRF" ] && [ "$CSRF" != null ] && return 0
    sleep $(( 31 - $(date +%s) % 30 ))
  done
  return 1
}
up(){ for _ in $(seq 1 120); do c $P/api/health | jq -e '.status=="ok"' >/dev/null 2>&1 && return 0; sleep 1; done; return 1; }
body(){ curl -s -m 20 -H "Host: $1" http://127.0.0.1/ | sha256sum | cut -c1-16; }

echo "=== $FROM, as it was"
apt-get install -y -q jq oathtool curl >/dev/null 2>&1
old=$(mktemp -d)
curl -fsSL "https://github.com/$REPO/archive/refs/tags/$FROM.tar.gz" | tar -xz -C "$old" --strip-components=1 || { echo "FAIL couldn't fetch $FROM"; echo "== 0 passed, 1 failed"; exit 1; }
if bash "$old/install/install.sh" --version="$FROM" > /tmp/own-upgrade-install-old.log 2>&1; then ok "$FROM installed with its own installer"; else bad "install $FROM"; tail -5 /tmp/own-upgrade-install-old.log; echo "== $pass passed, $fail failed"; exit 1; fi
check "it runs $FROM" "own version | grep -qF '${FROM#v}'"
bash "$old/test/live/e2e.sh" > /tmp/own-upgrade-e2e-old.log 2>&1
grep -E '^== ' /tmp/own-upgrade-e2e-old.log | sed 's/^/   its own end-to-end test: /'
check "its own end-to-end test left an owner, sites and a backup" "login && [ \"\$(c $P/api/sites | jq 'length')\" -ge 1 ]"
login
SITES=$(c $P/api/sites | jq -c '[.[] | {id, domain, kind}]')
declare -A HASH BACKUPS
for row in $(echo "$SITES" | jq -r '.[] | select(.kind=="php" or .kind=="static") | "\(.id)|\(.domain)"'); do
  id=${row%%|*}; d=${row#*|}
  HASH[$id]=$(body "$d")
  BACKUPS[$id]=$(c "$P/api/sites/$id/backups" | jq '.backups | length')
done
DBS=$(c $P/api/databases | jq -c '[.[]?.name] | sort' 2>/dev/null || echo '[]')
echo "   it has $(echo "$SITES" | jq length) sites, databases $DBS"

echo "=== upgraded"
if [ -n "$BIN" ]; then
  if bash "$NEW_SRC/install/install.sh" --binary="$BIN" > /tmp/own-upgrade-install-new.log 2>&1; then ok "the installer ran again with the new build"; else bad "the installer with the new build"; tail -5 /tmp/own-upgrade-install-new.log; fi
else
  LATEST=$(post POST /api/update/check '{}' | jq -r '.latest.tag // empty')
  if [ -n "$LATEST" ]; then
    JOB=$(post POST /api/update "{\"tag\":\"$LATEST\"}" | jq -r .job)
    for _ in $(seq 1 300); do
      st=$(c "$P/api/jobs/$JOB" | jq -r .status 2>/dev/null)
      [ "$st" = "done" ] || [ "$st" = "failed" ] && break
      sleep 1
    done
    check "the panel's own update to $LATEST finished" "[ \"$st\" = done ]"
  else
    # before the panel could update itself: the installer, as people did then
    if bash "$NEW_SRC/install/install.sh" > /tmp/own-upgrade-install-new.log 2>&1; then ok "the installer brought the latest release"; else bad "the installer"; tail -5 /tmp/own-upgrade-install-new.log; fi
  fi
fi
sleep 5; up
check "the panel and helper are up" "systemctl is-active --quiet own-panel own-helper && c $P/api/health | jq -e '.status==\"ok\"' >/dev/null"
NOW=$(own version)
check "it runs the new program ($NOW)" "! echo '$NOW' | grep -qF ' ${FROM#v}'"
check "the owner still signs in, with the same two-factor secret" "login"
check "every site is still there" "[ \"\$(c $P/api/sites | jq -c '[.[] | {id, domain, kind}] | sort_by(.id)')\" = \"\$(echo '$SITES' | jq -c 'sort_by(.id)')\" ]"
for id in "${!HASH[@]}"; do
  d=$(echo "$SITES" | jq -r --arg id "$id" '.[] | select(.id==$id) | .domain')
  check "$d answers as before" "[ \"\$(body $d)\" = '${HASH[$id]}' ]"
  check "$d keeps its ${BACKUPS[$id]} backups" "[ \"\$(c $P/api/sites/$id/backups | jq '.backups | length')\" = '${BACKUPS[$id]}' ]"
done
check "the databases are all there" "[ \"\$(c $P/api/databases | jq -c '[.[]?.name] | sort')\" = '$DBS' ]"
# the new release's web server settings reach the old sites (here: hidden
# files refused, from v0.20.0)
for id in "${!HASH[@]}"; do
  f=/usr/local/lsws/conf/vhosts/$id/vhconf.conf
  [ -f "$f" ] && check "$id's web server settings are the new release's" "grep -q 'context exp:/' $f"
done
first=$(echo "$SITES" | jq -r '[.[] | select(.kind=="php" or .kind=="static")][0].id // empty')
if [ -n "$first" ] && [ "${BACKUPS[$first]:-0}" -ge 1 ]; then
  d=$(echo "$SITES" | jq -r --arg id "$first" '.[] | select(.id==$id) | .domain')
  snap=$(c "$P/api/sites/$first/backups" | jq -r '.backups[0].id')
  if job "$(post POST "/api/sites/$first/restore" "{\"snapshot\":\"$snap\",\"what\":\"all\"}" | jq -r .job)"; then ok "a backup made by $FROM restores"; else bad "restore a backup made by $FROM"; fi
  check "and $d answers as before" "[ \"\$(body $d)\" = '${HASH[$first]}' ]"
fi
R=$(post POST /api/sites '{"domain":"after-upgrade.own.test","kind":"static"}')
job "$(echo "$R" | jq -r .job)" >/dev/null
check "a new site works after the upgrade" "curl -s -o /dev/null -w '%{http_code}' -H 'Host: after-upgrade.own.test' http://127.0.0.1/ | grep -qE '^(200|403)$'"
check "Doctor answers" "c $P/api/doctor | jq -e 'type==\"array\"' >/dev/null"
echo "== $pass passed, $fail failed"
