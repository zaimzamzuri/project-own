#!/bin/bash
# Game servers from LinuxGSM: Luanti (a small open-source game) installed
# from the catalogue's universal game server. LinuxGSM downloads it; Project
# OWN asks it which ports it uses and opens exactly those; it answers on its
# port; the console takes a command (logged); one of each game per server;
# removing closes the ports. Run after e2e.sh. Internet access, about 2 GB
# of disk for LinuxGSM's image.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-lgsm; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 3600); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -3 | sed 's/^/     | /'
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
check "the catalogue offers over a hundred games" "[ \"\$(c $P/api/apps | jq '[.catalog[] | select(.name==\"game-server\") | .game.options[0].choices[]] | length')\" -gt 100 ]"

echo "-- Luanti, through LinuxGSM"
R=$(post POST /api/apps '{"name":"game-server","options":{"game":"luanti"},"anyway":true}')
ID=$(echo "$R" | jq -r .appId); JOB=$(echo "$R" | jq -r .job)
if job "$JOB"; then ok "installed: LinuxGSM downloaded the game and started it"; else bad "install Luanti"; echo "     $R"; fi
PORTS=$(c "$P/api/jobs/$JOB" | jq -r '.result.ports | join(" ")')
check "it said which ports it uses ($PORTS)" "[ \"$PORTS\" = 30000/udp ]"
check "the firewall opens them" "nft list table inet own_filter | grep -Eq 'udp dport 30000 accept'"
check "the game listens there" "ss -uln | grep -q ':30000 '"
check "the panel lists it by the game's name, running" "c $P/api/apps | jq -e --arg id $ID '.installed[] | select(.id==\$id) | .title == \"Luanti (LinuxGSM)\" and .status.running and .console' >/dev/null"
check "its image is pinned to a digest" "grep -Eq 'image: docker.io/gameservermanagers/gameserver:luanti@sha256:[0-9a-f]{64}' /srv/own/apps/$ID/compose.yaml"
check "the game runs as LinuxGSM's own user, not root" "ps -eo user=,args= | grep -v grep | grep -E 'luantiserver|luanti ' | grep -qv '^root'"
check "the console takes a command" "post POST /api/apps/$ID/command '{\"command\":\"/status\"}' | jq -e '.output | test(\"Sending command\")' >/dev/null"
check "console commands are in the activity log" "grep -q 'game-server: /status' /var/lib/own/audit.log"
check "a second Luanti is refused (its ports are taken)" "[ \"\$(c -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -H \"X-CSRF-Token: $CSRF\" $P/api/apps -d '{\"name\":\"game-server\",\"options\":{\"game\":\"luanti\"},\"anyway\":true}')\" = 409 ]"
echo "-- memory: $(docker stats --no-stream --format '{{.MemUsage}}' own-$ID-game-1 2>/dev/null)"

echo "-- removing"
RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$ID?deleteData=1" | jq -r .job); job "$RJ" >/dev/null
check "removed, and its ports closed" "! nft list table inet own_filter | grep -Eq 'udp dport 30000 accept'"
check "nothing of it is left" "[ ! -e /srv/own/apps/$ID ] && ! docker ps -a --format '{{.Names}}' | grep -q own-$ID"
echo "== $pass passed, $fail failed"
