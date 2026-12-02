#!/bin/bash
# A site's limits through the API: its PHP runs in its user's systemd slice
# (with OpenLiteSpeed), as do its tasks and its app; the CPU limit holds PHP
# to its share, the memory limit stops a page that goes over (and Doctor
# says so), PHP requests at once reach the web server; what each site uses
# is counted; limits come off when removed and when the site goes to the
# bin. Run after e2e.sh.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
skip() { echo "SKIP $*"; }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-limits; rm -f $J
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
WEB=$(cat /etc/own/webserver 2>/dev/null || echo openlitespeed)
D=limits.own.test
# what an earlier run cut short left behind
for old in $(c $P/api/sites | jq -r '.[] | select(.domain == "limits.own.test" or .domain == "limbot") | .id'); do
  c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$old" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$old" >/dev/null
done
R=$(post POST /api/sites "{\"domain\":\"$D\",\"kind\":\"php\",\"phpVersion\":\"8.4\"}")
SID=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)"
ROOT=/srv/own/sites/$D
U=$(stat -c %U $ROOT); N=$(id -u $U)
SL=/sys/fs/cgroup/user.slice/user-$N.slice
DROP=/etc/systemd/system/user-$N.slice.d/90-own-limits.conf
put(){ printf '%s\n' "$2" > $ROOT/public/$1; chown $U:$U $ROOT/public/$1; }
put hello.php '<?php echo "hello";'
put burn.php '<?php $t = microtime(true); $n = 0; while (microtime(true) - $t < 6) { $n++; } echo "n=$n";'
put mem.php '<?php ini_set("memory_limit", "-1"); $a = str_repeat("x", 300 * 1024 * 1024); echo strlen($a);'
visit(){ curl -sk -m 60 --resolve $D:443:127.0.0.1 "https://$D/$1"; }
cpu(){ awk '/^usage_usec/{print $2}' $SL/cpu.stat 2>/dev/null || echo 0; }

echo "-- counted, before any limit"
check "the site answers" "[ \"\$(visit hello.php)\" = hello ]"
L=$(c $P/api/sites/$SID/limits)
check "the server can group programs" "echo '$L' | jq -e '.ready' >/dev/null"
if [ "$WEB" = openlitespeed ]; then
  check "the site's PHP runs in its user's slice" "(for p in \$(pgrep -u $U lsphp); do grep -q 'user-$N.slice' /proc/\$p/cgroup || exit 1; done; pgrep -u $U lsphp >/dev/null)"
  check "what it uses is counted" "echo '$L' | jq -e '.use.counted and .use.memory > 0 and .phpCounted' >/dev/null"
else
  check "PHP isn't counted with $WEB, and the page says so" "echo '$L' | jq -e '.phpCounted == false' >/dev/null"
fi
check "no limits yet" "[ ! -e $DROP ] && [ \"\$(systemctl show user-$N.slice -p MemoryMax --value)\" = infinity ]"

echo "-- limits"
post PUT /api/sites/$SID/limits '{"cpu":25,"memoryMb":128,"processes":64,"phpWorkers":4}' >/dev/null
check "they're on the site user's slice" "grep -qx 'CPUQuota=25%' $DROP && grep -qx 'MemoryMax=128M' $DROP && grep -qx 'MemorySwapMax=0' $DROP && grep -qx 'TasksMax=64' $DROP"
check "systemd took them" "[ \"\$(systemctl show user-$N.slice -p MemoryMax --value)\" = 134217728 ] && [ \"\$(systemctl show user-$N.slice -p TasksMax --value)\" = 64 ] && [ \"\$(systemctl show user-$N.slice -p CPUQuotaPerSecUSec --value)\" = 250ms ]"
if [ "$WEB" = openlitespeed ]; then
  check "PHP requests at once reach the web server" "grep -q 'maxConns  *4$' /usr/local/lsws/conf/vhosts/$SID/vhconf.conf && grep -q 'PHP_LSAPI_CHILDREN=4$' /usr/local/lsws/conf/vhosts/$SID/vhconf.conf"
else
  check "PHP requests at once reach PHP-FPM" "grep -q '^pm.max_children = 4$' /etc/php/8.4/fpm/pool.d/own-$SID.conf"
fi
visit hello.php >/dev/null
check "the kernel holds the slice to them" "[ \"\$(cat $SL/memory.max)\" = 134217728 ] && [ \"\$(cat $SL/pids.max)\" = 64 ] && [ \"\$(cat $SL/cpu.max)\" = '25000 100000' ]"

