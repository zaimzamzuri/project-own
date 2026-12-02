#!/bin/bash
# Limits for catalogue apps: an app's containers run in its site user's
# slice, so the site's limits hold all of them together and its use is
# counted. Uptime Kuma: in the slice from the start, counted, limited (a
# process in it that grows past the memory limit is stopped, the app keeps
# answering), an app installed before apps went there moved in with one
# restart when its limits are saved, and limits taken off. Run after e2e.sh.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-applimits; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 1800); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
via(){ curl -s -o /dev/null -w '%{http_code}' -H "Host: $1" "http://127.0.0.1$2"; }
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- Uptime Kuma, in its site's slice from the start"
R=$(post POST /api/apps '{"name":"uptime-kuma","domain":"kuma-limits.example.test"}')
if job "$(echo "$R" | jq -r .job)"; then ok "installed Uptime Kuma"; else bad "install Uptime Kuma"; fi
APP=$(echo "$R" | jq -r .appId)
SITE=$(jq -r --arg id "$APP" '.apps[] | select(.id==$id) | .siteId' /var/lib/own/state.json)
SU=$(jq -r --arg id "$SITE" '.sites[] | select(.id==$id) | .sysUser' /var/lib/own/state.json)
UIDN=$(id -u "$SU")
SLICE=user-$UIDN.slice
CG=/sys/fs/cgroup/user.slice/$SLICE
ctrs(){ docker ps -q --filter "label=com.docker.compose.project=own-$APP"; }
parents(){ for x in $(ctrs); do docker inspect -f '{{.HostConfig.CgroupParent}}' "$x"; done | sort -u | tr '\n' ' '; }
inslice(){ for x in $(ctrs); do grep -q "/$SLICE/" "/proc/$(docker inspect -f '{{.State.Pid}}' "$x")/cgroup" || return 1; done; [ -n "$(ctrs)" ]; }
echo "   Docker's cgroup driver: $(docker info --format '{{.CgroupDriver}}'), the containers' parent: $(parents)"
check "its containers run in its site user's slice ($SLICE)" "inslice"
check "named in a compose file of Project OWN's, the app's own untouched" "grep -q 'cgroup_parent: $SLICE' /srv/own/apps/$APP/compose.own.yaml && ! grep -q cgroup_parent /srv/own/apps/$APP/compose.yaml && [ \"\$(stat -c '%a %U' /srv/own/apps/$APP/compose.own.yaml)\" = '600 root' ]"
check "it answers through its site" "curl -sL -H 'Host: kuma-limits.example.test' http://127.0.0.1/ | grep -qi 'uptime kuma'"
check "the Apps page still sees it running (the panel's compose commands read both files)" "c $P/api/apps | jq -e --arg id $APP '.installed[] | select(.id==\$id) | .status.running' >/dev/null"
L=$(c "$P/api/sites/$SITE/limits")
check "its use is counted with its site's ($(echo "$L" | jq -r '.use.memory/1048576|floor') MB)" "jq -e '.canLimit and .use.counted and .use.memory > 10000000' <<<\"\$L\" >/dev/null"

