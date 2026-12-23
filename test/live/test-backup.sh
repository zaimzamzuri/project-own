#!/bin/bash
# Live test of backups and restore (needs the sites from test-sites.sh and MariaDB).
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
A='{"id":"site0001","domain":"shop.test.local","aliases":["www.shop.test.local"],"kind":"php","phpVersion":"8.3","sysUser":"own_site0001"}'
PUB=/srv/own/sites/shop.test.local/public
PW=Abcdefghijklmnopqrstuvwx_123-XYZ

command -v restic >/dev/null || { own helper-run pkg.install '{"names":["restic"]}' >/tmp/o 2>&1 && ok "install restic" || { bad "install restic"; tail /tmp/o; }; }
own helper-run db.drop '{"name":"shop_db","user":"shop_user"}' >/dev/null 2>&1
own helper-run db.create "{\"name\":\"shop_db\",\"user\":\"shop_user\",\"password\":\"$PW\"}" >/dev/null 2>&1
mariadb shop_db -e "CREATE TABLE orders (id int); INSERT INTO orders VALUES (1),(2),(3);"
echo "version one" > $PUB/page.html; echo "<h1>shop.test.local is ready</h1>" > $PUB/index.html
chown own_site0001:nogroup $PUB/page.html $PUB/index.html
rm -rf /var/backups/own/site0001 /etc/own/backup-keys/site0001.key

own helper-run backup.run "{\"site\":$A,\"databases\":[\"shop_db\"]}" >/tmp/o 2>&1 && ok "first backup" || { bad "first backup"; cat /tmp/o; }
grep -v '^    ' /tmp/o | head -4
SNAP=$(grep -o '"snapshot": "[0-9a-f]*"' /tmp/o | grep -o '[0-9a-f]\{64\}')
check "got a snapshot id" "[ -n \"$SNAP\" ]"
check "repository is encrypted (no plain file names inside)" "! grep -rq 'version one' /var/backups/own/site0001"
check "key is root-only" "[ \$(stat -c %a /etc/own/backup-keys/site0001.key) = 600 ]"

# second backup should add little (changes only)
own helper-run backup.run "{\"site\":$A,\"databases\":[\"shop_db\"]}" >/tmp/o2 2>&1 && ok "second backup" || bad "second backup"
grep -v '^    ' /tmp/o2 | grep "Backup saved"

# damage things
echo "HACKED" > $PUB/page.html; rm -f $PUB/index.html
mariadb shop_db -e "DELETE FROM orders;"
own helper-run backup.restore "{\"site\":$A,\"snapshot\":\"$SNAP\",\"what\":\"all\",\"databases\":[\"shop_db\"],\"check\":true}" >/tmp/o 2>&1 && ok "restore" || { bad "restore"; cat /tmp/o; }
grep -v '^    ' /tmp/o
check "file content restored" "grep -q 'version one' $PUB/page.html"
check "deleted file restored" "[ -f $PUB/index.html ]"
check "database rows restored" "[ \$(mariadb -N shop_db -e 'SELECT COUNT(*) FROM orders') = 3 ]"
check "ownership kept" "[ \$(stat -c %U:%G $PUB/page.html) = own_site0001:nogroup ]"
check "site still served" "curl -fsS -H 'Host: shop.test.local' http://127.0.0.1/page.html | grep -q 'version one'"
SAFETY=$(grep -o '"safetySnapshot": "[0-9a-f]*"' /tmp/o | grep -o '[0-9a-f]\{64\}')
check "restore returned a safety snapshot" "[ -n \"$SAFETY\" ]"

# undo: go back to the damaged state via the safety snapshot
own helper-run backup.restore "{\"site\":$A,\"snapshot\":\"$SAFETY\",\"what\":\"all\",\"databases\":[\"shop_db\"],\"check\":false}" >/tmp/o 2>&1 && ok "undo restore" || { bad "undo"; cat /tmp/o; }
check "undo brought back the pre-restore state" "grep -q HACKED $PUB/page.html && [ \$(mariadb -N shop_db -e 'SELECT COUNT(*) FROM orders') = 0 ]"

