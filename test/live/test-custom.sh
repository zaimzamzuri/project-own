#!/bin/bash
# Your own Docker apps and the community catalogue: a community app (IT
# Tools) and a compose file of your own (nginx serving a folder) installed,
# each served through its own site and published only on 127.0.0.1; compose
# files that ask for too much (privileged, the server's root folder, the
# Docker socket, the host network) refused before anything runs, with
# nothing left behind. Run after e2e.sh. Internet access.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-custom; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 1200); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ]
}
joberr(){ c "$P/api/jobs/$1" | jq -r '.error // ""'; }
site(){ curl -sk --resolve "$1:443:127.0.0.1" "https://$1/${2:-}"; }
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- the community catalogue"
c $P/api/apps/community > /tmp/own-community.json
check "it lists the community's apps ($(jq '.apps | length' /tmp/own-community.json))" "[ \"\$(jq '.apps | length' /tmp/own-community.json)\" -ge 10 ]"
SPEC=$(jq -c '.apps[] | select(.name=="it-tools") | {title, compose, service, port, folders, source: "community:it-tools"}' /tmp/own-community.json)
R=$(post POST /api/apps "{\"name\":\"custom\",\"domain\":\"tools.own.test\",\"custom\":$SPEC}")
IT=$(echo "$R" | jq -r .appId)
if job "$(echo "$R" | jq -r .job)"; then ok "installed IT Tools from it"; else bad "install IT Tools: $(joberr "$(echo "$R" | jq -r .job)")"; fi
check "its site serves it" "site tools.own.test | grep -qi 'it-tools\|IT Tools'"
check "published on 127.0.0.1 only" "docker ps --filter label=com.docker.compose.project=own-$IT --format '{{.Ports}}' | grep -Eq '^127\.0\.0\.1:2[0-9]{4}->80/tcp$'"

echo "-- a compose file of your own"
COMPOSE='services:\n  web:\n    image: nginx:1.27-alpine\n    container_name: mine\n    ports: [\"18080:80\", \"0.0.0.0:18443:443\"]\n    volumes: [\"./html:/usr/share/nginx/html:ro\"]\n    environment: {NOTE: \"costs $$5\"}\n'
R=$(post POST /api/apps "{\"name\":\"custom\",\"domain\":\"mine.own.test\",\"custom\":{\"title\":\"My page\",\"compose\":\"$COMPOSE\",\"service\":\"web\",\"port\":80}}")
MINE=$(echo "$R" | jq -r .appId)
if job "$(echo "$R" | jq -r .job)"; then ok "installed"; else bad "install it: $(joberr "$(echo "$R" | jq -r .job)")"; fi
echo '<h1>hello from my own app</h1>' > /srv/own/apps/$MINE/html/index.html
check "its site serves its folder" "site mine.own.test | grep -q 'hello from my own app'"
check "its own ports were dropped: only 127.0.0.1, nothing on 18080 or 18443" "! ss -tln | grep -Eq ':(18080|18443) ' && docker ps --filter label=com.docker.compose.project=own-$MINE --format '{{.Ports}}' | grep -Eq '^127\.0\.0\.1:2[0-9]{4}->80/tcp$'"
check "its container name was left to Project OWN" "! docker ps --format '{{.Names}}' | grep -qx mine"
check "a \$ in a value stays a \$" "docker exec \$(docker ps -q --filter label=com.docker.compose.project=own-$MINE) printenv NOTE | grep -qx 'costs \$5'"
check "the panel lists it by its name" "c $P/api/apps | jq -e --arg id $MINE '.installed[] | select(.id==\$id) | .title == \"My page\" and .status.running' >/dev/null"

echo "-- compose files that ask for too much"
refuse(){ # name, compose (escaped), what the error must mention
  local R JB E
  R=$(post POST /api/apps "{\"name\":\"custom\",\"domain\":\"bad-$1.own.test\",\"custom\":{\"title\":\"Bad\",\"compose\":\"$2\",\"service\":\"web\",\"port\":80}}")
  JB=$(echo "$R" | jq -r .job)
  if job "$JB"; then bad "$1 was installed"; return; fi
  E=$(joberr "$JB")
  if echo "$E" | grep -qi "$3"; then ok "$1 is refused ($E)"; else bad "$1: unexpected error: $E"; fi
}
refuse privileged 'services:\n  web:\n    image: nginx:1.27-alpine\n    privileged: true\n' privileged
refuse root-folder 'services:\n  web:\n    image: nginx:1.27-alpine\n    volumes: [\"/:/host\"]\n' 'only folders inside'
refuse docker-socket 'services:\n  web:\n    image: nginx:1.27-alpine\n    volumes: [\"/var/run/docker.sock:/var/run/docker.sock\"]\n' 'only folders inside'
refuse host-network 'services:\n  web:\n    image: nginx:1.27-alpine\n    network_mode: host\n' 'network_mode'
refuse capabilities 'services:\n  web:\n    image: nginx:1.27-alpine\n    cap_add: [SYS_ADMIN]\n' 'cap_add'
check "nothing of them is left: no site, no app, no container" "! ls /srv/own/sites | grep -q '^bad-' && [ \"\$(jq '[.apps[] | select(.custom.title==\"Bad\")] | length' /var/lib/own/state.json)\" = 0 ] && [ \"\$(docker ps -a --filter label=com.docker.compose.project --format '{{.Names}}' | grep -vE 'own-($IT|$MINE)' | wc -l)\" = 0 ]"

echo "-- removing"
for id in $IT $MINE; do RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$id?deleteData=1" | jq -r .job); job "$RJ"; done
check "both are gone" "[ ! -e /srv/own/apps/$IT ] && [ ! -e /srv/own/apps/$MINE ] && ! docker ps -a --format '{{.Names}}' | grep -Eq 'own-($IT|$MINE)'"
echo "== $pass passed, $fail failed"
