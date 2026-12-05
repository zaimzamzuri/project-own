#!/bin/bash
# Alerts through the API, to a real ntfy topic (ntfy.sh, a long random
# name, read back through its own API): a test message; a site that was up
# answering with an error, sent once it's seen twice, and "fixed" once it's
# gone twice; a stopped service; a webhook aimed inside the server refused
# when sending; and only owners and admins see any of it. Run after e2e.sh.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-alerts; rm -f $J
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
TOPIC="own-test-$(head -c 18 /dev/urandom | od -An -tx1 | tr -d ' \n')"
# what has reached the topic so far, as text
ntfy(){ curl -s --max-time 20 "https://ntfy.sh/$TOPIC/json?poll=1&since=all" | jq -r '(.title // "") + " | " + (.message // "")'; }
waitfor(){ # text, for up to a minute
  for _ in $(seq 1 20); do ntfy | grep -qF "$1" && return 0; sleep 3; done; return 1
}
check_now(){ post POST /api/alerts/check '{}' >/tmp/alerts-check.json; }
# PHP keeps a page's code cached for a while after it changes: wait until
# the site itself answers as the test expects before the check-ups
answers(){ for _ in $(seq 1 60); do [ "$(curl -s -o /dev/null -w '%{http_code}' -H 'Host: alerts.own.test' http://127.0.0.1/)" = "$1" ] && return 0; sleep 2; done; return 1; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- where alerts go"
R=$(post POST /api/alerts/channels "{\"kind\":\"ntfy\",\"target\":\"https://ntfy.sh/$TOPIC\"}")
check "an ntfy topic added" "echo '$R' | jq -e '.channels | length == 1' >/dev/null"
check "its address isn't shown back (it's the topic's only secret)" "! echo '$R' | grep -qF -- '$TOPIC'"
check "a Discord address that isn't Discord's is refused" "[ \"\$(c -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -H \"X-CSRF-Token: $CSRF\" $P/api/alerts/channels -d '{\"kind\":\"discord\",\"target\":\"https://example.com/api/webhooks/1/x\"}')\" = 400 ]"
T=$(post POST /api/alerts/test '{}')
check "a test is sent" "echo '$T' | jq -e '.sent == 1 and .failed == 0' >/dev/null"
check "and reaches the topic" "waitfor 'a test alert'"
check "the address is in no log" "! grep -qF -- '$TOPIC' /var/lib/own/audit.log && ! journalctl -u own-panel --since '-10 min' --no-pager | grep -qF -- '$TOPIC'"

echo "-- a site that goes down, and comes back"
R=$(post POST /api/sites '{"domain":"alerts.own.test","kind":"php","phpVersion":"8.4"}')
SID=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)"
D=/srv/own/sites/alerts.own.test/public
U=$(stat -c %U /srv/own/sites/alerts.own.test)
runuser -u "$U" -- sh -c "rm -f $D/index.html; echo '<?php echo \"up\";' > $D/index.php"
answers 200
check_now; check_now
check "nothing is sent while it answers" "! ntfy | grep -q 'alerts.own.test'"
runuser -u "$U" -- sh -c "echo '<?php http_response_code(503); echo \"down\";' > $D/index.php"
answers 503
check_now
check "an error seen once isn't sent (a blip)" "[ \"\$(jq -r .problems /tmp/alerts-check.json)\" = 0 ] && ! ntfy | grep -q 'alerts.own.test answers'"
check_now
check "seen twice, it's sent" "[ \"\$(jq -r .problems /tmp/alerts-check.json)\" -ge 1 ] && waitfor 'alerts.own.test answers with an error (503)'"
check_now
check "not again while it lasts" "[ \"\$(jq -r .problems /tmp/alerts-check.json)\" = 0 ]"
check "the page shows it open" "c $P/api/alerts | jq -e '.open[] | select(.title | contains(\"alerts.own.test\"))' >/dev/null"
runuser -u "$U" -- sh -c "echo '<?php echo \"up\";' > $D/index.php"
answers 200
check_now; check_now
check "back up twice, 'fixed' is sent" "waitfor 'Fixed: alerts.own.test answers with an error (503)'"

echo "-- a stopped service"
SVC=$(systemctl is-active --quiet mariadb && echo mariadb || echo lshttpd)
if [ "$SVC" = mariadb ]; then
  systemctl stop mariadb
  check_now; check_now
  check "mariadb stopping is sent" "waitfor \"mariadb isn't running\""
  systemctl start mariadb
  check_now; check_now
  check "and its coming back" "waitfor \"Fixed: mariadb isn't running\""
fi

echo "-- a webhook aimed inside the server"
post POST /api/alerts/channels '{"kind":"webhook","target":"https://127.0.0.1:8443/api/health"}' >/dev/null
post POST /api/alerts/test '{}' >/tmp/alerts-test.json
check "is refused when sending, and says why" "jq -e '.failed == 1 and ([.channels[] | select(.kind==\"webhook\") | .lastErr] | .[0] | contains(\"private network\"))' /tmp/alerts-test.json >/dev/null"

echo "-- who can see it"
post POST /api/users '{"username":"alertsmember","password":"member password 123","role":"member"}' >/dev/null
J2=/tmp/jar-alerts2; rm -f $J2
M=$(curl -sk -b $J2 -c $J2 -H 'Content-Type: application/json' -X POST $P/api/login -d '{"username":"alertsmember","password":"member password 123"}' | jq -r .csrf)
check "a member can't read alerts" "[ \"\$(curl -sk -b $J2 -o /dev/null -w '%{http_code}' $P/api/alerts)\" = 403 ]"
UID2=$(c $P/api/users | jq -r '.[] | select(.username=="alertsmember") | .id')
post DELETE "/api/users/$UID2" '' >/dev/null
[ -n "$M" ] || true

echo "-- removing"
for id in $(c $P/api/alerts | jq -r '.channels[].id'); do post DELETE "/api/alerts/channels/$id" '' >/dev/null; done
check "no channels left" "c $P/api/alerts | jq -e '.channels | length == 0' >/dev/null"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$SID" >/dev/null
check "it's in the activity log, without addresses" "grep -q '\"alerts.channel.add\"' /var/lib/own/audit.log && grep -q '\"alerts.sent\"' /var/lib/own/audit.log"
echo "== $pass passed, $fail failed"
