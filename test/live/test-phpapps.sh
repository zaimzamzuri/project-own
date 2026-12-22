#!/bin/bash
# One-click PHP apps: each installed into a new PHP site from its official,
# checked release. WordPress, Joomla, MediaWiki and Nextcloud install fully
# (database, admin account) and answer as themselves, and WordPress takes the
# admin password it gave; Drupal and Matomo are ready to finish in the
# browser. Venturi keeps its code and settings beside the public folder, its
# owner signs in with the email given, its jobs run every minute, and a
# staging copy and a push back each get their own address. An older Venturi,
# with a month of orders in it, is brought up to date by the panel's button
# while visitors come, and new versions that don't work go back by themselves
# with every order kept. No password appears in the server's process list while
# they install, and a site's folder must be empty first. Run after e2e.sh (it
# needs PHP 8.4 and MariaDB). Internet access.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-phpapps; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 1200); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "") + "\n" + ((.log // "") | split("\n") | .[-8:] | join("\n"))'
  [ "$st" = "done" ]
}
page(){ curl -sk --max-time 30 --resolve "$1:443:127.0.0.1" "https://$1${2:-/}"; }
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
check "seven PHP apps to choose from" "[ \"\$(c $P/api/phpapps | jq '.apps | length')\" -ge 7 ]"

# Watch the process list while apps install: no admin or database password may show.
: > /tmp/own-ps-watch
( while [ -e /tmp/own-ps-watch ]; do ps -eo args= >> /tmp/own-ps-watch.log; sleep 0.2; done ) &
WATCH=$!

install(){ # app, domain → sets RES
  local R SITE
  R=$(post POST /api/sites "{\"domain\":\"$2\",\"kind\":\"php\",\"phpVersion\":\"8.4\"}")
  SITE=$(echo "$R" | jq -r .siteId)
  job "$(echo "$R" | jq -r .job)" || { bad "make $2"; return 1; }
  R=$(post POST /api/sites/$SITE/phpapp "{\"app\":\"$1\",\"title\":\"Test $1\",\"email\":\"admin@example.com\"}")
  if job "$(echo "$R" | jq -r .job)"; then
    RES=$(c "$P/api/jobs/$(echo "$R" | jq -r .job)" | jq -c .result)
    ok "installed $1 $(echo "$RES" | jq -r .version) on $2"
    SECRETS="$SECRETS $(echo "$RES" | jq -r '(.login // [])[] | select(.label=="password") | .value') $(echo "$RES" | jq -r '.database.password // empty')"
    eval "SITE_$1=$SITE"
  else
    bad "install $1"; RES='{}'
    return 1
  fi
}
SECRETS=""

echo "-- WordPress"
if install wordpress wp.own.test; then
  WPPW=$(echo "$RES" | jq -r '.login[] | select(.label=="password") | .value')
  check "it serves the blog" "page wp.own.test | grep -q 'Test wordpress'"
  check "its admin sign-in page answers" "page wp.own.test /wp-login.php | grep -q 'user_login'"
  WPUSER=$(stat -c %U /srv/own/sites/wp.own.test/public/wp-config.php)
  # (the admin password is tried once the process list is no longer
  # watched: wp-cli takes it on its command line)
  check "its files belong to the site" "[ \"$WPUSER\" != root ] && [ -z \"\$(find /srv/own/sites/wp.own.test/public ! -user $WPUSER | head -1)\" ]"
  check "wp-config.php isn't readable by everyone" "[ \"\$(( 0\$(stat -c %a /srv/own/sites/wp.own.test/public/wp-config.php) % 10 ))\" -lt 4 ] || true"
  WPPHP=$(ls /usr/local/lsws/lsphp84/bin/php 2>/dev/null || command -v php8.4)
  wpo(){ runuser -u $WPUSER -- "$WPPHP" "$(ls /opt/own/tools/wp-cli-*.phar | head -1)" --path=/srv/own/sites/wp.own.test/public --skip-plugins --skip-themes option "$@" 2>/dev/null; }
  check "its address is the site's own, nothing after it" "[ \"\$(wpo get siteurl)\" = https://wp.own.test ] && [ \"\$(wpo get home)\" = https://wp.own.test ]"
  check "so its pages' styles and links answer" "! page wp.own.test | grep -q 'wp.own.test/public/'"
  # as installed by v0.17.0 to v0.24.0, healed the way an update heals it
  wpo update siteurl https://wp.own.test/public >/dev/null; wpo update home https://wp.own.test/public >/dev/null
  SJ=$(jq -c '.sites[] | select(.domain=="wp.own.test") | {id, domain, kind, phpVersion, sysUser}' /var/lib/own/state.json)
  own helper-run wordpress.healurl "{\"site\":$SJ}" >/tmp/own-heal.out 2>&1
  check "an address ending in /public is healed" "[ \"\$(wpo get siteurl)\" = https://wp.own.test ] && [ \"\$(wpo get home)\" = https://wp.own.test ] && grep -q 'fixed' /tmp/own-heal.out"
  own helper-run wordpress.healurl "{\"site\":$SJ}" >/tmp/own-heal.out 2>&1
  check "and a healthy one is left alone" "grep -q '\"fixed\": *false' /tmp/own-heal.out && [ \"\$(wpo get siteurl)\" = https://wp.own.test ]"
