#!/bin/bash
# Deploying from Git: a public repository over HTTPS (this project's own
# website folder), builds as the site's user, files kept between deploys,
# rollback, a failing build, signed webhooks, and a private repository over
# SSH with the site's deploy key. Run after e2e.sh on the same server; it
# needs internet access (it clones from GitHub).
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-dep; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 600); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -2 | sed 's/^/     | /'
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
web(){ curl -fsS -H 'Host: blog.example.test' "http://127.0.0.1$1"; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
# A two-factor code works only once, so if the previous test just used it, wait for the next.
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
SID=$(c $P/api/sites | jq -r '.[] | select(.domain=="blog.example.test") | .id')
ROOT=/srv/own/sites/blog.example.test

echo "-- a public repository over HTTPS"
SET='{"repo":"https://github.com/zaimzamzuri/project-own.git","branch":"main","webDir":"site","build":"id -un > site/whoami.txt\ndate +%s%N > site/build.txt","shared":[".env"],"auto":true}'
D=$(post PUT "/api/sites/$SID/deploy" "$SET")
check "connected" "echo '$D' | jq -e '.connected and .webDir==\"site\"' >/dev/null"
HOOK=$(echo "$D" | jq -r .webhookSecret)
check "a deploy key was made" "echo '$D' | jq -e '.publicKey | startswith(\"ssh-ed25519 \")' >/dev/null"
if job "$(post POST "/api/sites/$SID/deploy" '{}' | jq -r .job)"; then ok "first deploy"; else bad "first deploy"; fi
check "the site serves the repository's website folder" "web / | grep -q 'Own your whole stack'"
check "the build ran as the site's own user" "[ \"\$(web /whoami.txt)\" = 'own_$SID' ]"
check "public is now a link to the release" "[ -L $ROOT/public ] && readlink $ROOT/public | grep -q '^releases/'"
check "the old files were kept as a release" "[ -d $ROOT/releases/before-git ]"
check "no .git history in the release (it would leak the code)" "! ls -d $ROOT/releases/*/.git 2>/dev/null | grep -q ."
check ".env is shared between releases" "[ -L \"\$(readlink -f $ROOT/public)/../.env\" ] && [ -f $ROOT/shared/.env ]"
echo "APP_KEY=kept" > $ROOT/shared/.env
B1=$(web /build.txt)
sleep 1
if job "$(post POST "/api/sites/$SID/deploy" '{}' | jq -r .job)"; then ok "second deploy"; else bad "second deploy"; fi
B2=$(web /build.txt)
check "the second deploy is live" "[ -n \"$B2\" ] && [ \"$B2\" != \"$B1\" ]"
check ".env survived the deploy" "grep -q APP_KEY=kept \"\$(readlink -f $ROOT/public)/../.env\""
R=$(c "$P/api/sites/$SID/deploy")
FIRST=$(echo "$R" | jq -r '.releases.list | map(select(. != "before-git")) | last')
post POST "/api/sites/$SID/deploy/rollback" "{\"release\":\"$FIRST\"}" >/dev/null
check "rolled back to the first deploy" "[ \"\$(web /build.txt)\" = \"$B1\" ]"
check "the history lists both deploys" "c $P/api/sites/$SID/deploy | jq -e '[.history[] | select(.ok)] | length >= 2' >/dev/null"

echo "-- a failing build"
post PUT "/api/sites/$SID/deploy" "$(echo "$SET" | jq -c '.build = "echo about to fail\nexit 3"')" >/dev/null
LIVE=$(readlink $ROOT/public)
if job "$(post POST "/api/sites/$SID/deploy" '{}' | jq -r .job)"; then bad "a failing build was reported as a success"; else ok "the failing build was reported"; fi
check "the site wasn't changed" "[ \"\$(readlink $ROOT/public)\" = \"$LIVE\" ] && [ \"\$(web /build.txt)\" = \"$B1\" ]"
post PUT "/api/sites/$SID/deploy" "$SET" >/dev/null

echo "-- webhooks"
BODY='{"ref":"refs/heads/main"}'
SIG="sha256=$(printf '%s' "$BODY" | openssl dgst -sha256 -hmac "$HOOK" -r | cut -d' ' -f1)"
code=$(curl -sk -o /dev/null -w '%{http_code}' -X POST -H "X-Hub-Signature-256: sha256=0000" -H 'Content-Type: application/json' "$P/api/hooks/deploy/$SID" -d "$BODY")
check "a forged webhook is refused" "[ $code = 403 ]"
HJ=$(curl -sk -X POST -H "X-Hub-Signature-256: $SIG" -H 'X-GitHub-Event: push' -H 'Content-Type: application/json' "$P/api/hooks/deploy/$SID" -d "$BODY" | jq -r .job)
check "a signed push starts a deploy" "[ -n \"$HJ\" ] && [ \"$HJ\" != null ]"
for _ in $(seq 1 120); do c "$P/api/sites/$SID/deploy" | jq -e '.history[0].by == "push" and .history[0].finished != null' >/dev/null && break; sleep 1; done
check "the push deploy finished" "c $P/api/sites/$SID/deploy | jq -e '.history[0].by == \"push\" and .history[0].ok' >/dev/null"
check "the forged webhook is in the activity log" "grep -q '\"action\":\"deploy.hook\"' /var/lib/own/audit.log"

if command -v sshd >/dev/null; then
  echo "-- a private repository over SSH, with the deploy key"
  id gitsrv >/dev/null 2>&1 || useradd -m -s /usr/bin/git-shell gitsrv 2>/dev/null || useradd -m gitsrv
  rm -rf /srv/own-test-repo.git /tmp/own-test-src
  git init -q --bare -b main /srv/own-test-repo.git
  git init -q -b main /tmp/own-test-src && mkdir -p /tmp/own-test-src/public
  echo "from a private repo" > /tmp/own-test-src/public/index.html
  git -C /tmp/own-test-src -c user.name=t -c user.email=t@t add -A && git -C /tmp/own-test-src -c user.name=t -c user.email=t@t commit -q -m "private"
  git -C /tmp/own-test-src push -q /srv/own-test-repo.git main
  chown -R gitsrv: /srv/own-test-repo.git
  install -d -m 700 -o gitsrv -g gitsrv /home/gitsrv/.ssh
  c "$P/api/sites/$SID/deploy" | jq -r .publicKey > /home/gitsrv/.ssh/authorized_keys
  chown gitsrv: /home/gitsrv/.ssh/authorized_keys; chmod 600 /home/gitsrv/.ssh/authorized_keys
  post PUT "/api/sites/$SID/deploy" '{"repo":"gitsrv@127.0.0.1:/srv/own-test-repo.git","branch":"main","webDir":"public","build":"","shared":[],"auto":false}' >/dev/null
  if job "$(post POST "/api/sites/$SID/deploy" '{}' | jq -r .job)"; then ok "deployed a private repository with the deploy key"; else bad "private deploy"; fi
  check "it's live" "web / | grep -q 'from a private repo'"
  : > /home/gitsrv/.ssh/authorized_keys
  if job "$(post POST "/api/sites/$SID/deploy" '{}' | jq -r .job)"; then bad "deployed without the key"; else ok "without the key on the repository, the deploy is refused"; fi
fi

post DELETE "/api/sites/$SID/deploy" '' >/dev/null
check "disconnected; the site keeps serving" "c $P/api/sites/$SID/deploy | jq -e '.connected == false' >/dev/null && web / >/dev/null"
echo "== $pass passed, $fail failed"
