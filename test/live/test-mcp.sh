#!/bin/bash
# The MCP server, for AI assistants: over HTTPS with API tokens, and through
# `own mcp` on standard input and output (as an assistant runs it over SSH).
# A site's PHP warning must show up in its php log, and its visits in its
# access log. Read-only tokens, and `own mcp` without --allow-changes, can't
# change anything; a change made through MCP is in the activity log as such.
# A site that swaps its logs folder for a link doesn't get to read through it.
# Run after e2e.sh.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-mcp; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 600); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ]
}
via(){ curl -s -o /dev/null -w '%{http_code}' -H "Host: $1" "http://127.0.0.1$2"; }
# rpc TOKEN JSON: one MCP message over HTTPS.
rpc(){ curl -sk -X POST -H 'Content-Type: application/json' -H "Authorization: Bearer $1" "$P/api/mcp" -d "$2"; }
# tool TOKEN NAME ARGS: a tool's text answer (prefixed "ERROR: " when it failed).
tool(){
  rpc "$1" "{\"jsonrpc\":\"2.0\",\"id\":9,\"method\":\"tools/call\",\"params\":{\"name\":\"$2\",\"arguments\":$3}}" |
    jq -r '.result | (if .isError then "ERROR: " else "" end) + .content[0].text'
}
tools(){ rpc "$1" '{"jsonrpc":"2.0","id":2,"method":"tools/list"}' | jq -r '[.result.tools[].name] | join(" ")'; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

D=mcp.example.test
OUT=$(post POST /api/sites "{\"domain\":\"$D\",\"kind\":\"php\"}")
job "$(echo "$OUT" | jq -r .job)" && ok "made $D" || bad "make $D"
SITE=$(echo "$OUT" | jq -r .siteId)
FULL=$(post POST /api/tokens '{"name":"assistant"}' | jq -r .token)
RO=$(post POST /api/tokens '{"name":"looker","readOnly":true}' | jq -r .token)
check "made a token and a read-only one" "[ \${#FULL} -gt 20 ] && [ \${#RO} -gt 20 ]"

echo "-- over HTTPS"
# shellcheck disable=SC2034 # INIT is read inside the check below
INIT=$(rpc "$FULL" '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"live-test","version":"1"}}}')
check "initialize: the version asked for, and who's answering" "echo \"\$INIT\" | jq -e '.result.protocolVersion == \"2025-06-18\" and .result.serverInfo.title == \"Project OWN (Open Web Node)\"' >/dev/null"
check "a notification gets 202 and no answer" "[ \"\$(curl -sk -o /dev/null -w '%{http_code}' -X POST -H \"Authorization: Bearer $FULL\" $P/api/mcp -d '{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}')\" = 202 ]"
check "no token, no answer" "[ \"\$(curl -sk -o /dev/null -w '%{http_code}' -X POST $P/api/mcp -d '{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}')\" = 401 ]"
check "the full token is offered tools that change things" "tools $FULL | grep -qw backup_site"
check "the read-only token isn't" "! tools $RO | grep -qw backup_site && tools $RO | grep -qw site_logs"
check "get_site finds a site by its address" "tool $FULL get_site '{\"site\":\"https://$D/\"}' | grep -q '$SITE'"
check "run_doctor answers" "tool $FULL run_doctor '{}' | jq -e 'type == \"array\" or type == \"object\"' >/dev/null"

echo "-- logs"
MARK="mcp-warning-$RANDOM"
OWNER=$(stat -c %U /srv/own/sites/$D/public)
printf '<?php\ntrigger_error("%s", E_USER_WARNING);\necho "ok";\n' "$MARK" > /srv/own/sites/$D/public/warn.php
chown "$OWNER" /srv/own/sites/$D/public/warn.php
via $D /warn.php >/dev/null
via $D "/visited-$MARK" >/dev/null
sleep 2
check "a PHP warning shows in the site's php log" "tool $RO site_logs '{\"site\":\"$D\",\"log\":\"php\"}' | grep -q '$MARK'"
check "a visit shows in its access log" "tool $RO site_logs '{\"site\":\"$D\",\"log\":\"access\",\"lines\":20}' | grep -q 'visited-$MARK'"
check "the error log can be read" "! tool $RO site_logs '{\"site\":\"$D\",\"log\":\"error\"}' | grep -q '^ERROR'"
check "the panel shows the same logs" "c '$P/api/sites/$SITE/logs?log=access' | jq -r .text | grep -q 'visited-$MARK'"
# the site's user swaps its logs folder for a link to /etc
runuser -u "$OWNER" -- sh -c "cd /srv/own/sites/$D && mv logs logs.mine && ln -s /etc logs" 2>/dev/null ||
  { mv /srv/own/sites/$D/logs /srv/own/sites/$D/logs.mine; ln -s /etc /srv/own/sites/$D/logs; chown -h "$OWNER" /srv/own/sites/$D/logs; }
# shellcheck disable=SC2034 # LEAK is read inside the check below
LEAK=$(tool "$FULL" site_logs "{\"site\":\"$D\",\"log\":\"error\"}")
check "a logs folder swapped for a link isn't read through" "echo \"\$LEAK\" | grep -q '^ERROR' && ! echo \"\$LEAK\" | grep -q root:"
rm /srv/own/sites/$D/logs && mv /srv/own/sites/$D/logs.mine /srv/own/sites/$D/logs
# A site made by an older version has no PHP error log: after an update the
# panel writes every site's settings again, once.
V=$(grep -l "/srv/own/sites/$D/" /usr/local/lsws/conf/vhosts/*/vhconf.conf | head -1)
systemctl stop own-panel
sed -i '/error_log syslog/d' "$V"
jq '.settings.webConfigFor = "0.9.0"' /var/lib/own/state.json > /tmp/own-test-state.json && cat /tmp/own-test-state.json > /var/lib/own/state.json
rm -f /tmp/own-test-state.json
systemctl start own-panel
for _ in $(seq 1 60); do
  grep -q "error_log syslog" "$V" && [ "$(jq -r .settings.webConfigFor /var/lib/own/state.json)" != 0.9.0 ] && break
  sleep 1
done
check "after an update, an older site gets its PHP error log" "grep -q 'error_log syslog' '$V' && [ \"\$(jq -r .settings.webConfigFor /var/lib/own/state.json)\" != 0.9.0 ]"
for _ in $(seq 1 30); do curl -sk -o /dev/null "$P/api/health" && break; sleep 1; done

echo "-- changes"
check "the read-only token can't back up through MCP" "tool $RO backup_site '{\"site\":\"$D\"}' | grep -q 'can look but not change'"
check "nor through the API" "[ \"\$(curl -sk -o /dev/null -w '%{http_code}' -X POST -H \"Authorization: Bearer $RO\" $P/api/sites/$SITE/backups)\" = 403 ]"
check "the full token backs up, and waits for it" "tool $FULL backup_site '{\"site\":\"$D\"}' | jq -e '.status == \"done\"' >/dev/null"
check "the backup is in the activity log, made through MCP" "grep '\"backup.run\"' /var/lib/own/audit.log | grep -q 'token:assistant via MCP'"

echo "-- own mcp, as an assistant runs it over SSH"
MSGS='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"ssh","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_sites","arguments":{}}}'
# shellcheck disable=SC2034 # STDIO is read inside the checks below
STDIO=$(echo "$MSGS" | timeout 60 own mcp)
check "three answers, one per line, and none for the notification" "[ \"\$(echo \"\$STDIO\" | wc -l)\" = 3 ] && echo \"\$STDIO\" | jq -s -e 'map(.id) | sort == [1,2,3]' >/dev/null"
check "it lists the sites" "echo \"\$STDIO\" | jq -r 'select(.id==3) | .result.content[0].text' | grep -q '$D'"
check "without --allow-changes it offers no changes" "! echo \"\$STDIO\" | jq -r 'select(.id==2) | .result.tools[].name' | grep -qw backup_site"
check "with --allow-changes it does" "echo \"\$MSGS\" | timeout 60 own mcp --allow-changes | jq -r 'select(.id==2) | .result.tools[].name' | grep -qw backup_site"
echo "$RO" > /tmp/own-test-ro-token; chmod 600 /tmp/own-test-ro-token
check "--token-file limits it to that token, even with --allow-changes" "! echo \"\$MSGS\" | timeout 60 own mcp --allow-changes --token-file /tmp/own-test-ro-token | jq -r 'select(.id==2) | .result.tools[].name' | grep -qw backup_site"
echo "bad-token" > /tmp/own-test-ro-token
check "a token the panel refuses gets an error answer, not silence" "echo '{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}' | timeout 30 own mcp --token-file /tmp/own-test-ro-token | jq -e '.error.message | test(\"token\")' >/dev/null"
rm -f /tmp/own-test-ro-token
check "only root can run it" "! runuser -u nobody -- own mcp </dev/null >/dev/null 2>&1"

post DELETE "/api/sites/$SITE" '{}' >/dev/null
echo "== $pass passed, $fail failed"
