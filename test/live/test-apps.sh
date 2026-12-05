#!/bin/bash
# The app catalogue: Docker from its pinned repository, two small apps
# (Uptime Kuma and Vaultwarden) behind their own sites, that apps only listen
# inside the server, WebSockets through the proxy, updating in place, and
# removing apps with and without their data. Run after e2e.sh. Set
# OWN_TEST_APPS to also install others (for example "code-server n8n forgejo")
# as a smoke test.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-apps; rm -f $J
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
via(){ curl -s -o /dev/null -w '%{http_code}' -H "Host: $1" "http://127.0.0.1$2"; }
# appmem ID: the memory an app's containers use now, in MB.
appmem(){
  docker stats --no-stream --format '{{.Name}} {{.MemUsage}}' | awk -v p="own-$1-" '
    index($1, p) == 1 { v = $2; u = v; gsub(/[0-9.]/, "", u); gsub(/[A-Za-z]/, "", v)
      if (u == "GiB") v *= 1024; else if (u == "KiB" || u == "kB") v /= 1024; s += v }
    END { printf "%d", s }'
}

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
# A two-factor code works only once, so if the previous test just used it, wait for the next.
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
check "the catalogue lists the apps" "c $P/api/apps | jq -e '.catalog | length >= 10' >/dev/null"

echo "-- Uptime Kuma (also installs Docker)"
R=$(post POST /api/apps '{"name":"uptime-kuma","domain":"kuma.example.test"}')
if job "$(echo "$R" | jq -r .job)"; then ok "installed Uptime Kuma"; else bad "install Uptime Kuma"; fi
KUMA=$(echo "$R" | jq -r .appId)
check "Docker came from its pinned repository" "grep -q 'download.docker.com' /etc/apt/sources.list.d/own-docker.list && [ -s /etc/apt/keyrings/own-docker.gpg ]"
PORT=$(jq -r --arg id "$KUMA" '.apps[] | select(.id==$id) | .port' /var/lib/own/state.json)
check "it listens only inside the server (127.0.0.1:$PORT)" "ss -Hltn | grep -q '127.0.0.1:$PORT ' && ! ss -Hltn | grep -Eq '(0.0.0.0|\\*|\\[::\\]):$PORT '"
check "its site forwards to it" "[ \"\$(via kuma.example.test /)\" -lt 500 ] && [ \"\$(via kuma.example.test /)\" != 000 ]"
check "the page is Uptime Kuma's" "curl -sL -H 'Host: kuma.example.test' http://127.0.0.1/ | grep -qi 'uptime kuma'"
WS=$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 -H 'Host: kuma.example.test' -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
  -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' 'http://127.0.0.1/socket.io/?EIO=4&transport=websocket')
check "WebSockets pass through the proxy (got $WS)" "[ \"$WS\" = 101 ]"
check "the Apps page shows it running" "c $P/api/apps | jq -e --arg id $KUMA '.installed[] | select(.id==\$id) | .status.running' >/dev/null"
check "its site can't be deleted on its own" "[ \"\$(c -o /dev/null -w '%{http_code}' -X DELETE -H \"X-CSRF-Token: $CSRF\" $P/api/sites/\$(jq -r --arg id $KUMA '.apps[] | select(.id==\$id) | .siteId' /var/lib/own/state.json))\" = 409 ]"

echo "-- Vaultwarden (with a generated admin token)"
R=$(post POST /api/apps '{"name":"vaultwarden","domain":"vault.example.test"}')
VJ=$(echo "$R" | jq -r .job); VAULT=$(echo "$R" | jq -r .appId)
if job "$VJ"; then ok "installed Vaultwarden"; else bad "install Vaultwarden"; fi
TOKEN=$(c "$P/api/jobs/$VJ" | jq -r '.result.login[0].value')
check "the admin token was shown once" "[ \${#TOKEN} -ge 20 ]"
check "the token is in a root-only file, not the panel's state" "! grep -qF -- '$TOKEN' /var/lib/own/state.json && [ \"\$(stat -c '%a %U' /srv/own/apps/$VAULT/compose.yaml)\" = '600 root' ]"
check "the token isn't in the activity log" "! grep -qF -- '$TOKEN' /var/lib/own/audit.log"
check "Vaultwarden answers through its site" "curl -s -H 'Host: vault.example.test' http://127.0.0.1/alive | grep -q '20'"
check "its passwords are saved apart, for updates (root only)" "[ \"\$(stat -c '%a %U' /srv/own/apps/$VAULT/secrets.json)\" = '600 root' ] && grep -qF -- '$TOKEN' /srv/own/apps/$VAULT/secrets.json"
UJ=$(post POST "/api/apps/$VAULT/update" '{}' | jq -r .job)
if job "$UJ"; then ok "updated Vaultwarden in place"; else bad "update Vaultwarden"; fi
check "the update kept the admin token" "grep -qF -- '$TOKEN' /srv/own/apps/$VAULT/compose.yaml"
check "the previous settings were kept" "[ -s /srv/own/apps/$VAULT/compose.yaml.previous ]"
check "Vaultwarden still answers after the update" "curl -s -H 'Host: vault.example.test' http://127.0.0.1/alive | grep -q '20'"

for extra in ${OWN_TEST_APPS:-}; do
  echo "-- $extra (smoke test)"
  R=$(post POST /api/apps "{\"name\":\"$extra\",\"domain\":\"$extra.example.test\",\"anyway\":true}")
  if job "$(echo "$R" | jq -r .job)"; then ok "$extra installed and answering"; else bad "$extra"; fi
  code=$(via "$extra.example.test" /)
  check "$extra answers through its site (got $code)" "[ \"$code\" != 000 ] && [ \"$code\" -lt 500 ]"
  done_id=$(echo "$R" | jq -r .appId)
  sleep 20; echo "     memory once settled: $(appmem "$done_id") MB"
  RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$done_id?deleteData=1" | jq -r .job); job "$RJ" >/dev/null
done

echo "     memory: Uptime Kuma $(appmem "$KUMA") MB, Vaultwarden $(appmem "$VAULT") MB"
echo "-- removing"
RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$KUMA" | jq -r .job)
if job "$RJ"; then ok "removed Uptime Kuma, keeping its data"; else bad "remove"; fi
check "its data is still there" "[ -d /srv/own/apps/$KUMA/data ]"
check "its site is gone" "[ \"\$(via kuma.example.test /)\" = 404 ] || ! curl -s -H 'Host: kuma.example.test' http://127.0.0.1/ | grep -qi 'uptime kuma'"
check "its containers are gone" "! docker ps -a --format '{{.Names}}' | grep -q own-$KUMA"
RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$VAULT?deleteData=1" | jq -r .job)
if job "$RJ"; then ok "removed Vaultwarden with its data"; else bad "remove with data"; fi
check "nothing of it is left" "[ ! -e /srv/own/apps/$VAULT ]"
check "its images were deleted, freeing the disk" "! docker images --format '{{.Repository}}' | grep -qx 'vaultwarden/server'"
echo "-- memory (RSS, MB):"
ps -eo rss=,comm= | awk '/dockerd|containerd$/ {m[$2]+=$1} END {for (k in m) printf "     %-12s %d\n", k, m[k]/1024}'
echo "== $pass passed, $fail failed"