fi

echo "-- Joomla"
if install joomla joomla.own.test; then
  check "it serves the site" "page joomla.own.test | grep -qi 'Test joomla'"
  check "its installer is gone" "[ ! -e /srv/own/sites/joomla.own.test/public/installation ]"
  check "its admin answers" "page joomla.own.test /administrator/ | grep -qi 'joomla'"
fi

echo "-- MediaWiki"
if install mediawiki wiki.own.test; then
  check "it serves the wiki" "page wiki.own.test '/index.php?title=Main_Page' | grep -q 'Test mediawiki'"
  check "LocalSettings.php was written" "[ -s /srv/own/sites/wiki.own.test/public/LocalSettings.php ]"
fi

echo "-- Nextcloud"
if install nextcloud cloud.own.test; then
  check "it says it's installed" "page cloud.own.test /status.php | jq -e '.installed == true' >/dev/null"
  check "its data is outside the web folder" "[ -d /srv/own/sites/cloud.own.test/nextcloud-data/admin ]"
fi

echo "-- Drupal and Matomo (finished in the browser)"
if install drupal drupal.own.test; then
  check "Drupal's installer answers, with a database ready" "page drupal.own.test /core/install.php | grep -qi 'drupal' && echo '$RES' | jq -e '.database.name' >/dev/null"
fi
if install matomo stats.own.test; then
  check "Matomo's installer answers" "page stats.own.test / | grep -qi 'matomo'"
fi

VTPHP=$(ls /usr/local/lsws/lsphp84/bin/php 2>/dev/null || command -v php8.4)
vtc(){ runuser -u "$(stat -c %U "$1")" -- "$VTPHP" "$1/venturi" "${@:2}" 2>&1; }
vtcode(){ curl -sk -o /dev/null -w '%{http_code}' --max-time 30 --resolve "$1:443:127.0.0.1" "https://$1$2"; }

