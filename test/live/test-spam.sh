#!/bin/bash
# The spam filter and webmail. Install Rspamd from Packages, then send mail
# Rspamd's test patterns mark as spam (it must land in Junk) or as obvious
# spam (refused), and ordinary mail (it must land in the inbox). Then
# Roundcube from the app catalogue: sign in with a mailbox, reach the mail
# servers from its network, and have wrong passwords typed into it ban the
# person typing (from the web server's log), never the webmail itself.
# Removing the filter must leave mail flowing. Run after e2e.sh.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-spam; rm -f $J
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

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
export DEBIAN_FRONTEND=noninteractive
# (a fresh server's automatic updates may hold the package lock for a while)
apt-get -o DPkg::Lock::Timeout=600 install -y -q swaks libnet-ssleay-perl libio-socket-ssl-perl >/dev/null 2>&1
check "swaks, to send test mail, is installed" "command -v swaks >/dev/null"
IP=$(hostname -I | awk '{print $1}')
# holds SUBJECT FOLDER [HEADER]: a message with that subject is in the
# Maildir folder (and has that header), not just "nothing to look at".
holds(){ local f; f=$(grep -l "$1" "$2"/* 2>/dev/null | head -1); [ -n "$f" ] && { [ -z "${3:-}" ] || grep -q "$3" "$f"; }; }

echo "-- the spam filter"
# Valkey for apps may already be here (the WordPress starting set has it):
# the spam filter must leave it as it was.
APPS_VALKEY=0
if systemctl is-active -q valkey-server || systemctl is-active -q redis-server; then APPS_VALKEY=1; fi
if job "$(post POST /api/packages/install '{"names":["mail","spam","fail2ban"]}' | jq -r .job)"; then ok "installed email, the spam filter and fail2ban"; else bad "install"; fi
check "rspamd runs" "systemctl is-active -q rspamd"
check "postfix hands mail to rspamd, then opendkim" "postconf -h smtpd_milters | grep -q '^inet:127.0.0.1:11332, inet:127.0.0.1:8891$'"
check "dovecot files spam on delivery (script compiled ahead)" "doveconf -n | grep -q own-spam.sieve && [ -s /etc/dovecot/own-spam.svbin ]"
check "rspamd's web interface is off (it trusts anyone on the server)" "! curl -s -m 5 http://127.0.0.1:11334/stat >/dev/null"
check "the Email page knows" "c $P/api/mail | jq -e '.spam == true' >/dev/null"

D=junk.example.test
OUT=$(post POST /api/sites "{\"domain\":\"$D\",\"kind\":\"php\"}")
job "$(echo "$OUT" | jq -r .job)" >/dev/null && ok "made $D" || bad "make $D"
SITE=$(echo "$OUT" | jq -r .siteId)
post POST /api/mail/domains "{\"siteId\":\"$SITE\"}" >/dev/null
CPW="carol own password 1"
post POST /api/mail/mailboxes "{\"address\":\"carol@$D\",\"password\":\"$CPW\"}" >/dev/null
M=/var/vmail/$D/carol/Maildir
# Spam that's certain either way: Rspamd's reject test pattern (GTUBE), and
# a rule this test adds for a while, scoring a subject as spam. Mail from
# the server's own address (127.0.0.1) counts as local, so nothing else
# adds to its score; mail from its other address counts as from outside.
OBVIOUS='XJS*C4JDBQADN1.NSBN3*2IDNEN*GTUBE-STANDARD-ANTI-UBE-TEST-EMAIL*C.34X'
LUA=/etc/rspamd/rspamd.local.lua
[ -e $LUA ] && cp $LUA $LUA.own-test
cat >> $LUA <<'RULE'
rspamd_config.OWN_TEST_SPAM = {
  callback = function(task)
    local s = task:get_subject() or ''
    return s:lower():find('own-test-spam', 1, true) ~= nil
  end,
  score = 9.0,
  description = 'Project OWN live test: this subject is spam',
}
RULE
systemctl restart rspamd; sleep 5
send(){ swaks -t "carol@$D" -f friend@gmail.com "$@" 2>&1; }
check "ordinary mail is accepted" "send -s 127.0.0.1 -p 25 --h-Subject plain-hello --body 'See you at lunch tomorrow, the usual place.' | grep -q queued"
check "spam is accepted, to be filed" "send -s 127.0.0.1 -p 25 --h-Subject own-test-spam --body 'Cheap pills.' | grep -q queued"
check "obvious spam is refused" "send -s $IP -p 25 --h-Subject obvious-spam --body '$OBVIOUS' | grep -q '554'"
# A stranger's server pretending to be Gmail: no SPF, no DKIM, unknown name.
# shellcheck disable=SC2034 # FAKE is read inside the check below
FAKE=$(send -s "$IP" -p 25 --h-Subject fake-gmail --body 'Your account needs attention.')
sleep 4
check "ordinary mail is in the inbox, checked" "holds plain-hello $M/new '^X-Spam-Status: No'"
check "spam is in Junk, marked" "holds own-test-spam $M/.Junk/new '^X-Spam: Yes' && ! holds own-test-spam $M/new"
check "obvious spam is nowhere" "! grep -rlq obvious-spam $M 2>/dev/null"
f=$(grep -l fake-gmail "$M"/new/* 2>/dev/null | head -1)
if [ -n "$f" ] && ! grep -q '^Received: from .*(unknown \[' "$f"; then
  # Where this server's address has a name in DNS (GitHub's machines), it
  # isn't the stranger this check is about, and Rspamd rightly scores it low.
  echo "     (forged-Gmail check skipped: here the sender has a name, $(grep -m1 -o '^Received: from [^)]*)' "$f"))"
else
  check "mail forged as Gmail doesn't reach the inbox" "! holds fake-gmail $M/new && { holds fake-gmail $M/.Junk/new || echo \"\$FAKE\" | grep -q 554; }"
  # what Rspamd made of it, when it reached the inbox
  [ -n "$f" ] && { sed -n '/^X-Spam-Status/p' "$f"; rspamc -h /run/rspamd/controller.sock symbols < "$f" 2>&1 | grep -E '^Symbol|^Action' | head -30; } | sed 's/^/     /'
fi
check "carol sees Junk over IMAP" "curl -sk 'imaps://$IP/Junk' -u 'carol@$D:$CPW' -X 'STATUS Junk (MESSAGES)' | grep -q 'MESSAGES [1-9]'"
check "rspamd stays small (one process of each kind)" "[ \"\$(pgrep -c rspamd)\" -le 5 ]"
echo "     rspamd uses $(for p in $(pgrep rspamd); do awk '/^Pss:/ {print $2}' /proc/$p/smaps_rollup; done | awk '{s+=$1} END {printf "%d", s/1024}') MB (PSS, after checking mail)"

echo "-- it learns"
STORE=/run/own-spam-store/store.sock
CTL=/run/rspamd/controller.sock
check "what it learns is kept in a store of its own" "systemctl is-active -q own-spam-store && [ -S $STORE ]"
STOREPID=$(systemctl show -p MainPID --value own-spam-store)
check "which runs as the spam filter's user, with no network" "ps -o user= -p $STOREPID | grep -qx _rspamd && grep -q '^PrivateNetwork=yes' /etc/systemd/system/own-spam-store.service && ! ss -ltnp | grep -q 'pid=$STOREPID,'"
check "and nothing else on the server can open (a site's PHP can't spoil it)" "[ \"\$(stat -c %a /run/own-spam-store)\" = 700 ] && ! runuser -u nobody -- test -x /run/own-spam-store && ! runuser -u www-data -- test -x /run/own-spam-store"
if [ "$APPS_VALKEY" = 1 ]; then
  check "the Valkey your apps use runs as it did" "systemctl is-active -q valkey-server || systemctl is-active -q redis-server"
else
  check "Valkey's own server-wide instance didn't start" "! systemctl is-active -q valkey-server && ! systemctl is-active -q redis-server && ! ss -ltn | grep -q ':6379 '"
  check "and the Packages page doesn't list Valkey as installed" "c $P/api/packages | jq -e '.installed.valkey != true' >/dev/null"
fi
check "the controller listens only on its own socket, for Rspamd's user" "! ss -ltn | grep -q ':11334 ' && [ -S $CTL ] && [ \"\$(stat -c %a $CTL)\" = 600 ]"
check "Bayes uses the store" "for _ in \$(seq 1 20); do rspamc -h $CTL stat 2>/dev/null | grep -q 'Statfile: BAYES_SPAM' && break; sleep 1; done; rspamc -h $CTL stat | grep -q 'Statfile: BAYES_SPAM'"
learned(){ rspamc -h $CTL stat 2>/dev/null | grep -o "BAYES_$1\b.*learned: [0-9]*" | grep -o '[0-9]*$' | head -1; }
# Rspamd reads each kind's count from its store about once a minute.
grows(){ for _ in $(seq 1 "${3:-30}"); do [ "$(learned "$1")" -gt "$2" ] && return 0; sleep 5; done; return 1; }
imap(){ curl -sk "imaps://$IP/$1" -u "carol@$D:$CPW" -X "$2"; }
seqof(){ imap "$1" "SEARCH SUBJECT $2" | grep -o '[0-9][0-9]*' | head -1; }
LONG='Hi Carol, here are the notes from Tuesday. The venue confirmed the booking for the twelfth, the caterer needs the final numbers by Friday, and the projector in the small room still needs a new cable. Could you check the budget sheet and tell me whether we can afford the extra chairs? Thanks, and see you next week.'
send -s 127.0.0.1 -p 25 --h-Subject learn-one --body "$LONG" >/dev/null
send -s 127.0.0.1 -p 25 --h-Subject learn-two --body "Second note. $LONG" >/dev/null
sleep 4
S0=$(learned SPAM); H0=$(learned HAM)
imap INBOX "MOVE $(seqof INBOX learn-one) Junk" >/dev/null; sleep 2
check "moving a message into Junk teaches it spam" "grows SPAM ${S0:-0}"
imap INBOX "MOVE $(seqof INBOX learn-two) Junk" >/dev/null; sleep 2
imap Junk "MOVE $(seqof Junk learn-two) INBOX" >/dev/null; sleep 2
check "moving one out of Junk teaches it not spam" "grows HAM ${H0:-0}"
H1=$(learned HAM)
imap Junk "MOVE $(seqof Junk learn-one) Trash" >/dev/null; sleep 2
check "moving spam from Junk to the trash teaches nothing" "! grows HAM ${H1:-0} 15"
check "the moves themselves worked" "holds learn-two $M/cur || holds learn-two $M/new"
check "the Email page says what it has learned" "c $P/api/mail | jq -e '.learned.spam >= 1 and .learned.ham >= 1 and .learned.needed == 200' >/dev/null"
echo "     the store uses $(awk '/^Pss:/ {print int($2/1024)}' /proc/"$(systemctl show -p MainPID --value own-spam-store)"/smaps_rollup) MB; rspamd now $(for p in $(pgrep rspamd); do awk '/^Pss:/ {print $2}' /proc/$p/smaps_rollup; done | awk '{s+=$1} END {printf "%d", s/1024}') MB (PSS)"
if [ -e $LUA.own-test ]; then mv $LUA.own-test $LUA; else rm -f $LUA; fi
systemctl restart rspamd
check "mail carol sends still goes, signed" "swaks -t carol@$D -f carol@$D -s $IP -p 465 -tlsc -au carol@$D -ap '$CPW' --h-Subject self-note 2>&1 | grep -q queued && sleep 3 && holds self-note $M/new '^DKIM-Signature'"

echo "-- webmail"
W=webmail.example.test
OUT=$(post POST /api/apps "{\"name\":\"roundcube\",\"domain\":\"$W\"}")
if job "$(echo "$OUT" | jq -r .job)"; then ok "installed Roundcube"; else bad "install Roundcube"; echo "$OUT"; fi
APP=$(c $P/api/apps | jq -r '.installed[] | select(.name=="roundcube") | .id')
check "only one webmail per server" "[ \"\$(post POST /api/apps '{\"name\":\"roundcube\",\"domain\":\"webmail2.example.test\"}' | jq -r .error)\" != null ] && c $P/api/apps | jq -e '.catalog[] | select(.name==\"roundcube\") | .blocked | test(\"already\")' >/dev/null"
RC=/tmp/jar-rc
wm(){ curl -sk -b $RC -c $RC --resolve "$W:443:$IP" "$@"; }
for _ in $(seq 1 60); do wm -o /dev/null -w '%{http_code}' "https://$W/" | grep -q 200 && break; sleep 2; done
login(){ # user, password: prints the HTTP status of the sign-in
  rm -f $RC
  local tok
  tok=$(wm "https://$W/" | grep -o 'name="_token" value="[^"]*"' | head -1 | sed 's/.*value="//; s/"$//')
  wm -o /dev/null -w '%{http_code}' "https://$W/?_task=login" --data-urlencode "_token=$tok" -d _task=login -d _action=login -d _timezone=UTC \
    --data-urlencode "_user=$1" --data-urlencode "_pass=$2"
}
check "the sign-in page answers through its site" "wm 'https://$W/' | grep -qi roundcube"
check "carol signs in to webmail" "[ \"\$(login carol@$D '$CPW')\" = 302 ]"
check "and sees her inbox" "wm 'https://$W/?_task=mail&_mbox=INBOX' | grep -q 'carol@$D'"
CT=$(docker ps --filter "label=com.docker.compose.project=own-$APP" --format '{{.Names}}' | head -1)
cat > /tmp/own-smtp.php <<'PHP'
<?php
$ctx = stream_context_create(['ssl' => ['verify_peer' => false, 'verify_peer_name' => false]]);
$s = @stream_socket_client('ssl://172.31.250.1:465', $no, $err, 5, STREAM_CLIENT_CONNECT, $ctx);
exit($s && strpos(fgets($s), '220') === 0 ? 0 : 1);
PHP
check "webmail reaches the sending server (465) over its own network" "docker exec -i $CT php < /tmp/own-smtp.php"
echo "     roundcube uses $(docker stats --no-stream --format '{{.MemUsage}}' "$CT" | cut -d/ -f1), image $(docker image inspect --format '{{.Size}}' "$(docker inspect --format '{{.Image}}' "$CT")" | awk '{printf "%d MB", $1/1048576}')"
check "a wrong password gets 401" "[ \"\$(login carol@$D 'not her password')\" = 401 ]"
fail2ban-client set own-wordpress ignoreself false >/dev/null
fail2ban-client set own-mail-read ignoreself false >/dev/null
sleep 3
for _ in $(seq 1 11); do login "carol@$D" "guess $RANDOM" >/dev/null; done
sleep 6
check "guessing in webmail bans the guesser" "fail2ban-client status own-wordpress | grep -q '$IP'"
check "but never the webmail itself" "! fail2ban-client status own-mail-read | grep -q '172.31.250'"
fail2ban-client unban "$IP" >/dev/null 2>&1
fail2ban-client set own-wordpress ignoreself true >/dev/null
fail2ban-client set own-mail-read ignoreself true >/dev/null
check "carol still signs in afterwards" "sleep 61; [ \"\$(login carol@$D '$CPW')\" = 302 ]"
if job "$(post DELETE "/api/apps/$APP?deleteData=1" '{}' | jq -r .job)" >/dev/null; then ok "removed webmail"; else bad "remove webmail"; fi
check "its network is gone" "! docker network ls --format '{{.Name}}' | grep -q '${APP}_mail'"

# Ubuntu 22.04's LuaJIT made Rspamd crash on ARM, and mail arrived unchecked.
check "rspamd never crashed" "[ -s /var/log/rspamd/rspamd.log ] && ! grep -q 'caught fatal signal' /var/log/rspamd/rspamd.log"

echo "-- removing the filter"
if job "$(post POST /api/packages/remove '{"name":"spam"}' | jq -r .job)" >/dev/null; then ok "removed the spam filter"; else bad "remove the spam filter"; fi
check "postfix no longer uses rspamd" "postconf -h smtpd_milters | grep -vq 11332"
check "dovecot runs without Sieve" "systemctl is-active -q dovecot && ! doveconf -n | grep -q sieve"
check "its store is gone, with what it learned" "[ ! -e /etc/systemd/system/own-spam-store.service ] && [ ! -e /var/lib/own-spam-store ] && [ ! -e /etc/own/spam-store.conf ]"
if [ "$APPS_VALKEY" = 1 ]; then
  check "the Valkey your apps use is still there and running" "systemctl is-active -q valkey-server || systemctl is-active -q redis-server"
else
  check "and the store's program, which only it used" "! dpkg-query -W -f='\${Status}' valkey-server redis-server 2>/dev/null | grep -q 'install ok installed'"
fi
check "mail still arrives" "send -s $IP -p 25 --h-Subject after-removal --body 'Still here.' | grep -q queued && sleep 3 && holds after-removal $M/new"
post DELETE "/api/mail/domains/$D?deleteMail=1" '{}' >/dev/null
post DELETE "/api/sites/$SITE" '{}' >/dev/null
echo "== $pass passed, $fail failed"
