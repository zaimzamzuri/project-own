#!/bin/bash
# fail2ban: installing it, banning an address that keeps guessing passwords
# (the panel's sign-in and a WordPress login page), and unbanning it from the
# panel. Run after e2e.sh on the same server.
#
# fail2ban never bans the server's own addresses, so the "attacker" is a
# small network namespace with its own address (10.250.0.2), joined to the
# server (10.250.0.1) by a virtual cable. It's removed at the end.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-sec; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 600); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -3 | sed 's/^/     | /'
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
banned_in(){ fail2ban-client status "$1" 2>/dev/null | grep 'Banned IP list' | grep -qw "$2"; }
wait_ban(){ for _ in $(seq 1 30); do banned_in "$1" "$2" && return 0; sleep 1; done; return 1; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
# A two-factor code works only once, so if the previous test just used it, wait for the next.
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- installing fail2ban"
JOB=$(post POST /api/packages/install '{"names":["fail2ban"]}' | jq -r .job)
if job "$JOB"; then ok "fail2ban installed"; else bad "install"; fi
check "fail2ban is running" "systemctl is-active --quiet fail2ban"
check "Project OWN's settings pass fail2ban's own check" "fail2ban-client -t >/dev/null 2>&1"
S=$(c $P/api/security)
check "it watches SSH, the panel and WordPress logins" "echo '$S' | jq -e '[.jails[].name] | sort == [\"own-panel\",\"own-wordpress\",\"sshd\"]' >/dev/null"
check "the server itself and Tailscale devices are never banned" "grep -q '127.0.0.1/8 ::1 100.64.0.0/10' /etc/fail2ban/jail.d/own.conf"

# the outsider
ip netns del own-atk 2>/dev/null; ip link del own-atk0 2>/dev/null
ip netns add own-atk
ip link add own-atk0 type veth peer name own-atk1
ip link set own-atk1 netns own-atk
ip addr add 10.250.0.1/30 dev own-atk0
ip link set own-atk0 up
ip netns exec own-atk ip addr add 10.250.0.2/30 dev own-atk1
ip netns exec own-atk ip link set own-atk1 up
ip netns exec own-atk ip link set lo up
ATK=10.250.0.2; SRV=10.250.0.1
# On a server tested before, fail2ban may still remember this address.
fail2ban-client unban "$ATK" >/dev/null 2>&1
atk(){ ip netns exec own-atk "$@"; }
check "the outsider can reach the panel" "atk curl -sfk -m 5 -o /dev/null https://$SRV:8443/api/health"

echo "-- guessing panel passwords from $ATK"
for i in $(seq 1 12); do
  atk curl -sk -m 5 -o /dev/null -X POST -H 'Content-Type: application/json' "https://$SRV:8443/api/login" \
    -d "{\"username\":\"guess$i\",\"password\":\"wrong password $i\"}"
done
check "each failure is logged for fail2ban, address first" "journalctl -u own-panel --since '-2 min' -o cat | grep -q '^failed sign-in from $ATK for user'"
check "the guessing address was banned" "wait_ban own-panel $ATK"
check "it can't reach the panel now" "! atk curl -sk -m 5 -o /dev/null https://$SRV:8443/api/health"
check "the server itself still can" "curl -sfk -m 5 -o /dev/null $P/api/health"
check "the Security page lists the ban" "c $P/api/security | jq -e --arg ip $ATK '.jails[] | select(.name==\"own-panel\") | .banned | index(\$ip)' >/dev/null"
post POST /api/security/unban "{\"ip\":\"$ATK\"}" >/dev/null
check "unbanned from the panel" "! banned_in own-panel $ATK"
check "and it can reach the panel again" "atk curl -sfk -m 5 -o /dev/null https://$SRV:8443/api/health"
check "the unban is in the activity log" "grep -q '\"action\":\"security.unban\"' /var/lib/own/audit.log"

echo "-- guessing a WordPress password from $ATK"
for i in $(seq 1 12); do
  atk curl -s -m 5 -o /dev/null -X POST -H 'Host: blog.example.test' "http://$SRV/wp-login.php" -d "log=admin&pwd=guess$i"
done
check "WordPress login guessing gets banned" "wait_ban own-wordpress $ATK"
check "it can't reach the sites now" "! atk curl -s -m 5 -o /dev/null -H 'Host: blog.example.test' http://$SRV/"
fail2ban-client unban "$ATK" >/dev/null 2>&1
check "and can again once unbanned" "atk curl -s -m 5 -o /dev/null -H 'Host: blog.example.test' http://$SRV/"

ip netns del own-atk 2>/dev/null; ip link del own-atk0 2>/dev/null
echo "-- memory (RSS, MB):"
ps -o rss=,args= -C fail2ban-server,python3 | awk '/fail2ban/ {printf "     fail2ban-server %d\n", $1/1024}'
echo "== $pass passed, $fail failed"
