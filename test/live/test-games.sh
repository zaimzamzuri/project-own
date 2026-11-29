#!/bin/bash
# Game servers: a Minecraft Java server from the catalogue. It must open its
# game port in the firewall, answer Minecraft's own status request, take
# console commands (logged), get the memory it was given, and close the port
# when removed. Set OWN_TEST_BEDROCK=1 to also try the Bedrock server.
# Run after e2e.sh, on a server with at least 2 GB of memory.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-games; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 1800); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -2 | sed 's/^/     | /'
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
say(){ post POST "/api/apps/$1/command" "{\"command\":\"$2\"}" | jq -r '.output // .error'; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
check "installing without accepting the EULA is refused" \
  "[ \"\$(c -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -H \"X-CSRF-Token: $CSRF\" $P/api/apps -d '{\"name\":\"minecraft-java\"}')\" = 400 ]"

echo "-- Minecraft: Java Edition (Paper)"
R=$(post POST /api/apps '{"name":"minecraft-java","eula":true,"memoryMb":1024,"options":{"motd":"Project OWN test","maxPlayers":"5"}}')
MC=$(echo "$R" | jq -r .appId)
if job "$(echo "$R" | jq -r .job)"; then ok "installed, and ready for players"; else bad "install the Java server"; fi
PUB=$(jq -r --arg id "$MC" '.apps[] | select(.id==$id) | .public' /var/lib/own/state.json)
PORT=${PUB%/*}
check "it took the usual port ($PUB)" "[ \"$PUB\" = 25565/tcp ]"
check "the firewall opens that port" "nft list table inet own_filter | grep -Eq 'tcp dport $PORT accept'"
check "it has no site" "[ \"\$(jq -r --arg id $MC '.apps[] | select(.id==\$id) | .siteId // \"\"' /var/lib/own/state.json)\" = '' ]"
STATUS=$(docker compose -p "own-$MC" exec -T mc mc-monitor status --host 127.0.0.1 --port 25565 2>&1)
check "it answers Minecraft's status request ($(echo "$STATUS" | grep -o 'version=[^ ]*'))" "echo '$STATUS' | grep -q 'online=0' && echo '$STATUS' | grep -q 'max=5'"
check "with the server name it was given" "echo '$STATUS' | grep -q 'Project OWN test'"
check "Java got the memory it was given" "ps -eo args | grep -q '[-]Xmx1024M'"
check "the console answers (list)" "say $MC list | grep -qi 'players online'"
check "and takes commands (difficulty)" "say $MC difficulty | grep -qi 'difficulty is normal'"
check "console commands are in the activity log" "grep -q 'minecraft-java: difficulty' /var/lib/own/audit.log"
check "only invited players may join (whitelist on by default)" "say $MC 'whitelist list' | grep -qi 'whitelisted'"
check "the RCON password isn't in the panel's state" "! grep -q \"\$(grep -o 'RCON_PASSWORD: \"[^\"]*' /srv/own/apps/$MC/compose.yaml | cut -d'\"' -f2)\" /var/lib/own/state.json"
check "the panel lists it, running, with its address" "c $P/api/apps | jq -e --arg id $MC '.installed[] | select(.id==\$id) | .status.running and .public == \"25565/tcp\" and .console' >/dev/null"
check "a second Java server takes the next port" \
  "R2=\$(post POST /api/apps '{\"name\":\"minecraft-java\",\"eula\":true,\"memoryMb\":1024}'); job \$(echo \"\$R2\" | jq -r .job) >/dev/null; MC2=\$(echo \"\$R2\" | jq -r .appId); [ \"\$(jq -r --arg id \$MC2 '.apps[] | select(.id==\$id) | .public' /var/lib/own/state.json)\" = 25566/tcp ] && echo \$MC2 > /tmp/own-mc2"
MC2=$(cat /tmp/own-mc2 2>/dev/null)
sleep 30 # let both settle with nobody playing
echo "-- memory (RSS, MB), each server with a 1 GB heap at most, nobody playing:"
ps -eo rss=,comm= | awk '$2 == "java" {printf "     java %d\n", $1/1024}'

if [ "${OWN_TEST_BEDROCK:-}" = 1 ]; then
  echo "-- Minecraft: Bedrock Edition"
  RB=$(post POST /api/apps '{"name":"minecraft-bedrock","eula":true}')
  MB=$(echo "$RB" | jq -r .appId)
  if job "$(echo "$RB" | jq -r .job)"; then ok "Bedrock installed and ready"; else bad "install Bedrock"; fi
  check "it opens its UDP port" "nft list table inet own_filter | grep -Eq 'udp dport 19132 accept'"
  sleep 20
  ps -eo rss=,comm= | awk '$2 ~ /^bedrock/ {printf "     bedrock_server %d MB\n", $1/1024}'
  RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$MB?deleteData=1" | jq -r .job); job "$RJ" >/dev/null
fi

echo "-- removing"
for id in $MC $MC2; do
  RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$id?deleteData=1" | jq -r .job)
  job "$RJ" >/dev/null
done
check "removed, and the ports closed" "! nft list table inet own_filter | grep -Eq 'tcp dport 2556[56] accept'"
check "nothing of them is left" "[ ! -e /srv/own/apps/$MC ] && ! docker ps -a --format '{{.Names}}' | grep -q own-$MC"
echo "== $pass passed, $fail failed"
