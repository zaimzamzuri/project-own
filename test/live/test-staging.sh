#!/bin/bash
# Staging copies through the API: a WordPress site copied to a staging
# domain (its files as the copy's own user, links into its folder pointed at
# the copy, a link to /etc/shadow kept a link; its database copied, its
# address changed inside it, search engines asked to stay away; its keys
# kept its own), changed, and pushed back (the live site's address, search
# engine setting and keys kept, a safety snapshot first); a push that fails
# halfway put back; and a PHP site on PostgreSQL whose .env follows its
# copy, with only its database pushed back. Run after e2e.sh.
set -u
export LC_ALL=C
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-staging; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  for _ in $(seq 1 900); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -2 | sed 's/^/     | /'
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
page(){ curl -sk --resolve "$1:443:127.0.0.1" "https://$1${2:-/}"; }
code(){ curl -sk -o /dev/null -w '%{http_code}' --resolve "$1:443:127.0.0.1" "https://$1${2:-/}"; }
R0=/srv/own/sites
PHP=$(ls /usr/local/lsws/lsphp84/bin/php 2>/dev/null || command -v php8.4)
wp(){ local d=$1; shift; runuser -u "$(stat -c %U $R0/$d)" -- "$PHP" "$(ls /opt/own/tools/wp-cli-*.phar | head -1)" --path=$R0/$d/public --skip-plugins --skip-themes "$@" 2>/dev/null; }
wpdb(){ grep -o "define( *'DB_NAME', *'[^']*'" "$R0/$1/public/wp-config.php" | cut -d"'" -f4; }
wppw(){ grep -o "define( *'DB_PASSWORD', *'[^']*'" "$R0/$1/public/wp-config.php" | cut -d"'" -f4; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

LIVE=stg.own.test; STG=staging.stg.own.test
# what a run cut short left: copies first, then their live sites
for d in $STG staging.pgstg.own.test $LIVE pgstg.own.test; do
  for id in $(jq -r --arg d "$d" '.sites[] | select(.domain==$d) | .id' /var/lib/own/state.json); do
    c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$id" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$id" >/dev/null
  done
done
echo "-- a WordPress site"
R=$(post POST /api/sites "{\"domain\":\"$LIVE\",\"kind\":\"php\",\"phpVersion\":\"8.4\"}")
LID=$(echo "$R" | jq -r .siteId)
job "$(echo "$R" | jq -r .job)" >/dev/null
R=$(post POST /api/sites/$LID/phpapp '{"app":"wordpress","title":"Live blog","email":"admin@example.com"}')
if job "$(echo "$R" | jq -r .job)"; then ok "WordPress on $LIVE"; else bad "install WordPress on $LIVE"; fi
LU=$(stat -c %U $R0/$LIVE)
wp $LIVE post create --post_title='A post on live' --post_status=publish >/dev/null
wp $LIVE option update blog_public 1 >/dev/null
runuser -u $LU -- ln -s $R0/$LIVE/public $R0/$LIVE/current-link
runuser -u $LU -- ln -s /etc/shadow $R0/$LIVE/public/shadow-link
runuser -u $LU -- mkdir -p $R0/$LIVE/.ssh
runuser -u $LU -- sh -c "echo live-key > $R0/$LIVE/.ssh/authorized_keys"
LDB=$(wpdb $LIVE); LPW=$(wppw $LIVE)
check "it serves its post" "page $LIVE | grep -q 'A post on live'"

echo "-- a staging copy"
R=$(post POST /api/sites/$LID/staging "{\"domain\":\"$STG\"}")
SJOB=$(echo "$R" | jq -r .job); SID=$(echo "$R" | jq -r .siteId)
if job "$SJOB"; then ok "made $STG"; else bad "make $STG"; fi
SU=$(stat -c %U $R0/$STG 2>/dev/null)
SDB=$(wpdb $STG)
check "it serves the post, at its own address" "[ \"\$(code $STG)\" = 200 ] && page $STG | grep -q 'A post on live'"
check "WordPress's address in the copy's database is the copy's" "[ \"\$(wp $STG option get siteurl)\" = https://$STG ] && [ \"\$(wp $STG option get home)\" = https://$STG ]"
check "the live site's is still its own" "[ \"\$(wp $LIVE option get siteurl)\" = https://$LIVE ]"
check "the copy asks search engines to stay away, the live site doesn't" "[ \"\$(wp $STG option get blog_public)\" = 0 ] && [ \"\$(wp $LIVE option get blog_public)\" = 1 ]"
check "the copy has its own database ($SDB), noted as a copy of $LDB" "[ -n \"$SDB\" ] && [ \"$SDB\" != \"$LDB\" ] && c $P/api/databases | jq -e '.[] | select(.name==\"$SDB\" and .copyOf==\"$LDB\" and .siteId==\"$SID\")' >/dev/null"
check "its wp-config.php's password reaches it, the live one's doesn't" "mariadb -N -u $SDB -p\"\$(wppw $STG)\" $SDB -e 'SELECT 1' 2>/dev/null | grep -qx 1 && ! mariadb -N -u $LDB -p\"$LPW\" $SDB -e 'SELECT 1' 2>/dev/null"
check "its files belong to its own user ($SU), with the web server's group" "[ -n \"$SU\" ] && [ \"$SU\" != \"$LU\" ] && [ -z \"\$(find $R0/$STG -path $R0/$STG/logs -prune -o ! -user $SU -print | head -1)\" ] && [ \"\$(stat -c %G $R0/$STG/public/index.php)\" = \"\$(stat -c %G $R0/$LIVE/public/index.php)\" ]"
check "a link into the live folder now points into the copy's" "[ \"\$(readlink $R0/$STG/current-link)\" = $R0/$STG/public ]"
check "a link to /etc/shadow stayed a link, and serves nothing" "[ -L $R0/$STG/public/shadow-link ] && ! page $STG /shadow-link | grep -q 'root:'"
check "the live site's keys stayed its own" "[ ! -e $R0/$STG/.ssh/authorized_keys ]"
check "the copy isn't backed up on a schedule" "[ \"\$(c $P/api/sites/$SID | jq -r .plan.schedule)\" = off ]"
check "the live site says it has the copy" "c $P/api/sites/$LID | jq -e '.staging.copies[0].domain == \"$STG\"' >/dev/null"
check "a copy of a copy is refused" "[ \"\$(c -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -H \"X-CSRF-Token: $CSRF\" $P/api/sites/$SID/staging -d '{}')\" = 400 ]"

echo "-- pushed back"
wp $STG post create --post_title='Made on staging' --post_status=publish >/dev/null
wp $STG option update blogname 'Staged title' >/dev/null
runuser -u $SU -- sh -c "echo new > $R0/$STG/public/new-page.html"
R=$(post POST /api/sites/$SID/staging/push '{"files":true,"database":true}')
if job "$(echo "$R" | jq -r .job)"; then ok "pushed $STG to $LIVE"; else bad "push $STG to $LIVE"; fi
check "the live site shows the copy's changes" "page $LIVE | grep -q 'Made on staging' && page $LIVE | grep -q 'Staged title'"
check "with its own address, everywhere in its database" "[ \"\$(wp $LIVE option get siteurl)\" = https://$LIVE ] && [ \"\$(mariadb -N $LDB -e \"SELECT COUNT(*) FROM wp_options WHERE option_value LIKE '%$STG%'\")\" = 0 ]"
check "and its own search engine setting" "[ \"\$(wp $LIVE option get blog_public)\" = 1 ]"
check "its wp-config.php points at its own database again" "[ \"\$(wpdb $LIVE)\" = $LDB ]"
check "the new file is there, the live site's own" "[ \"\$(stat -c %U $R0/$LIVE/public/new-page.html)\" = $LU ]"
check "its link points into its own folder" "[ \"\$(readlink $R0/$LIVE/current-link)\" = $R0/$LIVE/public ]"
check "its keys are still its own" "grep -qx live-key $R0/$LIVE/.ssh/authorized_keys"
check "a safety snapshot of it came first" "c $P/api/sites/$LID/backups | jq -e '[.backups[] | select(.kind==\"safety\")] | length >= 1' >/dev/null"
check "it's in the activity log" "grep -q '\"staging.push\"' /var/lib/own/audit.log"

echo "-- a push that fails halfway is put back"
runuser -u $SU -- sh -c "echo later > $R0/$STG/public/after-break.html"
mariadb -e "DROP DATABASE \`$SDB\`"
R=$(post POST /api/sites/$SID/staging/push '{"files":true,"database":true}')
if job "$(echo "$R" | jq -r .job)"; then bad "a push with its database gone went through"; else ok "a push whose database is gone fails"; fi
check "the live site's files are as they were" "[ ! -e $R0/$LIVE/public/after-break.html ] && [ -e $R0/$LIVE/public/new-page.html ]"
check "and it still serves" "page $LIVE | grep -q 'Made on staging'"

echo "-- a PHP site on PostgreSQL, with a .env"
R=$(post POST /api/sites '{"domain":"pgstg.own.test","kind":"php","phpVersion":"8.4","database":true,"databaseEngine":"postgresql"}')
PID=$(echo "$R" | jq -r .siteId); PJOB=$(echo "$R" | jq -r .job)
job "$PJOB" >/dev/null
PDB=$(c "$P/api/jobs/$PJOB" | jq -r .result.database.name); PPW=$(c "$P/api/jobs/$PJOB" | jq -r .result.database.password)
PU=$(stat -c %U $R0/pgstg.own.test)
runuser -u $PU -- sh -c "printf 'APP_URL=https://pgstg.own.test\nDB_CONNECTION=pgsql\nDB_DATABASE=$PDB\nDB_USERNAME=$PDB\nDB_PASSWORD=$PPW\n' > $R0/pgstg.own.test/.env"
PGPASSWORD=$PPW psql -X -qtA -h 127.0.0.1 -U $PDB -d $PDB -c "CREATE TABLE notes (t text); INSERT INTO notes VALUES ('live row');" >/dev/null
R=$(post POST /api/sites/$PID/staging '{}')
if job "$(echo "$R" | jq -r .job)"; then ok "made staging.pgstg.own.test (its default name)"; else bad "make staging.pgstg.own.test"; fi
PSID=$(echo "$R" | jq -r .siteId)
E=$R0/staging.pgstg.own.test/.env
QDB=$(grep '^DB_DATABASE=' $E | cut -d= -f2)
check "its .env points at its own database, and its own address" "[ -n \"$QDB\" ] && [ \"$QDB\" != $PDB ] && grep -qx \"DB_USERNAME=$QDB\" $E && grep -qx 'APP_URL=https://staging.pgstg.own.test' $E"
check "with the same password, which its PostgreSQL user takes" "grep -qx \"DB_PASSWORD=$PPW\" $E && [ \"\$(PGPASSWORD=$PPW psql -X -qtA -h 127.0.0.1 -U $QDB -d $QDB -c 'SELECT t FROM notes')\" = 'live row' ]"
check "its tables are its user's" "[ \"\$(runuser -u postgres -- psql -X -qtA -d $QDB -c \"SELECT tableowner FROM pg_tables WHERE tablename='notes'\")\" = $QDB ]"
PGPASSWORD=$PPW psql -X -qtA -h 127.0.0.1 -U $QDB -d $QDB -c "UPDATE notes SET t='staged row'" >/dev/null
R=$(post POST /api/sites/$PSID/staging/push '{"database":true}')
if job "$(echo "$R" | jq -r .job)"; then ok "pushed only its database"; else bad "push only its database"; fi
check "the live database has the change, its tables still its own user's" "[ \"\$(PGPASSWORD=$PPW psql -X -qtA -h 127.0.0.1 -U $PDB -d $PDB -c 'SELECT t FROM notes')\" = 'staged row' ] && [ \"\$(runuser -u postgres -- psql -X -qtA -d $PDB -c \"SELECT tableowner FROM pg_tables WHERE tablename='notes'\")\" = $PDB ]"
check "and its .env wasn't touched" "grep -qx \"DB_DATABASE=$PDB\" $R0/pgstg.own.test/.env && grep -qx 'APP_URL=https://pgstg.own.test' $R0/pgstg.own.test/.env"

echo "-- removing"
for id in $SID $PSID $LID $PID; do c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$id" >/dev/null; c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$id" >/dev/null; done
check "the sites and their databases are gone" "[ ! -e $R0/$LIVE ] && [ ! -e $R0/$STG ] && ! mariadb -N -e 'SHOW DATABASES' | grep -qx $LDB && [ -z \"\$(runuser -u postgres -- psql -X -qtA -c \"SELECT 1 FROM pg_database WHERE datname IN ('$PDB','$QDB')\")\" ]"
echo "== $pass passed, $fail failed"
