#!/bin/bash
# Import from cPanel. A backup in cPanel's own layout (cpmove-acme) is made
# here: a main domain on PHP 8.3 with www, an addon domain on PHP 5.6, a
# database dumped as cPanel does, its user's grant with the hash of a
# password only wp-config.php knows, and two mailboxes. After importing, the
# main site's page must read the database through wp-config.php, which
# proves the files, the data and the password came over. Archives that
# aren't cPanel backups, or reach outside their folder, are refused.
# Run after e2e.sh.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-cpanel; rm -f $J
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
upload(){ c -X POST -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/octet-stream' --data-binary "@$1" "$P/api/import/cpanel"; }
via(){ curl -s -H "Host: $1" "http://127.0.0.1$2"; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- a cPanel account backup"
command -v openssl >/dev/null || DEBIAN_FRONTEND=noninteractive apt-get install -y -q openssl >/dev/null 2>&1
D=/tmp/own-test-cpanel; rm -rf $D
A=$D/cpmove-acme
mkdir -p $A/userdata $A/mysql $A/homedir/public_html $A/homedir/shop.example.test $A/homedir/etc/acme.example.test
DBPW="cpanel-pass-$RANDOM$RANDOM"
HASH="*$(printf '%s' "$DBPW" | openssl sha1 -binary | openssl sha1 -hex | awk '{print toupper($NF)}')"
MARK="from-cpanel-$RANDOM"
cat > $A/userdata/main <<'EOF'
---
addon_domains:
  shop.example.test: shop.acme.example.test
main_domain: acme.example.test
parked_domains: []
sub_domains:
  - shop.acme.example.test
EOF
cat > $A/userdata/acme.example.test <<'EOF'
---
documentroot: /home/acme/public_html
homedir: /home/acme
phpversion: ea-php83
serveralias: www.acme.example.test mail.acme.example.test
servername: acme.example.test
user: acme
EOF
printf -- '---\ndocumentroot: /home/acme/shop.example.test\nphpversion: ea-php56\nserveralias: www.shop.acme.example.test\n' > $A/userdata/shop.acme.example.test
printf "GRANT USAGE ON *.* TO 'acme_wp'@'localhost' IDENTIFIED BY PASSWORD '%s';\nGRANT ALL PRIVILEGES ON \`acme\\\\_wp\`.* TO 'acme_wp'@'localhost';\n" "$HASH" > $A/mysql.sql
printf "CREATE TABLE marker (v VARCHAR(60));\nINSERT INTO marker VALUES ('%s');\n" "$MARK" > $A/mysql/acme_wp.sql
printf "<?php\ndefine('DB_NAME', 'acme_wp');\ndefine('DB_USER', 'acme_wp');\ndefine('DB_PASSWORD', '%s');\n" "$DBPW" > $A/homedir/public_html/wp-config.php
cat > $A/homedir/public_html/check.php <<'PHP'
<?php
require __DIR__ . '/wp-config.php';
$db = new mysqli('localhost', DB_USER, DB_PASSWORD, DB_NAME);
echo $db->query('SELECT v FROM marker')->fetch_row()[0];
PHP
echo "the shop" > $A/homedir/shop.example.test/index.html
printf 'info:x:1:1::/home/acme/mail/acme.example.test/info:/bin/false\nsales:x:1:1::/home/acme/mail/acme.example.test/sales:/bin/false\n' > $A/homedir/etc/acme.example.test/passwd
chmod 600 $A/homedir/public_html/wp-config.php # as cPanel would leave it
tar -czf $D/cpmove-acme.tar.gz -C $D cpmove-acme
check "the backup grant holds only the password's hash" "grep -q 'IDENTIFIED BY PASSWORD' $A/mysql.sql && ! grep -q '$DBPW' $A/mysql.sql"

echo "-- archives that aren't safe or aren't cPanel's"
echo escape > $D/escape.txt
tar --absolute-names -czf $D/bad.tar.gz $D/escape.txt 2>/dev/null
# refused(FILE): the reason an upload's inspection was refused, or "" if it wasn't.
refused(){
  local id jid
  id=$(upload "$1" | jq -r .id)
  jid=$(post POST "/api/import/cpanel/$id/inspect" '{}' | jq -r .job)
  job "$jid" >/dev/null
  c "$P/api/jobs/$jid" | jq -r '.error // ""'
  post DELETE "/api/import/cpanel/$id" '{}' >/dev/null
}
# shellcheck disable=SC2034 # WHY is read inside the checks below
WHY=$(refused $D/bad.tar.gz)
check "an archive with a path outside its folder isn't opened" "echo \"\$WHY\" | grep -q 'leaves its folder' && ! ls -d /var/lib/own-import/*/x/tmp >/dev/null 2>&1"
mkdir -p $D/notcp/stuff && echo hi > $D/notcp/stuff/a.txt && tar -czf $D/notcp.tar.gz -C $D/notcp stuff
# shellcheck disable=SC2034
WHY=$(refused $D/notcp.tar.gz)
check "an archive that isn't a cPanel backup is refused" "echo \"\$WHY\" | grep -q \"isn't a cPanel account backup\""

echo "-- importing"
UP=$(upload $D/cpmove-acme.tar.gz)
ID=$(echo "$UP" | jq -r .id)
check "uploaded ($(echo "$UP" | jq -r .bytes) bytes)" "[ -n \"$ID\" ] && [ \"$ID\" != null ]"
IJ=$(post POST "/api/import/cpanel/$ID/inspect" '{}' | jq -r .job)
if job "$IJ"; then ok "looked inside"; else bad "inspect"; fi
PLAN=$(c "$P/api/jobs/$IJ" | jq -c .result)
check "it found both domains (the addon, not its hidden subdomain)" "echo '$PLAN' | jq -e '[.domains[].name] | sort == [\"acme.example.test\", \"shop.example.test\"]' >/dev/null"
check "the main site keeps PHP 8.3; the PHP 5.6 one gets the default" \
  "echo '$PLAN' | jq -e '(.domains[] | select(.name==\"acme.example.test\") | .php == \"8.3\") and (.domains[] | select(.name==\"shop.example.test\") | .php != \"5.6\")' >/dev/null"
check "it found the database, used by the main site" "echo '$PLAN' | jq -e '.account.databases == [\"acme_wp\"] and .dbSites.acme_wp == \"acme.example.test\"' >/dev/null"
check "it counted the 2 email accounts it won't bring over" "echo '$PLAN' | jq -e '.account.mailboxes == 2' >/dev/null"
check "password hashes aren't sent to the browser" "! echo '$PLAN' | grep -q '$HASH'"
RJ=$(post POST "/api/import/cpanel/$ID/run" '{"domains":["acme.example.test","shop.example.test"],"databases":["acme_wp"]}' | jq -r .job)
if job "$RJ"; then ok "imported"; else bad "import"; fi
check "the main site reads its database through wp-config.php: files, data and password came over" "[ \"\$(via acme.example.test /check.php)\" = '$MARK' ]"
check "with www too" "[ \"\$(via www.acme.example.test /check.php)\" = '$MARK' ]"
check "the addon domain serves its own files" "[ \"\$(via shop.example.test /)\" = 'the shop' ]"
SITE=$(jq -r '.sites[] | select(.domain=="acme.example.test") | .id' /var/lib/own/state.json)
check "the files belong to the new site's user, readable by the web server only" \
  "[ \"\$(stat -c %U /srv/own/sites/acme.example.test/public/check.php)\" = own_$SITE ] && [ \"\$(stat -c %a /srv/own/sites/acme.example.test/public/wp-config.php | cut -c3)\" = 0 ]"
check "the database belongs to that site in the panel" "jq -e --arg s $SITE '.databases[] | select(.name==\"acme_wp\") | .siteId == \$s' /var/lib/own/state.json >/dev/null"
check "the new site runs PHP 8.3" "jq -e '.sites[] | select(.domain==\"acme.example.test\") | .phpVersion == \"8.3\"' /var/lib/own/state.json >/dev/null"
check "the upload and the unpacked copy are gone" "[ ! -e /var/lib/own-import/$ID ] && [ ! -e /var/lib/own/uploads/$ID.tar.gz ]"
check "the import is in the activity log" "grep -q '\"import.site\"' /var/lib/own/audit.log && grep -q '\"import.database\"' /var/lib/own/audit.log"
ID2=$(upload $D/cpmove-acme.tar.gz | jq -r .id)
job "$(post POST "/api/import/cpanel/$ID2/inspect" '{}' | jq -r .job)" >/dev/null
if ! job "$(post POST "/api/import/cpanel/$ID2/run" '{"databases":["acme_wp"]}' | jq -r .job)" >/dev/null; then
  ok "importing the same database again is refused"; else bad "the same database was imported twice"; fi
check "and the database still holds its data" "[ \"\$(via acme.example.test /check.php)\" = '$MARK' ]"
post DELETE "/api/import/cpanel/$ID2" '{}' >/dev/null
echo "== $pass passed, $fail failed"
