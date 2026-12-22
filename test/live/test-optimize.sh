#!/bin/bash
# Optimize: what every site gets (OPcache tuned, scripts and fonts cached by
# browsers, sessions cleaned up, 64 MB uploads, MariaDB's slow-query log,
# Valkey capped), a one-click WordPress tuned from the start (page cache
# that hits, background jobs on a timer that runs, no file editing, 10
# revisions), the Optimize card's switches doing what they say (XML-RPC
# refused, PHP kept warm, background jobs off and on), the clean-up taking
# a backup first, and a site's timer going to the bin with it and coming
# back with it. Run after e2e.sh (PHP 8.4, MariaDB). Internet access.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-optimize; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 900); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "") + "\n" + ((.log // "") | split("\n") | .[-8:] | join("\n"))'
  [ "$st" = "done" ]
}
head1(){ curl -sk --max-time 30 --resolve "$1:443:127.0.0.1" -o /dev/null -D - "https://$1${2:-/}"; }
# (an option such as -XPOST only when given: an empty argument would be a second URL)
code(){ curl -sk --max-time 30 --resolve "$1:443:127.0.0.1" -o /dev/null -w '%{http_code}' ${3:+"$3"} "https://$1${2:-/}"; }
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
PHP=/usr/local/lsws/lsphp84/bin/php
opt(){ # site, json → runs the change
  local R; R=$(post POST /api/sites/$1/optimize "$2"); job "$(echo "$R" | jq -r .job)" >/dev/null
}
state(){ c "$P/api/sites/$1/optimize" | jq -r --arg i "$2" '.items[] | select(.id==$i) | .on'; }

echo "-- every PHP site"
R=$(post POST /api/sites '{"domain":"plain.own.test","kind":"php","phpVersion":"8.4"}')
PLAIN=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)" >/dev/null
PU=$(stat -c %U /srv/own/sites/plain.own.test/public)
printf '<?php echo ini_get("upload_max_filesize"), " ", ini_get("post_max_size"), " ", ini_get("session.gc_probability"), " ", ini_get("opcache.max_accelerated_files"), " ", (int) ini_get("opcache.enable");' > /srv/own/sites/plain.own.test/public/ini.php
chown "$PU" /srv/own/sites/plain.own.test/public/ini.php
INI=$(curl -sk --resolve plain.own.test:443:127.0.0.1 https://plain.own.test/ini.php)
check "uploads up to 64 MB ($INI)" "[ \"\$(echo '$INI' | cut -d' ' -f1-2)\" = '64M 64M' ]"
check "old sessions are cleaned up" "[ \"\$(echo '$INI' | cut -d' ' -f3)\" = 1 ]"
check "OPcache is on and tuned in the site's PHP" "[ \"\$(echo '$INI' | cut -d' ' -f4-5)\" = '20000 1' ]"
check "PHP's idle setting is one PHP reads" "grep -q 'LSAPI_MAX_IDLE=60' /usr/local/lsws/conf/vhosts/$PLAIN/vhconf.conf && ! grep -q PHP_LSAPI_MAX_IDLE /usr/local/lsws/conf/vhosts/$PLAIN/vhconf.conf"
check "MariaDB writes down slow queries" "[ \"\$(mariadb -N -e 'SELECT @@slow_query_log, @@long_query_time')\" = \"\$(printf '1\t2.000000')\" ]"
if systemctl is-active -q valkey-server redis-server 2>/dev/null || pgrep -x valkey-server >/dev/null || pgrep -x redis-server >/dev/null; then
  CLI=$(command -v valkey-cli || command -v redis-cli)
  check "Valkey has a memory cap, and drops only keys that expire" "[ \"\$($CLI -h 127.0.0.1 CONFIG GET maxmemory | tail -1)\" -gt 0 ] && $CLI -h 127.0.0.1 CONFIG GET maxmemory-policy | grep -q volatile-lru"
fi

echo "-- a one-click WordPress, tuned from the start"
R=$(post POST /api/sites '{"domain":"tuned.own.test","kind":"php","phpVersion":"8.4"}')
WP=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)" >/dev/null
R=$(post POST /api/sites/$WP/phpapp '{"app":"wordpress","title":"Tuned","email":"admin@example.com"}')
check "installed WordPress" "job $(echo "$R" | jq -r .job)"
WU=$(stat -c %U /srv/own/sites/tuned.own.test/public/wp-config.php)
wpc(){ runuser -u "$WU" -- $PHP "$(ls /opt/own/tools/wp-cli-*.phar | head -1)" --path=/srv/own/sites/tuned.own.test/public "$@" 2>/dev/null; }
# a constant that's on: wp-cli 2 says 1, wp-cli 3 says true
wpon(){ case "$(wpc config get "$1")" in 1|true) return 0 ;; esac; return 1; }
check "LiteSpeed Cache is active" "wpc plugin is-active litespeed-cache"
head1 tuned.own.test / >/dev/null; sleep 1
H=$(head1 tuned.own.test /)
check "the second visit comes from the page cache ($(echo "$H" | grep -i '^x-litespeed-cache' | tr -d '\r'))" "echo \"\$H\" | grep -qi '^x-litespeed-cache: hit'"
check "WordPress doesn't run its jobs during visits" "wpon DISABLE_WP_CRON"
check "a timer runs them instead" "systemctl is-active -q own-cron-$WP.timer && systemctl start own-cron-$WP.service && [ \"\$(systemctl show -p Result --value own-cron-$WP.service)\" = success ]"
check "the timer runs as the site's user" "[ \"\$(systemctl show -p User --value own-cron-$WP.service)\" = \"$WU\" ]"
check "no code editing in wp-admin, 10 revisions, no pingbacks" "wpon DISALLOW_FILE_EDIT && [ \"\$(wpc config get WP_POST_REVISIONS)\" = 10 ] && [ \"\$(wpc option get default_ping_status)\" = closed ]"
# shellcheck disable=SC2034 # read by the check below, through eval
JS=$(head1 tuned.own.test /wp-includes/js/jquery/jquery.min.js)
check "browsers keep its scripts for a week" "echo \"\$JS\" | grep -qi '^cache-control: max-age=604800\|^expires:'"
check "its Optimize card says so" "[ \"\$(state $WP wp-cache)\" = true ] && [ \"\$(state $WP wp-cron)\" = true ] && [ \"\$(c $P/api/sites/$WP/optimize | jq -r .app)\" = wordpress ]"

