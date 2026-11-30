#!/bin/bash
# Email: install it, turn it on for a site, make mailboxes and a forward,
# then send and read real mail: from outside to the forward, between
# mailboxes (signed with DKIM), and over IMAP with each site's certificate.
# Relaying for strangers, sending as someone else and signing in as a Linux
# account must all be refused. Backups carry the mail, and an email-only
# restore brings it back. Run after e2e.sh.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-mail; rm -f $J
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

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
export DEBIAN_FRONTEND=noninteractive
apt-get install -y -q swaks libnet-ssleay-perl libio-socket-ssl-perl >/dev/null 2>&1
IP=$(hostname -I | awk '{print $1}')

echo "-- installing email"
if job "$(post POST /api/packages/install '{"names":["mail"]}' | jq -r .job)"; then ok "installed"; else bad "install"; fi
check "postfix, dovecot and opendkim run" "[ \"\$(systemctl is-active postfix dovecot opendkim | sort -u)\" = active ]"
fwopen(){ local p; for p in 25 465 587 993; do nft list ruleset | grep -q "tcp dport $p accept" || return 1; done; }
check "the firewall lets mail in (25, 465, 587, 993)" "fwopen"
useradd -m own-test-linux >/dev/null 2>&1; echo 'own-test-linux:Linux password 123' | chpasswd
check "a Linux account can't sign in to read mail" "! doveadm auth test own-test-linux 'Linux password 123' >/dev/null 2>&1"
userdel -r own-test-linux >/dev/null 2>&1

echo "-- a domain with email"
D=post.example.test
OUT=$(post POST /api/sites "{\"domain\":\"$D\",\"kind\":\"php\"}")
job "$(echo "$OUT" | jq -r .job)" >/dev/null && ok "made $D" || bad "make $D"
SITE=$(echo "$OUT" | jq -r .siteId)
# shellcheck disable=SC2034 # EN is read inside the check below
EN=$(post POST /api/mail/domains "{\"siteId\":\"$SITE\"}")
check "email turned on, with its DNS records" "echo \"\$EN\" | jq -e '.records | length == 4 and (.[2].value | startswith(\"v=DKIM1; k=rsa; p=MII\"))' >/dev/null"
check "its DKIM key is OpenDKIM's alone" "[ \"\$(stat -c '%U %a' /etc/opendkim/keys/$D/own.private)\" = 'opendkim 600' ]"
check "the users file is Dovecot's alone" "[ \"\$(stat -c '%U:%G %a' /etc/dovecot/own-users)\" = 'root:dovecot 640' ]"
check "the compiled certificate table is root's alone" "[ \"\$(stat -c '%U %a' /etc/postfix/own/sni.db)\" = 'root 600' ]"
ALICE=$(post POST /api/mail/mailboxes "{\"address\":\"alice@$D\",\"quotaMb\":1024}")
APW=$(echo "$ALICE" | jq -r .password)
check "a mailbox with a made password, shown once" "[ \${#APW} -ge 16 ] && ! grep -q \"$APW\" /var/lib/own/state.json /etc/dovecot/own-users"
BPW="bob own password 1"
post POST /api/mail/mailboxes "{\"address\":\"bob@$D\",\"password\":\"$BPW\"}" >/dev/null
post POST /api/mail/aliases "{\"address\":\"info@$D\",\"to\":[\"alice@$D\",\"bob@$D\"]}" >/dev/null
check "two mailboxes and a forward" "c $P/api/mail | jq -e '.domains[0] | (.mailboxes | length == 2) and (.aliases | length == 1)' >/dev/null"

