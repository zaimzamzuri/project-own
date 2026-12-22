#!/bin/bash
# A site's database out and in, and its kept files, through the API (what
# OWN DevKit's Publish and database sync use): a .sql export; a dump loaded
# in its place, the database as it was kept first; a hostile dump (a shell
# command, another database) that runs as the site's user and can reach only
# its own database; and .env read and written as the site's user, even when
# someone swapped it for a link. Run after e2e.sh.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-dbsync; rm -f $J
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
upload(){ c -X POST -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/sql' --data-binary @"$2" "$P/api/databases/$1/import"; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- a site with its database"
R=$(post POST /api/sites '{"domain":"sync.own.test","kind":"php","phpVersion":"8.4","database":true}')
SID=$(echo "$R" | jq -r .siteId); JOB=$(echo "$R" | jq -r .job)
if job "$JOB"; then ok "made the site"; else bad "make the site"; fi
DB=$(c "$P/api/jobs/$JOB" | jq -r '.result.database.name')
DBPW=$(c "$P/api/jobs/$JOB" | jq -r '.result.database.password')
check "the job hands back its database and password ($DB)" "[ -n \"$DB\" ] && [ \"$DB\" != null ] && [ \${#DBPW} -ge 20 ]"
OWNER=$(stat -c %U /srv/own/sites/sync.own.test)
mariadb "$DB" -e "CREATE TABLE notes (id INT PRIMARY KEY, body TEXT); INSERT INTO notes VALUES (1, 'live data');"

echo "-- export"
c -o /tmp/dbsync-export.sql -D /tmp/dbsync-headers "$P/api/databases/$DB/export"
check "the export is a .sql download" "grep -qi 'content-disposition: attachment; filename=\"$DB.sql\"' /tmp/dbsync-headers"
check "with the table and its row" "grep -q 'CREATE TABLE .notes.' /tmp/dbsync-export.sql && grep -q \"live data\" /tmp/dbsync-export.sql"
check "nothing of it is left on the server" "[ -z \"\$(ls /var/lib/own/uploads/*.sql 2>/dev/null)\" ]"
check "it's in the activity log" "grep -q '\"db.export\"' /var/lib/own/audit.log"

echo "-- import"
cat > /tmp/dbsync-new.sql <<'EOF'
CREATE TABLE posts (id INT PRIMARY KEY, title TEXT);
INSERT INTO posts VALUES (1, 'from the upload');
CREATE TABLE words (word TEXT CHARACTER SET utf8mb4);
INSERT INTO words VALUES ('Größe 电脑 😀');
EOF
if job "$(upload "$DB" /tmp/dbsync-new.sql | jq -r .job)"; then ok "loaded a dump"; else bad "load a dump"; fi
check "the database now holds the dump" "mariadb -N \"$DB\" -e 'SELECT title FROM posts' | grep -qx 'from the upload'"
check "its letters outside English are right, though the file doesn't say it's UTF-8" "mariadb -N \"$DB\" -e 'SELECT HEX(word) FROM words' | grep -qx 4772C3B6C39F6520E794B5E8849120F09F9880"
check "and only the dump (it replaced the database)" "! mariadb -N \"$DB\" -e 'SHOW TABLES' | grep -qx notes"
KEPT=$(ls -t /var/backups/own/db-before-import/$DB-*.sql 2>/dev/null | head -1)
check "the database as it was is kept on the server, root only" "[ -n \"$KEPT\" ] && grep -q 'live data' \"$KEPT\" && [ \"\$(stat -c '%a %U' \"$KEPT\")\" = '600 root' ]"
check "no import account is left" "[ -z \"\$(mariadb -N -e \"SELECT user FROM mysql.user WHERE user LIKE 'own_imp_%'\")\" ]"
check "the site's own account still works" "mariadb -N -u \"$DB\" -p\"$DBPW\" \"$DB\" -e 'SELECT COUNT(*) FROM posts' 2>/dev/null | grep -qx 1"
check "it's in the activity log" "grep -q '\"db.import\"' /var/lib/own/audit.log"

echo "-- a hostile dump"
rm -f /tmp/own-dbsync-pwned
mariadb -e "DROP DATABASE IF EXISTS own_dbsync_other"
cat > /tmp/dbsync-evil.sql <<'EOF'
\! touch /tmp/own-dbsync-pwned
CREATE DATABASE own_dbsync_other;
EOF
if job "$(upload "$DB" /tmp/dbsync-evil.sql | jq -r .job)"; then bad "a dump that makes another database loaded"; else ok "a dump that reaches beyond its database is refused"; fi
check "its shell command ran as the site's user, never root" "[ ! -e /tmp/own-dbsync-pwned ] || [ \"\$(stat -c %U /tmp/own-dbsync-pwned)\" = \"$OWNER\" ]"
check "no other database was made" "! mariadb -N -e 'SHOW DATABASES' | grep -qx own_dbsync_other"
check "the database is as it was before the hostile dump" "mariadb -N \"$DB\" -e 'SELECT title FROM posts' | grep -qx 'from the upload'"
check "still no import account left" "[ -z \"\$(mariadb -N -e \"SELECT user FROM mysql.user WHERE user LIKE 'own_imp_%'\")\" ]"
check "three saved copies at most" "[ \$(ls /var/backups/own/db-before-import/$DB-*.sql | wc -l) -le 3 ]"
rm -f /tmp/own-dbsync-pwned

echo "-- kept files (.env)"
post PUT "/api/sites/$SID/deploy" '{"repo":"https://github.com/zaimzamzuri/project-own.git","branch":"main","webDir":"site","build":"","shared":[".env","storage"],"auto":false}' >/dev/null
check "before anything is written, .env isn't there" "c \"$P/api/sites/$SID/deploy/files?path=.env\" | jq -e '.exists == false' >/dev/null"
ENVTXT='APP_KEY=base64:abc$HOME"quote"\back
DB_PASSWORD=s3cr3t'
BODY=$(jq -n --arg c "$ENVTXT" '{path: ".env", content: $c}')
check "writing .env works before the first deploy" "post PUT \"/api/sites/$SID/deploy/files\" '$BODY' | jq -e '.ok' >/dev/null"
check "it reads back exactly as written" "[ \"\$(c \"$P/api/sites/$SID/deploy/files?path=.env\" | jq -r .content)\" = \"\$ENVTXT\" ]"
F=/srv/own/sites/sync.own.test/shared/.env
check "it belongs to the site's user, readable by it and the web server only" "[ \"\$(stat -c '%U %a' $F)\" = \"$OWNER 640\" ]"
check "a file that isn't kept between deploys is refused" "[ \"\$(c -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -H \"X-CSRF-Token: $CSRF\" \"$P/api/sites/$SID/deploy/files\" -d '{\"path\":\"index.php\",\"content\":\"x\"}')\" = 400 ]"
check "only its name goes in the activity log" "grep -q 'sync.own.test: .env' /var/lib/own/audit.log && ! grep -q 's3cr3t' /var/lib/own/audit.log"
cp /etc/shadow /tmp/dbsync-shadow-before
rm -f $F; ln -s /etc/shadow $F
post PUT "/api/sites/$SID/deploy/files" "$(jq -n '{path: ".env", content: "owned"}')" >/dev/null
check "a .env swapped for a link to /etc/shadow writes nothing there" "cmp -s /etc/shadow /tmp/dbsync-shadow-before"
check "nor reads it back" "! c \"$P/api/sites/$SID/deploy/files?path=.env\" | grep -q 'root:'"
rm -f $F /tmp/dbsync-shadow-before

echo "-- removing"
job "$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" | jq -r .job)" >/dev/null
check "the site is gone" "[ ! -e /srv/own/sites/sync.own.test ]"
rm -f /tmp/dbsync-*.sql /tmp/dbsync-headers
echo "== $pass passed, $fail failed"
