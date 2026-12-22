#!/bin/bash
# Runtime versions per site, and workers (apps with no website, such as
# Discord bots): a Bun worker that runs and keeps running with no site in
# the web server; a site on an older Node.js 22, updated to the newest from
# Packages, back on it by itself after one that stops at once and one that
# never answers, then switched to Node.js 24; a Python 3.13 site. Each
# runtime is an official build, downloaded once, checked, and only root can
# change it. Run after e2e.sh. Internet access.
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
# run_job METHOD PATH BODY: starts a job and waits for it. When no job comes
# back (once, on Debian 12 on arm64, the reply was empty), it says what did
# come back and asks again: restarting an app twice does no harm.
run_job(){
  local out code rj
  for _ in 1 2 3 4 5; do
    out=$(c -w '\n%{http_code}' -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"); code=$?
    rj=$(printf '%s\n' "$out" | sed '$d' | jq -r '.job // empty' 2>/dev/null)
    if [ -n "$rj" ]; then job "$rj" >/dev/null; return; fi
    echo "     no job from $1 $2 (curl exit $code, HTTP $(printf '%s\n' "$out" | tail -1)): $(printf '%s\n' "$out" | sed '$d' | head -c 200)"
    sleep 3
  done
  return 1
}
# wait_site DOMAIN PATTERN: up to 30 seconds for the site to answer with PATTERN
wait_site(){
  for _ in $(seq 1 30); do site "$1" | grep -Eq "$2" && return 0; sleep 1; done
  return 1
}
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
check "eight kinds of app to choose from" "[ \"\$(c $P/api/runtimes | jq '.kinds | length')\" = 8 ]"

echo "-- a Bun worker (no website)"
R=$(post POST /api/sites '{"domain":"pingbot","kind":"bun","worker":true,"start":"bun bot.ts"}')
BOT=$(echo "$R" | jq -r .siteId)
if job "$(echo "$R" | jq -r .job)"; then ok "made the worker pingbot"; else bad "make the worker"; fi
put_code pingbot.worker bot.ts 'const f = Bun.file("../beat"); setInterval(async () => { await Bun.write("../beat", `${Bun.version} ${Date.now()}\n`) }, 1000);'
run_job POST /api/sites/$BOT/app/restart '{}'
sleep 4
check "it runs on Bun, as the site's own user" "grep -Eq '^1\.[0-9]+\.[0-9]+ [0-9]+' /srv/own/sites/pingbot.worker/beat && [ \"\$(stat -c %U /srv/own/sites/pingbot.worker/beat)\" = \"\$(stat -c %U /srv/own/sites/pingbot.worker)\" ]"
B1=$(cut -d' ' -f2 /srv/own/sites/pingbot.worker/beat); sleep 3; B2=$(cut -d' ' -f2 /srv/own/sites/pingbot.worker/beat)
check "and keeps running" "[ \"$B2\" -gt \"$B1\" ]"
check "with no website in the web server" "! grep -rq pingbot /usr/local/lsws/conf/httpd_config.conf && [ ! -e /usr/local/lsws/conf/vhosts/$BOT ]"
check "Bun is an official build, checked, that only root can change" "grep -q '^1\.' /opt/own/runtimes/bun-1/.own-build && [ \"\$(stat -c %U /opt/own/runtimes/bun-1/bun)\" = root ] && ! su -s /bin/sh -c 'touch /opt/own/runtimes/bun-1/x' nobody 2>/dev/null"
pkill -f 'bun bot.ts'; sleep 6
check "it comes back if it stops" "pgrep -f 'bun bot.ts' >/dev/null"
check "Doctor doesn't ask for its DNS or a certificate" "! c $P/api/doctor | jq -r '.[].title' | grep -qi pingbot"

echo "-- Node.js 22, updated, then 24"
# the server owner's own app list, which goes over the published one: Node.js 22 from here
mine(){ # VERSION URL SHA256 FORMAT
  jq -n --arg v "$1" --arg u "$2" --arg s "$3" --arg f "$4" --arg a "$(dpkg --print-architecture)" \
    '{runtimes: [{runtime: "node", line: "22", version: $v, arch: $a, url: $u, sha256: $s, format: $f, strip: 1, bin: "bin"}]}' > /etc/own/app-list.json; }
nomine(){ rm -f /etc/own/app-list.json; }
here(){ c "$P/api/runtimes/here" | jq -r ".runtimes[] | select(.runtime==\"node\" and .line==\"22\") | $1"; }
rm -rf /opt/own/runtimes/node-22
case "$(dpkg --print-architecture)" in
  amd64) mine 22.20.0 https://nodejs.org/dist/v22.20.0/node-v22.20.0-linux-x64.tar.xz 00bbd05e306ea68b6e13e17360d0e2f680b493ef95f2fea1c4296ff7437530bc tar.xz ;;
  *) mine 22.20.0 https://nodejs.org/dist/v22.20.0/node-v22.20.0-linux-arm64.tar.xz 06907b9c088ce62305bc1530e5c1ae1510245114645768f7750c349c5b6fe667 tar.xz ;;