echo "-- limits"
R=$(post PUT "/api/sites/$SITE/limits" '{"cpu":50,"memoryMb":512,"processes":256}')
echo "$R" | jq -e .error >/dev/null && echo "   $(echo "$R" | jq -r .error)"
check "PHP requests at once are refused for an app" "[ \"\$(post PUT /api/sites/$SITE/limits '{\"memoryMb\":512,\"phpWorkers\":4}' | jq -r .error)\" != null ]"
check "the slice holds them: 512 MB, half a core, 256 processes" "[ \"\$(cat $CG/memory.max)\" = 536870912 ] && [ \"\$(cat $CG/cpu.max)\" = '50000 100000' ] && [ \"\$(cat $CG/pids.max)\" = 256 ] && [ \"\$(cat $CG/memory.swap.max)\" = 0 ]"
check "the app kept running (already in its slice: no restart)" "inslice && curl -sL -H 'Host: kuma-limits.example.test' http://127.0.0.1/ | grep -qi 'uptime kuma'"
K=$(ctrs | head -1)
ev(){ awk -v k="$1" '$1 == k {print $2}' $CG/memory.events; }
before=$(ev oom_kill); hbefore=$(ev high)
# grows 16 MB at a time, and gives up by itself after 90 s (exit 3): killing
# docker exec on a timeout would leave it running inside the container
docker exec "$K" node -e 'const a=[],end=Date.now()+90000;(function f(){if(Date.now()>end)process.exit(3);a.push(Buffer.alloc(16<<20,1));setImmediate(f)})()' >/dev/null 2>&1; code=$?
after=$(ev oom_kill); hafter=$(ev high)
# stopped at the limit, or (on some kernels) held back at the 90% mark so it never gets there
check "a process in it that grows past 512 MB is stopped or held back (exit $code; stopped ${before:-0} -> ${after:-0}; held ${hbefore:-0} -> ${hafter:-0})" "{ [ $code = 137 ] && [ \"\${after:-0}\" -gt \"\${before:-0}\" ]; } || { [ $code = 3 ] && [ \"\${hafter:-0}\" -gt \"\${hbefore:-0}\" ]; }"
for _ in $(seq 1 30); do curl -sL -H 'Host: kuma-limits.example.test' http://127.0.0.1/ | grep -qi 'uptime kuma' && break; sleep 2; done
check "and the app keeps answering" "curl -sL -H 'Host: kuma-limits.example.test' http://127.0.0.1/ | grep -qi 'uptime kuma'"

echo "-- an app installed before apps went in their slice"
rm /srv/own/apps/$APP/compose.own.yaml
docker compose --project-name "own-$APP" --project-directory "/srv/own/apps/$APP" -f "/srv/own/apps/$APP/compose.yaml" up --detach --remove-orphans >/dev/null 2>&1
check "(outside it now, as before)" "! inslice"
post PUT "/api/sites/$SITE/limits" '{"cpu":100,"memoryMb":512,"processes":256}' >/dev/null
check "saving its limits moves it in" "inslice && [ -s /srv/own/apps/$APP/compose.own.yaml ]"
for _ in $(seq 1 30); do curl -sL -H 'Host: kuma-limits.example.test' http://127.0.0.1/ | grep -qi 'uptime kuma' && break; sleep 2; done
check "and it answers again" "curl -sL -H 'Host: kuma-limits.example.test' http://127.0.0.1/ | grep -qi 'uptime kuma'"
check "with the new CPU limit" "[ \"\$(cat $CG/cpu.max)\" = '100000 100000' ]"

echo "-- Docker ports past the firewall (Doctor)"
IMG=$(docker inspect -f '{{.Config.Image}}' "$(ctrs | head -1)")
dport(){ c $P/api/doctor | jq -c '[.[] | select(.id=="docker-ports")][0] // {}'; }
check "an app of Project OWN's publishes inside the server only: nothing to warn about" "dport | jq -e '.level==\"ok\"' >/dev/null"
docker run -d --rm --name own-test-exposed -p 18080:3001 "$IMG" >/dev/null
D=$(dport)
check "a container run with -p 18080:3001 is named, open past the firewall" "jq -e '.level==\"warn\" and (.detail|contains(\"own-test-exposed: port 18080/tcp\"))' <<<\"\$D\" >/dev/null"
echo "   $(jq -r .title <<<"$D")"
docker rm -f own-test-exposed >/dev/null 2>&1
docker run -d --rm --name own-test-exposed -p 127.0.0.1:18080:3001 "$IMG" >/dev/null
check "published on 127.0.0.1 instead: fine" "dport | jq -e '.level==\"ok\"' >/dev/null"
docker rm -f own-test-exposed >/dev/null 2>&1

echo "-- limits off"
post PUT "/api/sites/$SITE/limits" '{}' >/dev/null
check "the slice is free again" "[ \"\$(cat $CG/memory.max)\" = max ] && [ \"\$(cat $CG/cpu.max)\" = 'max 100000' ]"
check "the app stays in it, counted" "inslice"
RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$APP?deleteData=1" | jq -r .job)
if job "$RJ"; then ok "removed it"; else bad "remove"; fi
check "nothing of it is left" "[ ! -e /srv/own/apps/$APP ] && [ -z \"\$(ctrs)\" ]"
echo "== $pass passed, $fail failed"
