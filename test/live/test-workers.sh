#!/bin/bash
# Runtime versions per site, and workers (apps with no website, such as
# Discord bots): a Bun worker that runs and keeps running with no site in
# the web server; a Node.js 22 site that answers with its version, then
# switches to Node.js 24; a Python 3.13 site. Each runtime is an official
# build, downloaded once, checked, and only root can change it. Run after
# e2e.sh. Internet access.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-workers; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 900); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
site(){ curl -sk --max-time 5 --resolve "$1:443:127.0.0.1" "https://$1/"; }
put_code(){ # site domain, file name, contents: as the site's own user would upload it
  local root=/srv/own/sites/$1/public owner
  owner=$(stat -c %U /srv/own/sites/$1)
  printf '%s\n' "$3" > "$root/$2"; chown "$owner:$owner" "$root/$2"
}
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
check "seven kinds of app to choose from" "[ \"\$(c $P/api/runtimes | jq '.kinds | length')\" = 7 ]"

echo "-- a Bun worker (no website)"
R=$(post POST /api/sites '{"domain":"pingbot","kind":"bun","worker":true,"start":"bun bot.ts"}')
BOT=$(echo "$R" | jq -r .siteId)
if job "$(echo "$R" | jq -r .job)"; then ok "made the worker pingbot"; else bad "make the worker"; fi
put_code pingbot.worker bot.ts 'const f = Bun.file("../beat"); setInterval(async () => { await Bun.write("../beat", `${Bun.version} ${Date.now()}\n`) }, 1000);'
RJ=$(post POST /api/sites/$BOT/app/restart '{}' | jq -r .job); job "$RJ" >/dev/null
sleep 4
check "it runs on Bun, as the site's own user" "grep -Eq '^1\.[0-9]+\.[0-9]+ [0-9]+' /srv/own/sites/pingbot.worker/beat && [ \"\$(stat -c %U /srv/own/sites/pingbot.worker/beat)\" = \"\$(stat -c %U /srv/own/sites/pingbot.worker)\" ]"
B1=$(cut -d' ' -f2 /srv/own/sites/pingbot.worker/beat); sleep 3; B2=$(cut -d' ' -f2 /srv/own/sites/pingbot.worker/beat)
check "and keeps running" "[ \"$B2\" -gt \"$B1\" ]"
check "with no website in the web server" "! grep -rq pingbot /usr/local/lsws/conf/httpd_config.conf && [ ! -e /usr/local/lsws/conf/vhosts/$BOT ]"
check "Bun is an official build, checked, that only root can change" "grep -q '^1\.' /opt/own/runtimes/bun-1/.own-build && [ \"\$(stat -c %U /opt/own/runtimes/bun-1/bun)\" = root ] && ! su -s /bin/sh -c 'touch /opt/own/runtimes/bun-1/x' nobody 2>/dev/null"
pkill -f 'bun bot.ts'; sleep 6
check "it comes back if it stops" "pgrep -f 'bun bot.ts' >/dev/null"
check "Doctor doesn't ask for its DNS or a certificate" "! c $P/api/doctor | jq -r '.[].title' | grep -qi pingbot"

echo "-- Node.js 22, then 24"
R=$(post POST /api/sites '{"domain":"nodever.own.test","kind":"node","runtime":"node@22","start":"node server.js"}')
NODE=$(echo "$R" | jq -r .siteId)
if job "$(echo "$R" | jq -r .job)"; then ok "made a Node.js 22 site"; else bad "make the Node.js site"; fi
put_code nodever.own.test server.js 'require("http").createServer((q, s) => s.end("node " + process.version)).listen(process.env.PORT, "127.0.0.1")'
RJ=$(post POST /api/sites/$NODE/app/restart '{}' | jq -r .job); job "$RJ" >/dev/null; sleep 2
check "it answers on Node.js 22 ($(site nodever.own.test))" "site nodever.own.test | grep -q '^node v22\.'"
RJ=$(post PUT /api/sites/$NODE/app '{"start":"node server.js","runtime":"node@24"}' | jq -r .job); job "$RJ" >/dev/null; sleep 2
check "switched to Node.js 24 ($(site nodever.own.test))" "site nodever.own.test | grep -q '^node v24\.'"

echo "-- Python 3.13"
R=$(post POST /api/sites '{"domain":"pyver.own.test","kind":"python","runtime":"python@3.13","start":"python app.py"}')
PY=$(echo "$R" | jq -r .siteId)
if job "$(echo "$R" | jq -r .job)"; then ok "made a Python 3.13 site"; else bad "make the Python site"; fi
put_code pyver.own.test app.py 'import http.server, os, sys
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.end_headers(); self.wfile.write(("python " + sys.version.split()[0] + " " + sys.prefix).encode())
http.server.HTTPServer(("127.0.0.1", int(os.environ["PORT"])), H).serve_forever()'
RJ=$(post POST /api/sites/$PY/app/restart '{}' | jq -r .job); job "$RJ" >/dev/null; sleep 2
check "it answers on Python 3.13, in its own environment ($(site pyver.own.test))" "site pyver.own.test | grep -Eq '^python 3\.13\.[0-9]+ /srv/own/sites/pyver.own.test/venv'"

echo "-- removing"
for id in $BOT $NODE $PY; do RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$id" | jq -r .job); job "$RJ" >/dev/null; done
sleep 2
check "the apps stopped with their sites" "! pgrep -f 'bun bot.ts' >/dev/null && ! systemctl list-units --all | grep -q \"own-app-$BOT\""
echo "== $pass passed, $fail failed"
