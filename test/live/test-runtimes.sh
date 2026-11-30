#!/bin/bash
# Node.js and Python apps run by Project OWN. Each is deployed from Git (a
# local account the site's deploy key can read), runs as the site's own
# user behind its site, gets settings as environment variables, comes back
# after a crash, survives a broken deploy by going back to the release that
# worked, and is cleaned up when its site is deleted. The apps use only the
# standard library, so nothing is downloaded from npm or PyPI. Run after e2e.sh.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-runtimes; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 1200); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -2 | sed 's/^/     | /'
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
via(){ curl -s --max-time 5 -H "Host: $1" "http://127.0.0.1$2"; }
code(){ curl -s -o /dev/null --max-time 5 -w '%{http_code}' -H "Host: $1" "http://127.0.0.1$2"; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

# A Git account that serves the test repositories over SSH.
command -v git >/dev/null || DEBIAN_FRONTEND=noninteractive apt-get install -y -q git >/dev/null 2>&1
if ! command -v sshd >/dev/null && [ ! -x /usr/sbin/sshd ]; then
  DEBIAN_FRONTEND=noninteractive apt-get install -y -q openssh-server >/dev/null 2>&1
fi
systemctl start ssh.socket 2>/dev/null || systemctl start ssh 2>/dev/null || systemctl start sshd 2>/dev/null
id gitsrv >/dev/null 2>&1 || useradd -m -s /usr/bin/git-shell gitsrv 2>/dev/null || useradd -m gitsrv
install -d -m 700 -o gitsrv -g gitsrv /home/gitsrv/.ssh
: > /home/gitsrv/.ssh/authorized_keys; chown gitsrv: /home/gitsrv/.ssh/authorized_keys; chmod 600 /home/gitsrv/.ssh/authorized_keys
repo(){ # repo NAME: an empty bare repository and a work tree for it
  rm -rf "/srv/own-test-$1.git" "/tmp/own-test-$1"
  git init -q --bare -b main "/srv/own-test-$1.git"; git init -q -b main "/tmp/own-test-$1"
  git -C "/tmp/own-test-$1" config user.email t@example.test; git -C "/tmp/own-test-$1" config user.name test
}
push(){ # git won't push (as root) into a repository another user owns, so hand it back for the push
  git -C "/tmp/own-test-$1" add -A; git -C "/tmp/own-test-$1" commit -qm "$2"
  chown -R root: "/srv/own-test-$1.git"
  git -C "/tmp/own-test-$1" push -q "/srv/own-test-$1.git" main
  chown -R gitsrv: "/srv/own-test-$1.git"
}
connect(){ # connect SITE NAME BUILD: point the site at the repository and trust its deploy key
  local d
  d=$(post PUT "/api/sites/$1/deploy" "{\"repo\":\"gitsrv@127.0.0.1:/srv/own-test-$2.git\",\"branch\":\"main\",\"webDir\":\"\",\"build\":\"$3\",\"shared\":[],\"auto\":false}")
  echo "$d" | jq -r .publicKey >> /home/gitsrv/.ssh/authorized_keys
}
deploy(){ job "$(post POST "/api/sites/$1/deploy" '{}' | jq -r .job)"; }

echo "-- a Node.js app"
R=$(post POST /api/sites '{"domain":"node.example.test","kind":"node","start":"npm start"}')
NODE=$(echo "$R" | jq -r .siteId)
if job "$(echo "$R" | jq -r .job)"; then ok "site added (Node.js installed with it)"; else bad "add the Node.js site"; fi
check "Node.js 22 from NodeSource's pinned repository" "node --version | grep -q '^v22\.' && [ -s /etc/apt/keyrings/own-nodesource.gpg ]"
check "its service is ready but waits for code" "[ -f /etc/systemd/system/own-app-$NODE.service ] && ! systemctl is-active -q own-app-$NODE"
repo node
cat > /tmp/own-test-node/server.js <<'JS'
const http = require('http');
const os = require('os');
http.createServer((req, res) => {
  res.end(`hello from node ${process.versions.node.split('.')[0]} as ${os.userInfo().username} greeting=${process.env.GREETING || ''}`);
}).listen(process.env.PORT, '127.0.0.1');
JS
echo '{"name":"own-test","version":"1.0.0","private":true,"scripts":{"start":"node server.js"}}' > /tmp/own-test-node/package.json
push node "first"
connect "$NODE" node "npm install --no-audit --no-fund"
if deploy "$NODE"; then ok "deployed from Git, with npm install as the build"; else bad "deploy the Node.js app"; fi
check "it answers through its site, as the site's own user" "via node.example.test / | grep -q \"hello from node 22 as own_$NODE\""
check "it listens only inside the server" "PORT=\$(jq -r --arg id $NODE '.sites[] | select(.id==\$id) | .proxyPort' /var/lib/own/state.json); ss -Hltn | grep -q \"127.0.0.1:\$PORT \" && ! ss -Hltn | grep -Eq \"(0.0.0.0|\\*|\\[::\\]):\$PORT \""
check "the panel says it's running" "c $P/api/sites/$NODE/app | jq -e '.state.state == \"active\"' >/dev/null"
check "it can't write outside its site (ProtectSystem=strict, no capabilities)" \
  "systemctl show own-app-$NODE -p ProtectSystem -p NoNewPrivileges -p CapabilityBoundingSet | grep -q 'ProtectSystem=strict' && systemctl show own-app-$NODE -p NoNewPrivileges | grep -q yes"

echo "-- settings"
if job "$(post PUT "/api/sites/$NODE/app/env" '{"env":{"GREETING":"hi-there","API_TOKEN":"tok-secret-77"}}' | jq -r .job)"; then ok "settings saved, app restarted"; else bad "save settings"; fi
check "the app reads them" "via node.example.test / | grep -q 'greeting=hi-there'"
check "they're in a root-only file" "[ \"\$(stat -c '%a %U' /etc/own/app-env/$NODE.env)\" = '600 root' ]"
check "values stay out of the panel's state and log" "! grep -q tok-secret-77 /var/lib/own/state.json /var/lib/own/audit.log"
PJ=$(post PUT "/api/sites/$NODE/app/env" '{"env":{"PORT":"80","GREETING":"hi-there"}}' | jq -r .job)
if ! job "$PJ" >/dev/null; then ok "PORT can't be set by hand"; else bad "PORT was accepted"; fi
check "and the working settings were kept" "via node.example.test / | grep -q 'greeting=hi-there'"

echo "-- when things go wrong"
pkill -KILL -u "own_$NODE" node
sleep 6
check "a crashed app comes back by itself" "via node.example.test / | grep -q 'hello from node'"
echo 'this is not javascript (' > /tmp/own-test-node/server.js
push node "broken"
if ! deploy "$NODE"; then ok "a deploy whose app won't start is reported"; else bad "the broken deploy wasn't caught"; fi
check "and the site went back to the release that worked" "via node.example.test / | grep -q 'hello from node'"
if job "$(post POST "/api/sites/$NODE/app/stop" '{}' | jq -r .job)"; then ok "stopped"; else bad "stop"; fi
STOPPED=$(code node.example.test /)
check "while stopped, the site says it's unavailable (got $STOPPED)" "[ $STOPPED = 502 ] || [ $STOPPED = 503 ]"
if job "$(post POST "/api/sites/$NODE/app/restart" '{}' | jq -r .job)"; then ok "started again"; else bad "restart"; fi
check "and answers" "via node.example.test / | grep -q 'hello from node'"
check "its log is in the panel" "c $P/api/sites/$NODE/app/logs | jq -e '.logs | length > 0' >/dev/null"

echo "-- a Python app"
R=$(post POST /api/sites '{"domain":"py.example.test","kind":"python","start":"python app.py"}')
PY=$(echo "$R" | jq -r .siteId)
if job "$(echo "$R" | jq -r .job)"; then ok "site added (Python installed with it)"; else bad "add the Python site"; fi
check "it has its own environment (venv), owned by the site" "[ -x /srv/own/sites/py.example.test/venv/bin/python ] && [ \"\$(stat -c %U /srv/own/sites/py.example.test/venv)\" = own_$PY ]"
repo py
cat > /tmp/own-test-py/app.py <<'PYAPP'
import os, sys, http.server
class Hello(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = f"hello from python {sys.version_info[0]} prefix={sys.prefix} greeting={os.environ.get('GREETING', '')}".encode()
        self.send_response(200); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
http.server.HTTPServer(("127.0.0.1", int(os.environ["PORT"])), Hello).serve_forever()
PYAPP
echo "# nothing to install" > /tmp/own-test-py/requirements.txt
push py "first"
connect "$PY" py "pip install -r requirements.txt"
if deploy "$PY"; then ok "deployed, with pip installing into the site's environment"; else bad "deploy the Python app"; fi
check "it answers through its site, from its own environment" "via py.example.test / | grep -q 'hello from python 3 prefix=/srv/own/sites/py.example.test/venv'"
check "the two apps have different ports" "[ \"\$(jq -r '[.sites[] | select((.kind==\"node\" or .kind==\"python\") and .deletedAt == null) | .proxyPort] | unique | length' /var/lib/own/state.json)\" = 2 ]"
check "Doctor sees both running" "! c $P/api/doctor | jq -e '.[] | select(.id==\"site-apps-down\")' >/dev/null"

echo "-- memory (RSS, MB):"
ps -eo rss=,comm= | awk '$2 ~ /^(node|python)/ {m[$2]+=$1} END {for (k in m) printf "     %-12s %d\n", k, m[k]/1024}'
echo "-- deleting"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$NODE" >/dev/null
check "the app stops with its site" "! systemctl is-active -q own-app-$NODE && [ ! -e /etc/systemd/system/own-app-$NODE.service ] && [ ! -e /etc/own/app-env/$NODE.env ]"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$PY" >/dev/null
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$PY" >/dev/null
check "and a deleted app's site can be removed for good straight away" "! id own_$PY >/dev/null 2>&1 && [ ! -e /etc/systemd/system/own-app-$PY.service ]"
echo "== $pass passed, $fail failed"
