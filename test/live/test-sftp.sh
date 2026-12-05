#!/bin/bash
# SFTP for site files: turning it on from the panel, signing in with a key
# and a password, uploading a file the site then serves, and the limits
# (no shell, no tunnels, no other sites). Run after e2e.sh on the same server.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-sftp; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
if ! command -v sshd >/dev/null; then
  echo "This machine has no SSH server (openssh-server), so SFTP can't be tested here; skipped."
  echo "== 0 passed, 0 failed"
  exit 0
fi
command -v sshpass >/dev/null || DEBIAN_FRONTEND=noninteractive apt-get install -y -q sshpass openssh-client >/dev/null 2>&1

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
U="own_$SID"

post DELETE "/api/sites/$SID/sftp" '' >/dev/null # start from "off", on a server tested before
ON=$(post POST "/api/sites/$SID/sftp" '{}')
SPW=$(echo "$ON" | jq -r .password)
PORT=$(echo "$ON" | jq -r .port)
check "SFTP turned on, with a one-time password" "[ \${#SPW} -ge 20 ] && echo '$ON' | jq -e '.enabled' >/dev/null"
check "sshd accepted the settings" "sshd -t"
check "the password isn't in the activity log" "! grep -qF -- '$SPW' /var/lib/own/audit.log"

rm -f /tmp/sftp-key /tmp/sftp-key.pub; ssh-keygen -q -t ed25519 -N '' -C test@laptop -f /tmp/sftp-key
post POST "/api/sites/$SID/sftp" "{\"key\":\"$(cat /tmp/sftp-key.pub)\"}" >/dev/null
O="-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=10 -P $PORT"
echo "hello over sftp" > /tmp/sftp-upload.txt
printf 'cd public\nput /tmp/sftp-upload.txt up.txt\nls\n' > /tmp/sftp-batch
check "sign in with the key and upload a file" "sftp $O -i /tmp/sftp-key -b /tmp/sftp-batch $U@127.0.0.1 >/tmp/sftp-out 2>&1"
check "the site serves the uploaded file" "curl -fsS -H 'Host: blog.example.test' http://127.0.0.1/up.txt | grep -q 'hello over sftp'"
check "the file belongs to the site's user, readable by the web server" "[ \"\$(stat -c '%U %a' /srv/own/sites/blog.example.test/public/up.txt)\" = '$U 640' ]"
printf 'ls\n' > /tmp/sftp-batch2
check "sign in with the password" "sshpass -p '$SPW' sftp $O -o PubkeyAuthentication=no -o BatchMode=no -b /tmp/sftp-batch2 $U@127.0.0.1 >/dev/null 2>&1"
check "a wrong password is refused" "! sshpass -p 'wrong-password-here' sftp $O -o PubkeyAuthentication=no -o BatchMode=no -b /tmp/sftp-batch2 $U@127.0.0.1 >/dev/null 2>&1"
check "no shell: commands don't run" "! ssh ${O/-P/-p} -i /tmp/sftp-key $U@127.0.0.1 'id' 2>/dev/null | grep -q uid="
check "no tunnels" "! timeout 8 ssh ${O/-P/-p} -i /tmp/sftp-key -N -L 15999:127.0.0.1:3306 -o ExitOnForwardFailure=yes $U@127.0.0.1 2>/dev/null"
OTHER=""
for d in /srv/own/sites/*/; do case "$d" in *blog.example.test/) ;; *) OTHER=$d; break ;; esac; done
if [ -n "$OTHER" ]; then
  printf 'ls %spublic\n' "$OTHER" > /tmp/sftp-batch3
  check "another site's files stay closed" "! sftp $O -i /tmp/sftp-key -b /tmp/sftp-batch3 $U@127.0.0.1 >/dev/null 2>&1"
fi
NEW=$(post POST "/api/sites/$SID/sftp" '{"newPassword":true}' | jq -r .password)
check "a new password replaces the old" "[ \"$NEW\" != '$SPW' ] && ! sshpass -p '$SPW' sftp $O -o PubkeyAuthentication=no -o BatchMode=no -b /tmp/sftp-batch2 $U@127.0.0.1 >/dev/null 2>&1 && sshpass -p '$NEW' sftp $O -o PubkeyAuthentication=no -o BatchMode=no -b /tmp/sftp-batch2 $U@127.0.0.1 >/dev/null 2>&1"
post DELETE "/api/sites/$SID/sftp" '' >/dev/null
check "after turning it off, the key no longer works" "! sftp $O -i /tmp/sftp-key -b /tmp/sftp-batch2 $U@127.0.0.1 >/dev/null 2>&1"
check "nor the password" "! sshpass -p '$NEW' sftp $O -o PubkeyAuthentication=no -o BatchMode=no -b /tmp/sftp-batch2 $U@127.0.0.1 >/dev/null 2>&1"
check "your own SSH sign-in still works (sshd healthy)" "systemctl is-active --quiet ssh || systemctl is-active --quiet sshd || systemctl is-active --quiet ssh.socket"
rm -f /srv/own/sites/blog.example.test/public/up.txt
echo "== $pass passed, $fail failed"
