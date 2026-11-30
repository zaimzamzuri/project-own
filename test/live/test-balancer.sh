#!/bin/bash
# Load balancer: backends tested before use (a dead one explained, a
# different app and its sessions noticed), a balancer built through the
# API, visitors shared between two real backends under load, the proof
# passing with its failover drill, a backend that dies skipped while
# visitors still get in, Doctor saying so with what to do, backends
# changed, and nothing left after removal. Two backends run here, on
# PHP's own web server. Run after e2e.sh (it needs PHP 8.4). It runs on
# whichever web server is in use: OpenLiteSpeed, Nginx or Apache.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-balancer; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 600); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "") + "\n" + ((.log // "") | split("\n") | .[-8:] | join("\n"))'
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

# Two backends serving the same site, and a third, different app with sessions.
WEB=$(cat /etc/own/webserver 2>/dev/null || echo openlitespeed)
echo "-- on $WEB"
PHP=/usr/local/lsws/lsphp84/bin/php
[ "$WEB" = openlitespeed ] || PHP=/usr/bin/php8.4
B=/tmp/own-lb; rm -rf $B; mkdir -p $B/same $B/other
printf '<?php usleep(150000); echo "the same page";' > $B/same/index.php
printf '<?php echo "ok";' > $B/same/health.php
printf '<?php session_start(); echo "another app";' > $B/other/index.php
start(){ setsid $PHP -S 127.0.0.1:$1 -t $B/$2 > $B/log-$1 2>&1 & echo $!; }
P1=$(start 18201 same); P2=$(start 18202 same); P3=$(start 18203 other)
sleep 1
hits(){ grep -c ' GET /' $B/log-$1 2>/dev/null || echo 0; }
# Answers hold apostrophes ("isn't"), which can't go inside the checks' quotes:
# keep(R) puts one in a file the checks read.
RJ=/tmp/own-lb-answer.json
keep(){ printf '%s' "$1" > $RJ; }

echo "-- testing backends before use"
R=$(post POST /api/balancers/probe '{"backends":[{"address":"127.0.0.1:18201"},{"address":"127.0.0.1:18202"}],"healthPath":"/","domain":"lb.own.test"}')
keep "$R"; check "two good backends are ready, serving the same page" "jq -e '.ready and .same and (.probes | length == 2) and (.probes[0].millis > 0)' $RJ >/dev/null"
R=$(post POST /api/balancers/probe '{"backends":[{"address":"127.0.0.1:18201"},{"address":"127.0.0.1:18299"}],"healthPath":"/"}')
keep "$R"; check "a dead one isn't, and says what to do ($(jq -r '.probes[1].problem' $RJ))" "jq -e '(.ready | not) and (.probes[1].problem | test(\"Nothing is listening\")) and (.probes[1].advice | length > 20)' $RJ >/dev/null"
R=$(post POST /api/balancers/probe '{"backends":[{"address":"127.0.0.1:18201"},{"address":"127.0.0.1:18203"}],"healthPath":"/"}')
keep "$R"; check "a different app is noticed, and its sessions" "jq -e '(.same | not) and (.sessions | index(\"PHPSESSID\")) != null' $RJ >/dev/null"
R=$(post POST /api/balancers/probe '{"backends":[{"address":"127.0.0.1:8443"}],"healthPath":"/"}')
keep "$R"; check "the panel can't be a backend" "jq -e '.error' $RJ >/dev/null"

echo "-- building it"
R=$(post POST /api/sites '{"domain":"lb.own.test","kind":"balancer","backends":[{"address":"127.0.0.1:18201"},{"address":"127.0.0.1:18202"}],"healthPath":"/health.php"}')
LB=$(echo "$R" | jq -r .siteId)
check "built" "job $(echo "$R" | jq -r .job)"
case $WEB in
  nginx) V=/etc/nginx/own/$LB.conf ;;
  apache) V=/etc/apache2/sites-enabled/own-$LB.conf ;;
  *) V=/usr/local/lsws/conf/vhosts/$LB/vhconf.conf ;;
esac
# how many backends the web config sends visitors to
members(){
  case $WEB in
    nginx) sed -n '/^upstream /,/^}/p' $V | grep -c '^ *server ' ;;
    apache) grep 'BalancerMember' $V | sort -u | wc -l ;; # once for HTTP, once for HTTPS
    *) grep -E '^ *workers ' $V | grep -o 'proxy::' | wc -l ;;
  esac
}
check "its web config balances over both" "[ \$(members) = 2 ]"
via(){ curl -sk --max-time 15 --resolve lb.own.test:443:127.0.0.1 -o /dev/null -w '%{http_code}\n' https://lb.own.test/; }
: > $B/log-18201; : > $B/log-18202
CODES=$(for _ in $(seq 1 30); do via & done; wait)
check "30 visits at once all get a page" "[ \"\$(echo '$CODES' | grep -c '^200$')\" = 30 ]"
check "and are shared between the backends ($(hits 18201) and $(hits 18202))" "[ \$(hits 18201) -gt 0 ] && [ \$(hits 18202) -gt 0 ]"
R=$(post POST /api/sites/$LB/balancer/check '{}'); JB=$(echo "$R" | jq -r .job)
job "$JB" >/dev/null
RES=$(c "$P/api/jobs/$JB" | jq -c .result)
keep "$RES"; check "the proof passes, failover drill included ($(jq '.steps | length' $RJ) steps)" "jq -e '.ok and ([.steps[] | select(.title | test(\"the others carry\"))] | length == 2)' $RJ >/dev/null"
check "and puts every backend back" "[ \$(members) = 2 ]"

echo "-- a backend dies"
kill $P1; sleep 1
CODES=$(for _ in $(seq 1 10); do via; done)
check "visitors still get in" "[ \"\$(echo '$CODES' | grep -c '^200$')\" = 10 ]"
c "$P/api/sites/$LB/balancer" >/dev/null
check "its card says which one, and why" "c $P/api/sites/$LB/balancer | jq -e '.check.probes[0].ok == false and .check.probes[1].ok' >/dev/null"
check "Doctor says so, with what to do" "c $P/api/doctor | jq -e '[.[] | select(.title | test(\"lb.own.test: 1 of 2 backends\"))][0].fix | length > 20' >/dev/null"

echo "-- changing its backends"
R=$(post PUT /api/sites/$LB/balancer '{"backends":[{"address":"127.0.0.1:18202"}],"healthPath":"/"}')
check "the dead one is replaced" "job $(echo "$R" | jq -r .job) && [ \$(members) = 1 ] && c $P/api/sites/$LB/balancer | jq -e '.check.ready' >/dev/null"
check "Doctor is happy again" "! c $P/api/doctor | jq -e '.[] | select(.title | test(\"lb.own.test\"))' >/dev/null"

echo "-- removing"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$LB" >/dev/null
check "its web config is gone" "[ ! -e $V ]"
kill $P2 $P3 2>/dev/null; rm -rf $B
echo "== $pass passed, $fail failed"