own helper-run backup.list "{\"site\":$A}" >/tmp/o 2>&1 && ok "list backups" || bad "list"
check "list shows manual and safety kinds" "grep -q '\"kind\": \"manual\"' /tmp/o && grep -q '\"kind\": \"safety\"' /tmp/o"
own helper-run backup.restore "{\"site\":$A,\"snapshot\":\"../../etc\",\"what\":\"all\",\"check\":false}" >/tmp/o 2>&1 && bad "bad snapshot accepted" || ok "bad snapshot id refused"
# retention: 3 more regular backups, keep the last 2; safety snapshots must survive and not count
for _ in 1 2 3; do own helper-run backup.run "{\"site\":$A,\"databases\":[\"shop_db\"]}" >/dev/null 2>&1; done
own helper-run backup.forget "{\"site\":$A,\"keepLast\":2}" >/tmp/o 2>&1 && ok "retention ran" || { bad "forget"; tail /tmp/o; }
own helper-run backup.list "{\"site\":$A}" >/tmp/l 2>&1
REG=$(grep -c '"kind": "manual"' /tmp/l); SAF=$(grep -c '"kind": "safety"' /tmp/l)
check "exactly 2 regular backups kept (got $REG)" "[ $REG = 2 ]"
check "safety snapshots kept separately (got $SAF)" "[ $SAF -ge 2 ]"
NEWEST=$(grep -B4 '"kind": "manual"' /tmp/l | grep -o '"id": "[0-9a-f]*"' | head -1 | grep -o '[0-9a-f]\{64\}')
own helper-run backup.restore "{\"site\":$A,\"snapshot\":\"$NEWEST\",\"what\":\"all\",\"databases\":[\"shop_db\"],\"check\":true}" >/tmp/o 2>&1 && ok "restore from a kept backup" || { bad "restore after retention"; tail -5 /tmp/o; }

# A restic that's stopped halfway (the server restarts while old backups are
# pruned) leaves its lock, and restic alone never takes it away. Backups go on
# all the same.
STORE=/var/backups/own/site0001; KEY=/etc/own/backup-keys/site0001.key
# (a lock counts once it's written: until then its name ends in -tmp-NUMBER)
locks() { find $STORE/locks -type f -size +0 ! -name '*tmp*' | wc -l; }
restic -q -r $STORE -p $KEY prune >/dev/null 2>&1 & RP=$!
for _ in $(seq 1 1000); do [ "$(locks)" = 0 ] || break; done
kill -9 $RP; wait $RP 2>/dev/null
check "a restic stopped halfway leaves its lock" "[ \$(locks) = 1 ]"
check "and that keeps restic itself out" "! restic -q -r $STORE -p $KEY snapshots >/dev/null 2>&1"
own helper-run backup.list "{\"site\":$A}" >/tmp/o 2>&1 && ok "the backups are listed all the same" || { bad "list with a lock left behind"; tail -3 /tmp/o; }
own helper-run backup.run "{\"site\":$A,\"databases\":[\"shop_db\"]}" >/tmp/o 2>&1 && ok "and the next backup works" || { bad "a backup after a restic stopped halfway"; tail -5 /tmp/o; }
own helper-run backup.forget "{\"site\":$A,\"keepLast\":2}" >/tmp/o 2>&1 && ok "and so does cleaning up" || { bad "cleaning up after a restic stopped halfway"; tail -5 /tmp/o; }
check "no lock is left" "[ \$(locks) = 0 ]"

# A real site (WordPress has about 3000 files): older restic prints a line
# per file, and the snapshot's ID comes last, after megabytes of them.
mkdir -p "$PUB/many"
for i in $(seq 1 5000); do echo "file $i" > "$PUB/many/f$i.txt"; done
own helper-run backup.run "{\"site\":$A,\"databases\":[\"shop_db\"]}" >/tmp/o 2>&1 && ok "a site with 5000 files backs up" || { bad "backup of a big site"; tail -5 /tmp/o; }
check "and its snapshot ID was read" "grep -o '\"snapshot\": \"[0-9a-f]*\"' /tmp/o | grep -q '[0-9a-f]\{64\}'"
rm -rf "$PUB/many"
echo "== $pass passed, $fail failed"