echo "-- mail moving"
ask(){ swaks "$@" 2>&1; }
check "mail from outside to the forward is accepted" "ask -t info@$D -f friend@gmail.com -s $IP -p 25 --h-Subject outside-to-info | grep -q 'queued'"
check "alice sends to bob (465, signed in)" "ask -t bob@$D -f alice@$D -s $IP -p 465 -tlsc -au alice@$D -ap '$APW' --h-Subject alice-to-bob | grep -q 'queued'"
check "and on 587 with STARTTLS" "ask -t bob@$D -f alice@$D -s $IP -p 587 -tls -au alice@$D -ap '$APW' --h-Subject on-587 | grep -q 'queued'"
check "alice may send as the forward that comes to her" "ask -t bob@$D -f info@$D -s $IP -p 465 -tlsc -au alice@$D -ap '$APW' --h-Subject as-info | grep -q 'queued'"
check "alice can't send as bob" "ask -t bob@$D -f bob@$D -s $IP -p 465 -tlsc -au alice@$D -ap '$APW' | grep -q '553 5.7.1'"
check "nobody can send without signing in" "ask -t bob@$D -f alice@$D -s $IP -p 587 -tls | grep -q '554 5.7.1'"
check "strangers can't relay through it" "ask -t someone@gmail.com -f x@gmail.com -s $IP -p 25 | grep -q 'Relay access denied'"
check "a wrong password is refused" "ask -t bob@$D -f alice@$D -s $IP -p 465 -tlsc -au alice@$D -ap 'wrong password here' | grep -q '535'"
sleep 4
M=/var/vmail/$D
check "the forward reached alice" "grep -lq 'outside-to-info' $M/alice/Maildir/new/* 2>/dev/null"
check "bob got 4 messages (one through the forward)" "[ \"\$(ls $M/bob/Maildir/new/ 2>/dev/null | wc -l)\" = 4 ]"
check "mail alice sent is signed with DKIM for $D" "grep -l 'alice-to-bob' $M/bob/Maildir/new/* | xargs grep -A4 '^DKIM-Signature' | grep -q 'd=$D'"
check "outside mail isn't signed as ours" "! grep -l 'outside-to-info' $M/alice/Maildir/new/* | xargs grep -q '^DKIM-Signature'"
printf 'From: wordpress@%s\nTo: bob@%s\nSubject: from-the-site\n\nhi\n' $D $D | /usr/sbin/sendmail -t -f wordpress@$D
sleep 3
check "a site's own mail (PHP's mail()) is signed too" "grep -l 'from-the-site' $M/bob/Maildir/new/* 2>/dev/null | xargs -r grep -q '^DKIM-Signature'"

echo "-- reading mail"
check "alice reads her mail over IMAP (TLS)" "curl -sk 'imaps://$IP/INBOX' -u 'alice@$D:$APW' -X 'STATUS INBOX (MESSAGES)' | grep -q 'MESSAGES [1-9]'"
check "a wrong password can't" "! curl -sk 'imaps://$IP/INBOX' -u 'alice@$D:wrong-password' -X 'STATUS INBOX (MESSAGES)' >/dev/null 2>&1"
check "Sent, Drafts, Junk and Trash are there" "[ \"\$(curl -sk 'imaps://$IP/' -u 'bob@$D:$BPW' | grep -cE 'Sent|Drafts|Junk|Trash')\" = 4 ]"
SNI=$(echo | openssl s_client -connect "$IP:993" -servername $D 2>/dev/null | openssl x509 -noout -subject 2>/dev/null)
check "a mail app naming $D gets the site's certificate" "echo '$SNI' | grep -q 'CN *= *$D'"
SNI=$(echo | openssl s_client -connect "$IP:465" -servername $D 2>/dev/null | openssl x509 -noout -subject 2>/dev/null)
check "so does sending (465)" "echo '$SNI' | grep -q 'CN *= *$D'"

echo "-- changing things"
NEW=$(post PATCH "/api/mail/mailboxes/alice@$D" '{"newPassword":true}' | jq -r .password)
check "after a new password, the old one stops working" "! curl -sk 'imaps://$IP/INBOX' -u 'alice@$D:$APW' -X 'STATUS INBOX (MESSAGES)' >/dev/null 2>&1 && curl -sk 'imaps://$IP/INBOX' -u 'alice@$D:$NEW' -X 'STATUS INBOX (MESSAGES)' | grep -q MESSAGES"
post PATCH "/api/mail/mailboxes/bob@$D" '{"quotaMb":5}' >/dev/null
check "a size limit applies" "doveadm quota get -u bob@$D | grep STORAGE | grep -q 5120"
check "the panel shows how full each mailbox is" "c $P/api/mail | jq -e '.domains[0].mailboxes[] | select(.address==\"bob@$D\") | .usedMb >= 0 and .quotaMb == 5' >/dev/null"
check "the domain's mail log shows its mail" "c '$P/api/mail/log?domain=$D' | jq -r .text | grep -q 'bob@$D'"
check "a site with email can't be deleted" "[ \"\$(c -o /dev/null -w '%{http_code}' -X DELETE -H \"X-CSRF-Token: $CSRF\" $P/api/sites/$SITE)\" = 409 ]"

