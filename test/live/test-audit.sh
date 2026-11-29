#!/bin/bash
# The security check-up (Lynis) and the malware scan (ClamAV): installing
# them, a check-up with a score, a scan that finds the standard EICAR test
# file in a site (but not in its logs), Doctor reporting it, and a clean
# scan once it's gone. Run after e2e.sh.
#
# The EICAR test string is harmless by design: every antivirus treats it as
# a virus so scanners can be tested. It's kept reversed here so the antivirus
# on a developer's own computer doesn't flag this script.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-audit; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 3600); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -2 | sed 's/^/     | /'
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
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

echo "-- the security check-up (Lynis)"
if job "$(post POST /api/packages/install '{"names":["lynis"]}' | jq -r .job)"; then ok "Lynis installed"; else bad "install Lynis"; fi
if job "$(post POST /api/security/audit '{}' | jq -r .job)"; then ok "the check-up ran"; else bad "the check-up"; fi
SEC=$(c $P/api/security)
SCORE=$(echo "$SEC" | jq -r '.audit.score // -1')
check "it gave a score ($SCORE of 100)" "[ $SCORE -gt 0 ] && [ $SCORE -le 100 ]"
check "with its findings ($(echo "$SEC" | jq '.audit.warnings | length') warnings, $(echo "$SEC" | jq '.audit.suggestions | length') suggestions)" "echo '$SEC' | jq -e '.audit.suggestions | length > 0' >/dev/null"
check "Lynis's full report is readable only by root" "[ \"\$(stat -c '%a %U' /var/lib/own/security/lynis-report.dat)\" = '600 root' ]"
check "the check-up is in the activity log" "grep -q '\"security.audit\"' /var/lib/own/audit.log"

echo "-- the malware scan (ClamAV)"
if job "$(post POST /api/packages/install '{"names":["clamav"]}' | jq -r .job)"; then ok "ClamAV installed"; else bad "install ClamAV"; fi
for _ in $(seq 1 120); do
  [ "$(c $P/api/security | jq -r .definitions)" = true ] && break
  sleep 5
done
check "its virus definitions downloaded" "[ \"\$(c $P/api/security | jq -r .definitions)\" = true ]"
SITE=$(jq -r '.sites[0].domain' /var/lib/own/state.json)
D=/srv/own/sites/$SITE
eicar() {
  local s='*H+H$!ELIF-TSET-SURIVITNA-DRADNATS-RACIE$}7)CC7)^P(45XZP\4[PA@%P!O5X' r='' i
  for ((i = ${#s} - 1; i >= 0; i--)); do r+=${s:i:1}; done
  printf '%s' "$r"
}
eicar > "$D/public/own-test-eicar.php"
eicar > "$D/logs/own-test-eicar.log"
if job "$(post POST /api/security/scan '{}' | jq -r .job)"; then ok "the scan ran"; else bad "the scan"; fi
SEC=$(c $P/api/security)
check "it found the test file in the site ($(echo "$SEC" | jq -r '.scan.found[0].signature // "nothing"'))" \
  "echo '$SEC' | jq -e '.scan.found | map(select(.path | endswith(\"public/own-test-eicar.php\"))) | length == 1' >/dev/null"
check "but not in the site's logs, which record attacks rather than run them" \
  "! echo '$SEC' | jq -e '.scan.found[] | select(.path | contains(\"/logs/\"))' >/dev/null"
check "it counted the files it read ($(echo "$SEC" | jq -r .scan.files))" "[ \"\$(echo '$SEC' | jq -r .scan.files)\" -gt 0 ]"
check "Doctor reports the malware" "c $P/api/doctor | jq -e '.[] | select(.id==\"malware\")' >/dev/null"
rm -f "$D/public/own-test-eicar.php" "$D/logs/own-test-eicar.log"
if job "$(post POST /api/security/scan '{}' | jq -r .job)"; then ok "scanned again"; else bad "second scan"; fi
check "now nothing is found" "c $P/api/security | jq -e '.scan.found | length == 0' >/dev/null"
check "and Doctor is quiet about it" "! c $P/api/doctor | jq -e '.[] | select(.id==\"malware\")' >/dev/null"

echo "-- weekly checks"
check "can be turned on" "post PUT /api/security/settings '{\"weekly\":true}' | jq -e '.weekly == true' >/dev/null"
check "and off" "post PUT /api/security/settings '{\"weekly\":false}' | jq -e '.weekly == false' >/dev/null"
echo "-- memory (RSS, MB):"
ps -eo rss=,comm= | awk '/freshclam/ {m[$2]+=$1} END {for (k in m) printf "     %-12s %d\n", k, m[k]/1024}'
echo "== $pass passed, $fail failed"