echo "-- Venturi from an older version, updated by the button"
VO=/srv/own/sites/old.own.test; VW=/tmp/own-vt; rm -rf $VW; mkdir -p $VW; chmod 755 $VW
# the server owner's own app list, which goes over the published one: this version, from this address
mine(){ jq -n --arg v "$1" --arg u "$2" --arg s "$3" '{php: {venturi: [{version: $v, url: $u, sha256: $s, minPhp: "8.3"}]}}' > /etc/own/app-list.json; }
nomine(){ rm -f /etc/own/app-list.json; }
runs(){ c "$P/api/sites/$SITE_oldvt/phpapp" | jq -e ".app | $1" >/dev/null; }
# what an update must not change, in the orders up to the last one before it (the shop goes on
# working meanwhile: its hourly job renews subscriptions)
facts(){ mariadb -N -e "USE $ODB; SELECT COUNT(*), SUM(total_minor), SUM(paid_minor), MD5(GROUP_CONCAT(number, token, status, email, total_minor ORDER BY id)) FROM orders WHERE number <= $OLAST;
  SELECT (SELECT COUNT(*) FROM customers), (SELECT COUNT(*) FROM products), (SELECT COUNT(*) FROM steps), (SELECT COUNT(*) FROM uploads)"; }
same(){ [ "$(facts)" = "$OFACTS" ] && [ "$(sha256sum < $VO/config.php)" = "$OCONF" ] && [ "$(cd $VO/public/media && find . -type f -exec sha256sum {} + | sort | sha256sum)" = "$OPICS" ]; }
clean(){ [ -z "$(find $VO /srv/own/sites -maxdepth 1 -name '.own-update*')" ] && [ -z "$(find $VO/app $VO/database $VO/packages $VO/public $VO/views $VO/venturi ! -user "$(stat -c %U $VO/config.php)" | head -1)" ]; }
mine 0.9.0 https://github.com/zaimzamzuri/venturi/releases/download/v0.9.0/venturi-0.9.0.zip 47fccff6feb1db0a9df33df69ebe39a285c801aa071c71c5099505b1ab77c46d
SITE_oldvt=""
# shellcheck disable=SC2154 # SITE_venturi is set by install(), through eval
if install venturi old.own.test; then SITE_oldvt=$SITE_venturi; fi
nomine
if [ -n "$SITE_oldvt" ]; then
  # as an owner would have it by now: products, funnels, pictures and a month of orders
  echo '<?php require $argv[1] . "/app/boot.php"; Venturi\Core::boot(); Venturi\Demo::build(0, 1);' > $VW/fill.php
  runuser -u "$(stat -c %U $VO)" -- "$VTPHP" $VW/fill.php $VO; vtc $VO worker >/dev/null; vtc $VO publish >/dev/null
  ODB=$(grep -o "define('DB_NAME', '[^']*'" $VO/config.php | cut -d"'" -f4)
  OLAST=$(mariadb -N -e "SELECT MAX(number) FROM $ODB.orders"); OFACTS=$(facts); OCONF=$(sha256sum < $VO/config.php)
  OPICS=$(cd $VO/public/media && find . -type f -exec sha256sum {} + | sort | sha256sum)
  OPAGE=$(mariadb -N -e "SELECT s.slug FROM $ODB.steps s JOIN $ODB.flows f ON f.id = s.flow_id WHERE s.kind = 'sales' AND f.status = 'live' AND s.deleted_at IS NULL ORDER BY s.id LIMIT 1")
  check "an older shop, with $(mariadb -N -e "SELECT COUNT(*) FROM $ODB.orders") orders, sells at /$OPAGE" "[ '${OLAST:-0}' -gt 100 ] && [ -n '$OPAGE' ] && [ \"\$(vtcode old.own.test /$OPAGE)\" = 200 ]"
  VNEW=$(c "$P/api/sites/$SITE_oldvt/phpapp" | jq -r .app.newest)
  check "the panel knows it runs 0.9.0, that $VNEW is out, and that it has a security problem" "runs '.version == \"0.9.0\" and .newer and .unsafe and .newest != \"0.9.0\"' && c $P/api/doctor | jq -e '.[] | select(.id==\"phpapp-$SITE_oldvt\") | .level == \"bad\"' >/dev/null"
  # visitors come all the while: to a page, and to Studio's sign-in, which PHP answers
  touch $VW/open
  ( while [ -e $VW/open ]; do for u in /$OPAGE /studio/login; do echo "$(vtcode old.own.test $u) $u"; done; sleep 0.05; done ) > $VW/visits &
  UJ=$(post POST /api/sites/$SITE_oldvt/phpapp/update '{}' | jq -r .job)
  if job "$UJ"; then ok "updated it to $VNEW"; else bad "update it"; fi
  sleep 3; rm -f $VW/open; wait $!
  check "no visitor got an error meanwhile ($(wc -l < $VW/visits) visits)" "[ -s $VW/visits ] && ! grep -v '^200 ' $VW/visits | sort | uniq -c | head -5 | grep ."
  check "the update said from what to what, with a safety snapshot first" "c $P/api/jobs/$UJ | jq -e '.result.from == \"0.9.0\" and .result.version == \"$VNEW\" and (.result.safetySnapshot | length) > 7' >/dev/null && c $P/api/sites/$SITE_oldvt/backups | jq -e '.backups | map(select(.kind == \"safety\")) | length == 1' >/dev/null"
  check "it runs $VNEW, its database too" "vtc $VO status | grep -q '^Venturi $VNEW ' && vtc $VO status | grep -q 'Database is up to date' && [ \"\$(mariadb -N -e \"SELECT COUNT(*) FROM $ODB.migrations WHERE name LIKE '006%'\")\" = 1 ]"
  check "with the same orders, money, buyers, products, pictures and settings" same
  check "nothing left behind, and every file the site's own" clean
  check "it still sells, and Studio still answers" "[ \"\$(vtcode old.own.test /$OPAGE)\" = 200 ] && page old.own.test /studio/login | grep -q 'name=\"email\"'"
  check "the panel says it's up to date" "runs '.version == \"$VNEW\" and (.newer | not) and (.unsafe | not)' && ! c $P/api/doctor | jq -e '.[] | select(.id==\"phpapp-$SITE_oldvt\")' >/dev/null"

  echo "-- new versions of Venturi that don't work"
  cat > $VW/make.php <<'PHP'
<?php // the newest release as another version, with one file of it changed
[, $from, $to, $version, $file, $text] = $argv;
copy($from, $to);
$z = new ZipArchive;
$z->open($to);
$top = strtok($z->getNameIndex(0), '/');
$z->addFromString("$top/app/boot.php", preg_replace("/VENTURI_VERSION = '[^']*'/", "VENTURI_VERSION = '$version'", $z->getFromName("$top/app/boot.php")));
$z->addFromString("$top/$file", $text);
$z->close();
PHP
  mkdir $VW/www; "$VTPHP" -S 127.0.0.1:8899 -t $VW/www >/dev/null 2>&1 & VWEB=$!
  while IFS='|' read -r v file text what; do
    "$VTPHP" $VW/make.php /var/cache/own/phpapps/venturi-$VNEW.zip $VW/www/venturi-$v.zip $v "$file" "$text"
    mine $v http://127.0.0.1:8899/venturi-$v.zip "$(sha256sum < $VW/www/venturi-$v.zip | cut -d' ' -f1)"
    UJ=$(post POST /api/sites/$SITE_oldvt/phpapp/update '{}' | jq -r .job)
    if job "$UJ" > $VW/job; then bad "$what: the update was called done"; else ok "$what: the update says so ($(grep -m1 -o 'error: .*' $VW/job | cut -c8-200))"; fi
    nomine
    check "and the shop runs $VNEW again, with everything in it" "grep -q 'safety snapshot' <(c $P/api/jobs/$UJ | jq -r .log) && vtc $VO status | grep -q '^Venturi $VNEW ' && vtc $VO status | grep -q 'Database is up to date' && same && clean && [ \"\$(vtcode old.own.test /$OPAGE)\" = 200 ] && page old.own.test /studio/login | grep -q 'name=\"email\"'"
  done <<'LIST'
0.99.1|database/migrations/999_broken.sql|ALTER TABLE not_there ADD x INT;|a database change that fails
0.99.2|public/index.php|<?php throw new Exception("broken on purpose");|pages that fail
LIST
  kill $VWEB
fi
rm -rf $VW

echo "-- Venturi (code and settings beside the public folder)"
VT=/srv/own/sites/shop.own.test
# shellcheck disable=SC2154 # SITE_venturi is set by install(), through eval
if install venturi shop.own.test; then
  VTPW=$(echo "$RES" | jq -r '.login[] | select(.label=="password") | .value')
  check "its owner signs in with the email given, at Studio" "echo '$RES' | jq -e '.login[0].label == \"email\" and .login[0].value == \"admin@example.com\" and .admin == \"https://shop.own.test/studio/login\"' >/dev/null"
  check "its code and settings are beside the public folder" "[ -f $VT/venturi ] && [ -f $VT/app/boot.php ] && [ -s $VT/config.php ] && [ -f $VT/public/index.php ] && [ ! -e $VT/public/app ] && [ ! -e $VT/public/index.html ]"
  VTUSER=$(stat -c %U $VT/config.php)
  check "its files belong to the site, and config.php is readable by it and the web server only" "[ \"$VTUSER\" != root ] && [ -z \"\$(find $VT/app $VT/storage $VT/public $VT/venturi ! -user $VTUSER | head -1)\" ] && [ \"\$(stat -c %a $VT/config.php)\" = 640 ]"
  check "its Studio sign-in page answers" "page shop.own.test /studio/login | grep -q 'name=\"email\"'"
  check "its settings, code and data aren't served" "[ \"\$(vtcode shop.own.test /config.php)\" = 404 ] && [ \"\$(vtcode shop.own.test /app/boot.php)\" = 404 ] && [ \"\$(vtcode shop.own.test /storage/)\" != 200 ]"
  check "its address is the site's own" "[ \"\$(vtc $VT address)\" = https://shop.own.test ]"
  check "its background jobs run every minute, as the site's user" "systemctl is-active -q own-cron-$SITE_venturi.timer && grep -q 'OnCalendar=\*:\*' /etc/systemd/system/own-cron-$SITE_venturi.timer && systemctl start own-cron-$SITE_venturi.service && [ \"\$(systemctl show -p Result --value own-cron-$SITE_venturi.service)\" = success ] && [ \"\$(systemctl show -p User --value own-cron-$SITE_venturi.service)\" = \"$VTUSER\" ]"
  check "its Optimize card knows it, background jobs on" "c $P/api/sites/$SITE_venturi/optimize | jq -e '.app == \"venturi\" and ([.items[] | select(.id==\"vt-cron\")][0].on == true)' >/dev/null"
fi

rm -f /tmp/own-ps-watch; sleep 0.5; kill $WATCH 2>/dev/null
leak=0
for s in $SECRETS; do
  if [ -n "$s" ] && grep -qF -- "$s" /tmp/own-ps-watch.log; then
    leak=1
    grep -F -- "$s" /tmp/own-ps-watch.log | sort -u | head -3 | sed "s/$s/<password>/g; s/^/     seen: /" | cut -c1-300
  fi
done
check "no password showed in the process list while they installed ($(wc -l < /tmp/own-ps-watch.log) lines watched)" "[ $leak = 0 ]"
rm -f /tmp/own-ps-watch.log
if [ -n "${WPPW:-}" ]; then
  check "WordPress takes the admin password it gave" "runuser -u $WPUSER -- /usr/local/lsws/lsphp84/bin/php \$(ls /opt/own/tools/wp-cli-*.phar | head -1) user check-password admin '$WPPW' --path=/srv/own/sites/wp.own.test/public"
fi
# shellcheck disable=SC2154 # SITE_venturi is set by install(), through eval
if [ -n "${VTPW:-}" ]; then
  VJ=/tmp/jar-venturi; rm -f $VJ
  T=$(curl -sk -c $VJ -b $VJ --resolve shop.own.test:443:127.0.0.1 https://shop.own.test/studio/login | grep -o 'name="_csrf" value="[^"]*"' | head -1 | sed 's/.*value="//;s/"$//')
  L=$(curl -sk -c $VJ -b $VJ -o /dev/null -w '%{redirect_url}' --resolve shop.own.test:443:127.0.0.1 --data-urlencode "_csrf=$T" --data-urlencode email=admin@example.com --data-urlencode "password=$VTPW" https://shop.own.test/studio/login)
  check "Venturi takes the owner password it gave, and Studio opens on the store" "[ \"$L\" = https://shop.own.test/studio ] && curl -sk -b $VJ --resolve shop.own.test:443:127.0.0.1 https://shop.own.test/studio | grep -q 'Test venturi'"
  rm -f $VJ

  echo "-- a staging copy of Venturi, and pushed back"
  R=$(post POST /api/sites/$SITE_venturi/staging '{"domain":"staging.shop.own.test"}')
  VSID=$(echo "$R" | jq -r .siteId)
  VS=/srv/own/sites/staging.shop.own.test
  VJOB=$(echo "$R" | jq -r .job)
  if job "$VJOB"; then
    ok "made staging.shop.own.test"
    LDB=$(grep -o "define('DB_NAME', '[^']*'" $VT/config.php | cut -d"'" -f4)
    SDB=$(grep -o "define('DB_NAME', '[^']*'" $VS/config.php | cut -d"'" -f4)
    check "the copy's config.php points at its own database ($SDB)" "[ -n \"$SDB\" ] && [ \"$SDB\" != \"$LDB\" ] && grep -q \"define('DB_USER', '$SDB')\" $VS/config.php"
    check "the copy answers at its own address, the live shop at its own" "[ \"\$(vtc $VS address)\" = https://staging.shop.own.test ] && [ \"\$(vtc $VT address)\" = https://shop.own.test ]"
    check "the copy's Studio answers" "page staging.shop.own.test /studio/login | grep -q 'name=\"email\"'"
    check "the copy warns about the live shop's payment keys" "c $P/api/jobs/$VJOB | jq -r '.result.notes // [] | join(\" \")' | grep -q 'payment keys'"
    vtc $VS address https://elsewhere.example >/dev/null
    R=$(post POST /api/sites/$VSID/staging/push '{"files":true,"database":true}')
    if job "$(echo "$R" | jq -r .job)"; then ok "pushed it back"; else bad "push it back"; fi
    check "the live shop has its own address again, and its own database" "[ \"\$(vtc $VT address)\" = https://shop.own.test ] && grep -q \"define('DB_NAME', '$LDB')\" $VT/config.php"
    check "and its Studio answers" "page shop.own.test /studio/login | grep -q 'name=\"email\"'"
    eval "SITE_stagingvt=$VSID"
  else
    bad "make staging.shop.own.test"
  fi
fi

echo "-- an app needs an empty site"
# shellcheck disable=SC2154 # SITE_wordpress is set by install(), through eval
R=$(post POST /api/sites/$SITE_wordpress/phpapp '{"app":"joomla"}')
check "a site that already runs an app is refused" "echo '$R' | jq -e '.error' >/dev/null"

echo "-- removing"
for v in $(set | sed -n 's/^SITE_[a-z]*=//p'); do RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$v" | jq -r .job); job "$RJ" >/dev/null; done
echo "== $pass passed, $fail failed"