echo "-- backups"
BJ=$(post POST "/api/sites/$SITE/backups" '{}' | jq -r .job)
if job "$BJ" >/dev/null; then ok "backed up"; else bad "backup"; fi
check "the backup took the mail along" "c $P/api/jobs/$BJ | jq -r .log | grep -q 'Its email is included'"
SNAP=$(c "$P/api/sites/$SITE/backups" | jq -r '.backups[0].id')
rm -f $M/bob/Maildir/new/*
if job "$(post POST "/api/sites/$SITE/restore" "{\"snapshot\":\"$SNAP\",\"what\":\"mail\"}" | jq -r .job)" >/dev/null; then ok "restored the email"; else bad "restore email"; fi
check "bob's mail is back" "[ \"\$(ls $M/bob/Maildir/new/ 2>/dev/null | wc -l)\" = 5 ] && [ \"\$(stat -c %U $M/bob/Maildir)\" = vmail ]"
check "and reads fine" "curl -sk 'imaps://$IP/INBOX' -u 'bob@$D:$BPW' -X 'STATUS INBOX (MESSAGES)' | grep -q 'MESSAGES 5'"

echo "-- password guessing"
command -v fail2ban-client >/dev/null || job "$(post POST /api/packages/install '{"names":["fail2ban"]}' | jq -r .job)" >/dev/null
if command -v fail2ban-client >/dev/null && systemctl is-active -q fail2ban; then
  # (fail2ban restarts as mail's settings change: give it a moment to answer)
  for _ in $(seq 1 20); do fail2ban-client status 2>/dev/null | grep -q own-mail-read && break; sleep 1; done
  check "fail2ban watches mail sign-ins" "fail2ban-client status | grep -q 'own-mail-send' && fail2ban-client status | grep -q 'own-mail-read'"
  # The guesses come from the server's own address, which fail2ban never
  # bans unless told to for now.
  for j in own-mail-send own-mail-read; do fail2ban-client set $j ignoreself false >/dev/null; done
  sleep 3
  for _ in 1 2 3 4 5 6; do swaks -t bob@$D -f alice@$D -s $IP -p 465 -tlsc -au alice@$D -ap 'guess guess guess' >/dev/null 2>&1; done
  sleep 5
  check "guessing passwords to send mail gets an address banned" "fail2ban-client status own-mail-send | grep -q '$IP'"
  fail2ban-client unban "$IP" >/dev/null 2>&1
  for _ in 1 2 3 4 5 6; do curl -sk "imaps://$IP/INBOX" -u "alice@$D:guess guess" >/dev/null 2>&1; done
  sleep 5
  check "so does guessing them to read mail" "fail2ban-client status own-mail-read | grep -q '$IP'"
  post POST /api/security/unban "{\"ip\":\"$IP\"}" >/dev/null
  fail2ban-client unban "$IP" >/dev/null 2>&1
  for j in own-mail-send own-mail-read; do fail2ban-client set $j ignoreself true >/dev/null; done
else
  echo "     (fail2ban isn't installed here; skipping)"
fi

echo "-- turning it off"
post DELETE "/api/mail/mailboxes/bob@$D" '{}' >/dev/null
check "a deleted mailbox's mail is gone" "[ ! -e $M/bob ]"
post DELETE "/api/mail/domains/$D?deleteMail=1" '{}' >/dev/null
check "email off: its mail and key are gone, and mail to it bounces" "[ ! -e $M ] && [ ! -e /etc/opendkim/keys/$D ] && swaks -t alice@$D -f friend@gmail.com -s $IP -p 25 2>&1 | grep -q 'Relay access denied'"
check "the activity log has it all" "grep -c '\"mail\\.' /var/lib/own/audit.log | awk '{exit !(\$1 >= 6)}'"
post DELETE "/api/sites/$SITE" '{}' >/dev/null
echo "== $pass passed, $fail failed"
