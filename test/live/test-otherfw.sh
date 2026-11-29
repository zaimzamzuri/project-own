#!/bin/bash
# Another firewall on the server (Oracle Cloud's Ubuntu image ships iptables
# rules that reject everything except SSH): taking over from its catch-all
# rule, undoing that, and keeping it after a confirm.
# Run after e2e.sh, on a server that has such rules (/etc/iptables/rules.v4
# with a final "-A INPUT -j REJECT"). It takes about two minutes, because it
# waits for the 90-second undo.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-otherfw; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
catchall() { iptables -S INPUT | grep -Eq '^-A INPUT -j (REJECT|DROP)'; }

if ! [ -f /etc/iptables/rules.v4 ] || ! grep -Eq '^-A INPUT -j (REJECT|DROP)' /etc/iptables/rules.v4; then
  echo "This server has no catch-all iptables rule to take over from; nothing to test."
  exit 0
fi
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
# A two-factor code works only once, so if the previous test just used it, wait for the next.
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
FW=$(c $P/api/firewall)
EXTRA=$(echo "$FW" | jq -c '.extraPorts // []'); FROM=$(echo "$FW" | jq -c '.panelFrom // []')
BODY="{\"extraPorts\":$EXTRA,\"panelFrom\":$FROM}"

# put the catch-all back as it was before setup, if an earlier run removed it
catchall || iptables-restore < /etc/iptables/rules.v4
check "Doctor warns about the other firewall" "c $P/api/doctor | jq -e '.[] | select(.id==\"other-firewall\")' >/dev/null"

echo "-- apply, then don't confirm"
post PUT /api/firewall "$BODY" >/dev/null
check "catch-all removed at once" "! catchall"
check "its rules were saved for an undo" "[ -f /etc/own/other-firewall-before.v4 ]"
check "the file on disk is untouched until confirmed" "grep -Eq '^-A INPUT -j (REJECT|DROP)' /etc/iptables/rules.v4"
check "SSH still allowed by it" "iptables -S INPUT | grep -q 'dport 22'"
echo "   waiting for the 90-second undo..."
sleep 85
check "nothing undone before 85 seconds" "! catchall"
for _ in $(seq 1 15); do catchall && break; sleep 1; done
check "the undo brought the catch-all back by 100 seconds" "catchall"
check "and cleared the saved copy" "[ ! -f /etc/own/other-firewall-before.v4 ]"

echo "-- apply and confirm"
post PUT /api/firewall "$BODY" >/dev/null
post POST /api/firewall/confirm '{}' >/dev/null
check "catch-all removed" "! catchall"
check "removed on disk too, so it lasts after a restart" "! grep -Eq '^-A INPUT -j (REJECT|DROP)' /etc/iptables/rules.v4"
check "the original is backed up" "grep -Eq '^-A INPUT -j (REJECT|DROP)' /etc/iptables/rules.v4.own-backup"
check "SSH rule kept on disk" "grep -q 'dport 22' /etc/iptables/rules.v4"
check "Oracle's own OUTPUT rules kept" "! grep -q InstanceServices /etc/iptables/rules.v4.own-backup || grep -q InstanceServices /etc/iptables/rules.v4"
if command -v netfilter-persistent >/dev/null; then
  netfilter-persistent reload >/dev/null 2>&1
  check "still gone after reloading the saved rules" "! catchall"
fi
check "Project OWN's own firewall still drops everything else" "nft list table inet own_filter | grep -q 'policy drop'"
check "Doctor no longer warns" "! c $P/api/doctor | jq -e '.[] | select(.id==\"other-firewall\")' >/dev/null"
echo "== $pass passed, $fail failed"
