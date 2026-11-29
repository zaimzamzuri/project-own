#!/bin/bash
# Tests real certificate issuance against Pebble, Let's Encrypt's test ACME server.
set -u
export HOME=/root GOPATH=/root/go GOFLAGS=-buildvcs=false
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }

command -v pebble >/dev/null || GOBIN=/usr/local/bin go install github.com/letsencrypt/pebble/v2/cmd/pebble@latest 2>&1 | tail -2
PDIR=$(ls -d /root/go/pkg/mod/github.com/letsencrypt/pebble/v2@*/ | tail -1)
cat > /tmp/pebble.json <<EOF
{"pebble": {"listenAddress": "127.0.0.1:14000", "managementListenAddress": "127.0.0.1:15000",
  "certificate": "${PDIR}test/certs/localhost/cert.pem", "privateKey": "${PDIR}test/certs/localhost/key.pem",
  "httpPort": 80, "tlsPort": 443, "ocspResponderURL": "", "externalAccountBindingRequired": false}}
EOF
grep -q "blog.example.test" /etc/hosts || echo "127.0.0.1 blog.example.test www.blog.example.test" >> /etc/hosts
pkill -x pebble 2>/dev/null; sleep 0.5
PEBBLE_VA_NOSLEEP=1 PEBBLE_WFE_NONCEREJECT=0 nohup pebble -config /tmp/pebble.json >/tmp/pebble.log 2>&1 &
sleep 2
check "pebble is up" "curl -fsS --cacert ${PDIR}test/certs/pebble.minica.pem https://localhost:14000/dir | grep -q newOrder"

SITE=$(jq -c '.sites[] | select(.domain=="blog.example.test") | {id, domain, aliases, kind, phpVersion, sysUser}' /var/lib/own/state.json)
echo "     site: $SITE"
check "temporary certificate before" "echo | openssl s_client -connect 127.0.0.1:443 -servername blog.example.test 2>/dev/null | grep -q 'Project OWN (temporary certificate)'"
OWN_ACME_DIRECTORY=https://localhost:14000/dir OWN_ACME_CA=${PDIR}test/certs/pebble.minica.pem \
  own helper-run ssl.issue "{\"site\":$SITE,\"domains\":[\"blog.example.test\",\"www.blog.example.test\"],\"email\":\"test@example.test\"}" >/tmp/o 2>&1 \
  && ok "certificate issued" || { bad "certificate issued"; cat /tmp/o; tail -20 /tmp/pebble.log; }
grep -v '^    ' /tmp/o | sed 's/^/     | /'
curl -fsS --cacert ${PDIR}test/certs/pebble.minica.pem https://localhost:15000/roots/0 > /tmp/pebble-root.pem
check "site serves the new certificate, valid for its name" "curl -fsS --cacert /tmp/pebble-root.pem --resolve blog.example.test:443:127.0.0.1 https://blog.example.test/ | grep -q ready"
check "www name is on it too" "curl -fsS --cacert /tmp/pebble-root.pem --resolve www.blog.example.test:443:127.0.0.1 https://www.blog.example.test/ | grep -q ready"
check "challenge file cleaned up" "[ -z \"\$(ls -A /var/lib/own/acme/blog.example.test)\" ]"
check "key readable only by root and the web server" "[ \$(stat -c %a /etc/own/ssl/blog.example.test/key.pem) = 640 ]"
OWN_ACME_DIRECTORY=https://localhost:14000/dir OWN_ACME_CA=${PDIR}test/certs/pebble.minica.pem \
  own helper-run ssl.issue "{\"site\":$SITE,\"domains\":[\"evil.example.test\"]}" >/tmp/o 2>&1 && bad "foreign name accepted" || ok "name not belonging to the site refused"
pkill -x pebble
echo "== $pass passed, $fail failed"