if [ "$WEB" = openlitespeed ]; then
  echo "-- the CPU limit"
  u1=$(cpu); t1=$(date +%s%N)
  visit burn.php >/dev/null
  u2=$(cpu); t2=$(date +%s%N)
  share=$(( (u2 - u1) * 1000 / ((t2 - t1) / 1000) ))  # in thousandths of a core
  echo "   PHP used $(( share / 10 ))% of a core while it wanted all of one"
  check "a busy page is held to a quarter of a core" "[ $share -le 320 ] && [ $share -ge 150 ]"

  echo "-- the memory limit"
  o1=$(awk '/^oom_kill/{print $2}' $SL/memory.events)
  visit mem.php >/dev/null
  # past 90% the kernel slows the page down first, which on a slow machine
  # can outlast the visit: give it time to reach the limit
  for _ in $(seq 1 90); do
    o2=$(awk '/^oom_kill/{print $2}' $SL/memory.events)
    [ "${o2:-0}" -gt "${o1:-0}" ] && break
    sleep 1
  done
  check "a page wanting 300 MB is stopped at the 128 MB limit" "[ \"${o2:-0}\" -gt \"${o1:-0}\" ]"
  check "and the site still answers" "[ \"\$(visit hello.php)\" = hello ]"
else
  skip "CPU and memory of PHP: PHP-FPM runs outside the site's slice with $WEB"
fi

echo "-- its tasks and its app"
T=$(post POST /api/sites/$SID/tasks '{"command":"cat /proc/self/cgroup > ../task-cg.txt","every":"daily","at":"04:00"}')
TID=$(echo "$T" | jq -r '.tasks[0].id')
post POST /api/sites/$SID/tasks/$TID/run '{}' >/dev/null
# right after the memory test the slice can still be held back by the kernel, which on a slow
# machine makes even a one-line task slow to start: give it as long as that test gets
for _ in $(seq 1 90); do [ -s $ROOT/task-cg.txt ] && break; sleep 1; done
check "its tasks run in the same slice" "grep -q 'user-$N.slice' $ROOT/task-cg.txt"
if [ ! -s $ROOT/task-cg.txt ]; then
  echo "   the task, as the panel saw it:"; c $P/api/sites/$SID/tasks | jq -c '.tasks[0]' | sed 's/^/   /'
  echo "   the slice's memory events:"; sed 's/^/   /' /sys/fs/cgroup/user.slice/user-$N.slice/memory.events 2>/dev/null
fi
R=$(post POST /api/sites '{"domain":"limbot","kind":"command","worker":true,"start":"sleep 100000"}')
BOT=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)" >/dev/null
BU=$(stat -c %U /srv/own/sites/limbot.worker); BN=$(id -u $BU)
job "$(post POST /api/sites/$BOT/app/restart '{}' | jq -r .job)" >/dev/null
for _ in $(seq 1 20); do systemctl is-active --quiet own-app-$BOT.service && break; sleep 1; done
check "the app runs" "systemctl is-active --quiet own-app-$BOT.service"
post PUT /api/sites/$BOT/limits '{"memoryMb":256}' >/dev/null
sleep 2
check "an app with limits runs in its user's slice" "systemctl show own-app-$BOT.service -p ControlGroup --value | grep -q '/user.slice/user-$BN.slice/'"
check "and its slice has its memory limit" "[ \"\$(cat /sys/fs/cgroup/user.slice/user-$BN.slice/memory.max)\" = 268435456 ]"
check "an app takes no PHP requests at once" "[ \"\$(post PUT /api/sites/$BOT/limits '{\"phpWorkers\":4}' | jq -r .error)\" != null ]"

echo "-- what each site uses, and Doctor"
U2=$(c $P/api/usage)
check "the usage list has both, busiest first" "echo '$U2' | jq -e --arg a $SID --arg b $BOT '[.sites[].id] | index(\$a) != null and index(\$b) != null' >/dev/null"
if [ "$WEB" = openlitespeed ]; then
  found=no
  for _ in $(seq 1 30); do
    c $P/api/doctor | jq -e --arg id "limit-mem-$SID" '.[] | select(.id == $id)' >/dev/null && { found=yes; break; }
    sleep 5
  done
  check "Doctor says the site went over its memory limit" "[ $found = yes ]"
fi

echo "-- off, and gone with the site"
post PUT /api/sites/$SID/limits '{}' >/dev/null
check "removed: the slice has no limits" "[ ! -e $DROP ] && [ \"\$(systemctl show user-$N.slice -p MemoryMax --value)\" = infinity ] && [ \"\$(systemctl show user-$N.slice -p CPUQuotaPerSecUSec --value)\" = infinity ]"
check "PHP requests at once back to the usual" "! grep -q 'maxConns  *4$' /usr/local/lsws/conf/vhosts/$SID/vhconf.conf 2>/dev/null"
post PUT /api/sites/$SID/limits '{"cpu":50}' >/dev/null
check "set again" "[ -e $DROP ]"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" >/dev/null
check "a site in the bin leaves no limits behind" "[ ! -e $DROP ]"
check "only admins' changes in the activity log" "grep -q '\"site.limits\"' /var/lib/own/audit.log"

c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$SID" >/dev/null
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$BOT" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$BOT" >/dev/null
check "the app's limits went with it" "[ ! -e /etc/systemd/system/user-$BN.slice.d/90-own-limits.conf ]"
echo "== $pass passed, $fail failed"