esac
R=$(post POST /api/sites '{"domain":"nodever.own.test","kind":"node","runtime":"node@22","start":"node server.js"}')
NODE=$(echo "$R" | jq -r .siteId)
if job "$(echo "$R" | jq -r .job)"; then ok "made a Node.js 22 site"; else bad "make the Node.js site"; fi
put_code nodever.own.test server.js 'require("http").createServer((q, s) => s.end("node " + process.version)).listen(process.env.PORT, "127.0.0.1")'
run_job POST /api/sites/$NODE/app/restart '{}'; wait_site nodever.own.test '^node v22\.'
check "it answers on an older Node.js 22 ($(site nodever.own.test))" "site nodever.own.test | grep -q '^node v22\.20\.0'"
nomine
NEW=$(here .newer)
check "Packages says $NEW is out, for the site that runs on it" "[ -n '$NEW' ] && [ \"\$(here '.sites | join(\" \")')\" = nodever.own.test ]"
if job "$(post POST /api/runtimes/update '{"runtime":"node","line":"22"}' | jq -r .job)"; then ok "updated Node.js 22"; else bad "update Node.js 22"; fi
wait_site nodever.own.test "^node v$NEW\$"
check "the site runs on $NEW now ($(site nodever.own.test)), and there's nothing newer" "[ \"\$(site nodever.own.test)\" = 'node v$NEW' ] && [ \"\$(here .version)\" = '$NEW' ] && [ \"\$(here '.newer // \"\"')\" = '' ]"
# two that say their version but don't run the site: one stops at once, one
# runs and never answers
W=/tmp/own-node22; rm -rf $W; mkdir -p $W
PHPCLI=$(ls /usr/local/lsws/lsphp84/bin/php 2>/dev/null || command -v php8.4)
"$PHPCLI" -S 127.0.0.1:8899 -t $W >/dev/null 2>&1 & WEB=$!; sleep 1
broken(){ # VERSION WHAT-IT-DOES SCRIPT
  mkdir -p $W/$1/bin
  printf '#!/bin/sh\n[ "$1" = --version ] && echo v%s && exit 0\n%s\n' "$1" "$3" > $W/$1/bin/node; chmod 755 $W/$1/bin/node
  tar -czf $W/$1.tar.gz -C $W $1
  mine "$1" http://127.0.0.1:8899/$1.tar.gz "$(sha256sum < $W/$1.tar.gz | cut -d' ' -f1)" tar.gz
  if job "$(post POST /api/runtimes/update '{"runtime":"node","line":"22"}' | jq -r .job)"; then bad "an update to a Node.js that $2 was called done"; else ok "one that $2 is reported"; fi
  nomine
  wait_site nodever.own.test "^node v$NEW\$"
  check "and the site is back on $NEW ($(site nodever.own.test))" "[ \"\$(site nodever.own.test)\" = 'node v$NEW' ] && [ \"\$(here .version)\" = '$NEW' ] && [ ! -e /opt/own/runtimes/node-22.old ] && [ ! -e /opt/own/runtimes/node-22.new ]"
}
broken 22.98.0 "stops at once" 'echo "broken on purpose" >&2; exit 1'
broken 22.99.0 "never answers" 'exec sleep 100000'
kill $WEB; rm -rf $W
run_job PUT /api/sites/$NODE/app '{"start":"node server.js","runtime":"node@24"}'; wait_site nodever.own.test '^node v24\.'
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
run_job POST /api/sites/$PY/app/restart '{}'; wait_site pyver.own.test '^python 3\.13\.'
check "it answers on Python 3.13, in its own environment ($(site pyver.own.test))" "site pyver.own.test | grep -Eq '^python 3\.13\.[0-9]+ /srv/own/sites/pyver.own.test/venv'"

echo "-- removing"
for id in $BOT $NODE $PY; do RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$id" | jq -r .job); job "$RJ" >/dev/null; done
sleep 2
check "the apps stopped with their sites" "! pgrep -f 'bun bot.ts' >/dev/null && ! systemctl list-units --all | grep -q \"own-app-$BOT\""
echo "== $pass passed, $fail failed"
