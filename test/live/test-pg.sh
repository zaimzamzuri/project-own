#!/bin/bash
# PostgreSQL through the API, as MariaDB has it: installed with the first
# site that asks for it, set up to listen inside the server only and to ask
# for a password even on the local socket; each database with its own role
# that no other role can reach; a .sql export and a dump loaded in its place
# (the database as it was kept first); hostile dumps that run as the site's
# user and can reach only its own database; a new password; and a backup
# restored, on this server and as if on a new one (its role and password
# come back). Run after e2e.sh.
set -u
export LC_ALL=C # psql's wrapper is Perl, which warns about missing locales
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-pg; rm -f $J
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
upload(){ c -X POST -H "X-CSRF-Token: $CSRF" -H 'Content-Type: application/sql' --data-binary @"$2" "$P/api/databases/$1/import"; }
# su: SQL as the superuser; as: SQL as a role over 127.0.0.1 with its password
su(){ runuser -u postgres -- psql -X -qtA -d "${2:-postgres}" -c "$1"; }
as(){ PGPASSWORD="$3" psql -X -qtA -h 127.0.0.1 -U "$1" -d "$2" -c "$4"; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- a site with a PostgreSQL database"
R=$(post POST /api/sites '{"domain":"pg.own.test","kind":"php","phpVersion":"8.4","database":true,"databaseEngine":"postgresql"}')
SID=$(echo "$R" | jq -r .siteId); JOB=$(echo "$R" | jq -r .job)
if job "$JOB"; then ok "made the site"; else bad "make the site"; fi
RES=$(c "$P/api/jobs/$JOB" | jq -c '.result.database')
DB=$(echo "$RES" | jq -r .name); DBPW=$(echo "$RES" | jq -r .password)
check "the job hands back a PostgreSQL database ($DB) and its DATABASE_URL" "[ \"\$(echo '$RES' | jq -r .engine)\" = postgresql ] && [ \"\$(echo '$RES' | jq -r .url)\" = \"postgresql://$DB:$DBPW@127.0.0.1:5432/$DB\" ]"
check "PostgreSQL was installed with it, and runs" "systemctl is-active -q postgresql && [ -x /usr/bin/psql ]"
check "it listens inside the server only" "[ -n \"\$(ss -Hltn 'sport = :5432')\" ] && ! ss -Hltn 'sport = :5432' | awk '{print \$4}' | grep -vqE '^(127\.0\.0\.1|\[::1\]):5432$'"
check "its settings are sized for this server" "ls /etc/postgresql/*/main/conf.d/90-own.conf >/dev/null 2>&1 && [ \"\$(su 'SHOW listen_addresses')\" = localhost ]"
check "with what apps' PostgreSQL drivers build against (libpq-dev)" "[ -x /usr/bin/pg_config ]"
check "a password is asked for on the local socket too" "grep -qE '^local\s+all\s+all\s+scram-sha-256' /etc/postgresql/*/main/pg_hba.conf"
check "the database's role logs in with its password" "[ \"\$(as $DB $DB $DBPW 'SELECT 1')\" = 1 ]"
check "and not without it" "! PGPASSWORD=wrong psql -X -qtA -h 127.0.0.1 -U $DB -d $DB -c 'SELECT 1' 2>/dev/null"
check "the database's role isn't a superuser and can't make roles or databases" "[ \"\$(su \"SELECT rolsuper::int + rolcreaterole::int + rolcreatedb::int FROM pg_roles WHERE rolname='$DB'\")\" = 0 ]"
as $DB $DB $DBPW "CREATE TABLE notes (id int PRIMARY KEY, body text); INSERT INTO notes VALUES (1, 'live data');" >/dev/null
check "the role makes tables in its own database" "[ \"\$(as $DB $DB $DBPW 'SELECT body FROM notes')\" = 'live data' ]"
OWNER=$(stat -c %U /srv/own/sites/pg.own.test)

echo "-- another database can't be reached"
O=$(post POST /api/databases '{"name":"pgother","engine":"postgresql"}')
OPW=$(echo "$O" | jq -r .password); OENG=$(echo "$O" | jq -r .engine)
check "a second PostgreSQL database, from the Databases page" "[ \"$OENG\" = postgresql ] && [ \${#OPW} -ge 20 ]"
check "its role can't connect to the first database" "! as pgother $DB $OPW 'SELECT 1' 2>/dev/null"
check "nor the first database's role to it" "! as $DB pgother $DBPW 'SELECT 1' 2>/dev/null"
check "the list says each one's engine" "c $P/api/databases | jq -e '[.[] | select(.name==\"pgother\" or .name==\"$DB\") | .engine] == [\"postgresql\",\"postgresql\"]' >/dev/null"
check "a name PostgreSQL keeps is refused" "[ \"\$(c -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -H \"X-CSRF-Token: $CSRF\" $P/api/databases -d '{\"name\":\"pg_x\",\"engine\":\"postgresql\"}')\" = 400 ]"

echo "-- export"
c -o /tmp/pg-export.sql -D /tmp/pg-headers "$P/api/databases/$DB/export"
check "the export is a .sql download" "grep -qi 'content-disposition: attachment; filename=\"$DB.sql\"' /tmp/pg-headers"
check "with the table and its row" "grep -q 'CREATE TABLE \"public\".\"notes\"' /tmp/pg-export.sql && grep -q 'live data' /tmp/pg-export.sql"
check "without owners or grants, so it loads anywhere" "! grep -qE 'OWNER TO|^GRANT|^REVOKE' /tmp/pg-export.sql"
check "nothing of it is left on the server" "[ -z \"\$(ls /var/lib/own/uploads/*.sql 2>/dev/null)\" ]"

echo "-- import"
cat > /tmp/pg-new.sql <<'EOF'
SET transaction_timeout = 0;
CREATE TABLE posts (id int PRIMARY KEY, title text);
INSERT INTO posts VALUES (1, 'from the upload');
EOF
if job "$(upload "$DB" /tmp/pg-new.sql | jq -r .job)"; then ok "loaded a dump (with a setting only newer PostgreSQL knows)"; else bad "load a dump"; fi
check "the database now holds the dump" "[ \"\$(as $DB $DB $DBPW 'SELECT title FROM posts')\" = 'from the upload' ]"
check "and only the dump (it replaced the database)" "[ -z \"\$(as $DB $DB $DBPW \"SELECT 1 FROM pg_tables WHERE tablename='notes'\")\" ]"
check "what it made belongs to the database's role" "[ \"\$(su \"SELECT tableowner FROM pg_tables WHERE tablename='posts'\" $DB)\" = $DB ]"
KEPT=$(ls -t /var/backups/own/db-before-import/$DB-*.pgsql 2>/dev/null | head -1)
check "the database as it was is kept on the server, root only" "[ -n \"$KEPT\" ] && grep -q 'live data' \"$KEPT\" && [ \"\$(stat -c '%a %U' \"$KEPT\")\" = '600 root' ]"
check "no import role is left" "[ -z \"\$(su \"SELECT rolname FROM pg_roles WHERE rolname LIKE 'own_imp_%'\")\" ]"
check "it's in the activity log" "grep -q '\"db.import\"' /var/lib/own/audit.log"

echo "-- hostile dumps"
rm -f /tmp/own-pg-pwned
cat > /tmp/pg-evil1.sql <<'EOF'
\! touch /tmp/own-pg-pwned
CREATE ROLE own_evil SUPERUSER LOGIN PASSWORD 'x';
EOF
if job "$(upload "$DB" /tmp/pg-evil1.sql | jq -r .job)"; then bad "a dump that makes a superuser loaded"; else ok "a dump that makes a superuser is refused"; fi
check "its shell command ran as the site's user, never root or postgres" "[ ! -e /tmp/own-pg-pwned ] || [ \"\$(stat -c %U /tmp/own-pg-pwned)\" = \"$OWNER\" ]"
check "no role was made" "[ -z \"\$(su \"SELECT 1 FROM pg_roles WHERE rolname='own_evil'\")\" ]"
cat > /tmp/pg-evil2.sql <<'EOF'
\c pgother
CREATE TABLE stolen (x int);
EOF
if job "$(upload "$DB" /tmp/pg-evil2.sql | jq -r .job)"; then bad "a dump that moves to another database loaded"; else ok "a dump that moves to another database is refused"; fi
check "nothing was made in the other database" "[ -z \"\$(su \"SELECT 1 FROM pg_tables WHERE tablename='stolen'\" pgother)\" ]"
cat > /tmp/pg-evil3.sql <<'EOF'
SET ROLE postgres;
CREATE TABLE t (x int);
EOF
if job "$(upload "$DB" /tmp/pg-evil3.sql | jq -r .job)"; then bad "a dump that becomes the superuser loaded"; else ok "a dump that tries to become the superuser is refused"; fi
check "the database is as it was before the hostile dumps" "[ \"\$(as $DB $DB $DBPW 'SELECT title FROM posts')\" = 'from the upload' ]"
check "still no import role left" "[ -z \"\$(su \"SELECT rolname FROM pg_roles WHERE rolname LIKE 'own_imp_%'\")\" ]"
check "three saved copies at most" "[ \$(ls /var/backups/own/db-before-import/$DB-*.pgsql | wc -l) -le 3 ]"
rm -f /tmp/own-pg-pwned

echo "-- a new password"
N=$(post POST /api/databases/$DB/password '{}')
NPW=$(echo "$N" | jq -r .password); NURL=$(echo "$N" | jq -r .url)
check "the new password works" "[ \${#NPW} -ge 20 ] && [ \"\$(as $DB $DB $NPW 'SELECT 1')\" = 1 ]"
check "the old one doesn't" "! as $DB $DB $DBPW 'SELECT 1' 2>/dev/null"
check "the answer has the new DATABASE_URL" "[ \"$NURL\" = \"postgresql://$DB:$NPW@127.0.0.1:5432/$DB\" ]"
DBPW=$NPW

echo "-- backup and restore"
if job "$(post POST /api/sites/$SID/backups '{}' | jq -r .job)"; then ok "backed up the site"; else bad "back up the site"; fi
SNAP=$(c "$P/api/sites/$SID/backups" | jq -r '[.backups[] | select(.kind!="safety")][0].id')
as $DB $DB $DBPW "DROP TABLE posts; CREATE TABLE later (x int);" >/dev/null
if job "$(post POST /api/sites/$SID/restore "{\"snapshot\":\"$SNAP\",\"what\":\"database\"}" | jq -r .job)"; then ok "restored the database"; else bad "restore the database"; fi
check "its data is back" "[ \"\$(as $DB $DB $DBPW 'SELECT title FROM posts')\" = 'from the upload' ]"
check "and what came after is gone" "[ -z \"\$(as $DB $DB $DBPW \"SELECT 1 FROM pg_tables WHERE tablename='later'\")\" ]"
check "still owned by its role" "[ \"\$(su \"SELECT tableowner FROM pg_tables WHERE tablename='posts'\" $DB)\" = $DB ]"
# as on a new server: the database and its role gone
su "DROP DATABASE \"$DB\" WITH (FORCE)" >/dev/null; su "DROP ROLE \"$DB\"" >/dev/null
if job "$(post POST /api/sites/$SID/restore "{\"snapshot\":\"$SNAP\",\"what\":\"database\"}" | jq -r .job)"; then ok "restored with the database and its role gone"; else bad "restore with the database and its role gone"; fi
check "its role is back, with the same password" "[ \"\$(as $DB $DB $DBPW 'SELECT title FROM posts')\" = 'from the upload' ]"

echo "-- removing"
check "PostgreSQL can't be removed while it has databases" "post POST /api/packages/remove '{\"name\":\"postgresql\"}' | jq -r .error | grep -q 'databases still exist'"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/databases/pgother" >/dev/null
check "a deleted database and its role are gone" "[ -z \"\$(su \"SELECT 1 FROM pg_database WHERE datname='pgother' UNION SELECT 1 FROM pg_roles WHERE rolname='pgother'\")\" ]"
job "$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" | jq -r .job)" >/dev/null
check "the site is gone" "[ ! -e /srv/own/sites/pg.own.test ]"
rm -f /tmp/pg-*.sql /tmp/pg-headers
echo "== $pass passed, $fail failed"