echo "-- the card's switches"
check "XML-RPC answers before" "[ \"\$(code tuned.own.test /xmlrpc.php)\" != 403 ]"
opt $WP '{"item":"wp-xmlrpc","on":true}'
check "turned off, it's refused at the web server" "[ \"\$(code tuned.own.test /xmlrpc.php -XPOST)\" = 403 ] && [ \"\$(code tuned.own.test /)\" = 200 ]"
opt $WP '{"item":"wp-xmlrpc","on":false}'
check "and back" "[ \"\$(code tuned.own.test /xmlrpc.php)\" != 403 ]"
opt $WP '{"item":"php-warm","on":true}'
check "PHP kept warm for 10 minutes" "grep -q 'extMaxIdleTime          600' /usr/local/lsws/conf/vhosts/$WP/vhconf.conf"
opt $WP '{"item":"wp-cron","on":false}'
check "background jobs off: WordPress runs them again, and the timer is gone" "! wpc config has DISABLE_WP_CRON && ! systemctl is-active -q own-cron-$WP.timer && [ ! -e /etc/systemd/system/own-cron-$WP.timer ]"
opt $WP '{"recommended":true}'
check "Apply recommended turns them back on" "wpon DISABLE_WP_CRON && systemctl is-active -q own-cron-$WP.timer"
BK=$(c "$P/api/sites/$WP/backups" | jq '.backups | length')
opt $WP '{"item":"wp-cleanup"}'
check "the clean-up backed the site up first" "[ \"\$(c $P/api/sites/$WP/backups | jq '.backups | length')\" -gt \"$BK\" ]"

echo "-- the bin"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$WP" >/dev/null
check "a binned site's timer stops" "[ ! -e /etc/systemd/system/own-cron-$WP.timer ]"
post POST /api/bin/$WP/restore '{}' >/dev/null
check "and comes back with it" "systemctl is-active -q own-cron-$WP.timer"

echo "-- MediaWiki"
R=$(post POST /api/sites '{"domain":"wiki2.own.test","kind":"php","phpVersion":"8.4"}')
MW=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)" >/dev/null
R=$(post POST /api/sites/$MW/phpapp '{"app":"mediawiki","title":"Wiki"}')
if job "$(echo "$R" | jq -r .job)"; then
  check "its jobs run on a timer, not during page views" "grep -q '^\$wgJobRunRate = 0;' /srv/own/sites/wiki2.own.test/public/LocalSettings.php && systemctl start own-cron-$MW.service && [ \"\$(systemctl show -p Result --value own-cron-$MW.service)\" = success ]"
fi

echo "-- removing"
for v in $PLAIN $WP $MW; do c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$v" >/dev/null; done
check "no timer is left" "[ -z \"\$(ls /etc/systemd/system/own-cron-* 2>/dev/null)\" ]"
echo "== $pass passed, $fail failed"
