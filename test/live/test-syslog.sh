#!/bin/bash
# Sending the server's logs to a log server, with listeners on this server
# standing in for it: all the logs over TCP (a line from a program, and the
# panel's activity log, arrive), only security over UDP (a sign-in line
# arrives, an ordinary one doesn't), and TLS to a log server with a
# certificate from its own CA. Then off. Run after e2e.sh.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-syslog; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
command -v socat >/dev/null || DEBIAN_FRONTEND=noninteractive apt-get install -y -q socat >/dev/null 2>&1
W=/tmp/own-syslog-test; rm -rf $W; mkdir -p $W
arrives(){ for _ in $(seq 1 40); do grep -qF "$1" "$2" 2>/dev/null && return 0; sleep 1; done; return 1; }
stop(){ pkill -f "socat .*own-syslog-test" 2>/dev/null; true; }
trap 'stop; c -X DELETE -H "X-CSRF-Token: $CSRF" $P/api/syslog >/dev/null' EXIT
R=$RANDOM$RANDOM

echo "-- all the logs, over TCP"
socat -u TCP-LISTEN:5514,fork,reuseaddr,bind=127.0.0.1 OPEN:$W/tcp.log,creat,append &
sleep 1
S=$(post PUT /api/syslog '{"host":"127.0.0.1","port":5514,"protocol":"tcp","what":"all"}')
echo "$S" | jq -e .error >/dev/null && echo "   $(echo "$S" | jq -r .error)"
check "set up (rsyslog installed and running)" "jq -e '.syslog.protocol == \"tcp\"' <<<\"\$S\" >/dev/null && systemctl is-active --quiet rsyslog && [ -f /etc/rsyslog.d/90-own-forward.conf ]"
logger -t own-test "plain line $R"
check "a program's line arrives" "arrives 'plain line $R' $W/tcp.log"
check "and the panel's activity log (this change)" "arrives 'syslog.set' $W/tcp.log && grep -q 'activity' $W/tcp.log"
check "each line once" "[ \"\$(grep -c 'plain line $R' $W/tcp.log)\" = 1 ]"
T=$(post POST /api/syslog/test '{}' | jq -r .line)
check "the test line arrives" "arrives '$T' $W/tcp.log"
stop

echo "-- only security, over UDP"
socat -u UDP-RECV:5515,reuseaddr OPEN:$W/udp.log,creat,append &
sleep 1
post PUT /api/syslog '{"host":"127.0.0.1","port":5515,"protocol":"udp","what":"security"}' >/dev/null
sleep 2
logger -p authpriv.notice -t sshd "Accepted publickey for tester $R"
logger -p user.info -t own-test "ordinary line $R"
check "a sign-in line arrives" "arrives 'Accepted publickey for tester $R' $W/udp.log"
sleep 3
check "an ordinary one doesn't" "! grep -qF 'ordinary line $R' $W/udp.log"
stop

echo "-- TLS, to a log server with its own CA"
openssl req -x509 -newkey rsa:2048 -nodes -days 2 -subj "/CN=Test Log CA" -keyout $W/ca.key -out $W/ca.pem >/dev/null 2>&1
openssl req -newkey rsa:2048 -nodes -subj "/CN=localhost" -keyout $W/srv.key -out $W/srv.csr >/dev/null 2>&1
printf 'subjectAltName=DNS:localhost\n' > $W/ext
openssl x509 -req -in $W/srv.csr -CA $W/ca.pem -CAkey $W/ca.key -CAcreateserial -days 2 -extfile $W/ext -out $W/srv.pem >/dev/null 2>&1
cat $W/srv.pem $W/srv.key > $W/srv.both
# localhost may be ::1 first (as on GitHub's machines): listen on both where IPv6 is there
PF=""; [ -e /proc/net/if_inet6 ] && PF=",pf=ip6,ipv6only=0"
socat -u OPENSSL-LISTEN:6514,fork,reuseaddr$PF,cert=$W/srv.both,verify=0 OPEN:$W/tls.log,creat,append &
sleep 1
BODY=$(jq -n --rawfile ca $W/ca.pem '{host:"localhost",port:6514,protocol:"tls",what:"all",ca:$ca}')
S=$(post PUT /api/syslog "$BODY")
echo "$S" | jq -e .error >/dev/null && echo "   $(echo "$S" | jq -r .error)"
check "set up with its CA (the CA kept by the helper, not the panel)" "jq -e '.syslog.ownCa' <<<\"\$S\" >/dev/null && [ -f /etc/rsyslog.d/own-syslog-ca.pem ] && ! grep -q 'BEGIN CERTIFICATE' /var/lib/own/state.json"
logger -t own-test "secret line $R"
check "a line arrives over TLS" "arrives 'secret line $R' $W/tls.log"
grep -qF "secret line $R" $W/tls.log || journalctl -u rsyslog --no-pager -n 8 | sed "s/^/   rsyslog: /"
check "a wrong CA is refused before anything changes" "[ \"\$(post PUT /api/syslog '{\"host\":\"localhost\",\"protocol\":\"tls\",\"ca\":\"nonsense\"}' | jq -r .error)\" != null ] && grep -q 6514 /etc/rsyslog.d/90-own-forward.conf"
stop

echo "-- off"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/syslog" >/dev/null
check "nothing is sent any more" "[ ! -e /etc/rsyslog.d/90-own-forward.conf ] && [ ! -e /etc/rsyslog.d/own-syslog-ca.pem ] && c $P/api/syslog | jq -e '.syslog == null' >/dev/null"
check "set up and off are in the activity log" "grep -q '\"syslog.set\"' /var/lib/own/audit.log && grep -q '\"syslog.off\"' /var/lib/own/audit.log"
echo "== $pass passed, $fail failed"
