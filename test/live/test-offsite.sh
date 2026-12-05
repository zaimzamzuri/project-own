#!/bin/bash
# Offsite copies and disaster recovery. A site whose page reads a row from
# its database, with the password the panel generated, is backed up and
# copied to another "machine" over SFTP (a local account). Then the server
# "loses" it: site, database, database user, backups and backup key are all
# deleted. Recovering from the recovery kit must bring the page back,
# showing the same row, which proves the files, the data and the database
# password all came back. Then the same with S3 (rclone's own S3 server in
# Docker). Run after e2e.sh.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-offsite; rm -f $J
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
via(){ curl -s -H "Host: $1" "http://127.0.0.1$2"; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- a site that reads its database"
DOM=keep.example.test
R=$(post POST /api/sites "{\"domain\":\"$DOM\",\"kind\":\"php\",\"phpVersion\":\"8.4\",\"database\":true}")
SJ=$(echo "$R" | jq -r .job); SITE=$(echo "$R" | jq -r .siteId)
job "$SJ" >/dev/null
DB=$(c "$P/api/jobs/$SJ" | jq -r '.result.database.name'); DBPW=$(c "$P/api/jobs/$SJ" | jq -r '.result.database.password')
check "site $DOM with database $DB" "[ -n \"$DB\" ] && [ \"$DB\" != null ] && [ -n \"$DBPW\" ]"
MARK="kept-$RANDOM-$RANDOM"
mariadb "$DB" -e "CREATE TABLE marker (v VARCHAR(60)); INSERT INTO marker VALUES ('$MARK');"
cat > "/srv/own/sites/$DOM/public/check.php" <<PHP
<?php
\$db = new mysqli('localhost', '$DB', '$DBPW', '$DB');
echo \$db->query('SELECT v FROM marker')->fetch_row()[0];
PHP
chown "own_$SITE":"$(stat -c %G /srv/own/sites/$DOM/public)" "/srv/own/sites/$DOM/public/check.php"
check "its page reads the row with the site's own database password" "[ \"\$(via $DOM /check.php)\" = '$MARK' ]"
if job "$(post POST "/api/sites/$SITE/backups" '{}' | jq -r .job)"; then ok "backed up"; else bad "backup"; fi
check "the backup kept the database user's password hash, not the password" \
  "restic -r /var/backups/own/$SITE -p /etc/own/backup-keys/$SITE.key dump latest /var/lib/own/dumps/$SITE/$DB.user.json 2>/dev/null | grep -q '\"hash\":\"\\*' && ! restic -r /var/backups/own/$SITE -p /etc/own/backup-keys/$SITE.key dump latest /var/lib/own/dumps/$SITE/$DB.user.json 2>/dev/null | grep -qF -- '$DBPW'"

echo "-- offsite copies over SFTP, to another account"
if ! command -v sshd >/dev/null && [ ! -x /usr/sbin/sshd ]; then
  DEBIAN_FRONTEND=noninteractive apt-get install -y -q openssh-server >/dev/null 2>&1
fi
systemctl start ssh.socket 2>/dev/null || systemctl start ssh 2>/dev/null || systemctl start sshd 2>/dev/null
id offsitetest >/dev/null 2>&1 || useradd -m -s /bin/bash offsitetest
KEY=$(c "$P/api/backups/offsite/key" | jq -r .publicKey)
check "the server made a key for SFTP" "echo '$KEY' | grep -q '^ssh-ed25519 '"
install -d -m 700 -o offsitetest -g offsitetest /home/offsitetest/.ssh
echo "$KEY" > /home/offsitetest/.ssh/authorized_keys
chown offsitetest:offsitetest /home/offsitetest/.ssh/authorized_keys; chmod 600 /home/offsitetest/.ssh/authorized_keys
check "a wrong user is refused, and nothing is saved" \
  "! job \$(post PUT /api/backups/offsite '{\"kind\":\"sftp\",\"host\":\"127.0.0.1\",\"user\":\"nobodyhere\",\"path\":\"backups\"}' | jq -r .job) >/dev/null && [ \"\$(c $P/api/backups/offsite | jq -r .offsite)\" = null ]"
if job "$(post PUT /api/backups/offsite '{"kind":"sftp","host":"127.0.0.1","user":"offsitetest","path":"backups"}' | jq -r .job)"; then ok "connected, and copied every site"; else bad "connect over SFTP"; fi
check "the copy is on the other account" "[ -f /home/offsitetest/backups/$SITE/config ]"
check "the backup key didn't go with it" "! grep -rqF \"\$(cat /etc/own/backup-keys/$SITE.key)\" /home/offsitetest/backups"
check "rclone's settings are readable only by root" "[ \"\$(stat -c '%a %U' /etc/own/offsite.conf)\" = '600 root' ]"
check "Doctor asks for the recovery kit" "c $P/api/doctor | jq -e '.[] | select(.id==\"recovery-kit\")' >/dev/null"
c "$P/api/backups/kit" > /tmp/own-kit.json
check "the recovery kit has the site and its key" "jq -e --arg id $SITE '.sites[] | select(.id==\$id) | .key | length > 30' /tmp/own-kit.json >/dev/null"
check "and Doctor is satisfied" "! c $P/api/doctor | jq -e '.[] | select(.id==\"recovery-kit\")' >/dev/null"
check "the download is in the activity log" "grep -q '\"backup.kit\"' /var/lib/own/audit.log"

echo "-- losing the site completely"
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SITE" >/dev/null   # to the bin
c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/bin/$SITE" >/dev/null     # and out of it, for good
rm -rf "/var/backups/own/$SITE" "/etc/own/backup-keys/$SITE.key"
mariadb -e "DROP DATABASE IF EXISTS \`$DB\`; DROP USER IF EXISTS '$DB'@'localhost'; DROP USER IF EXISTS '$DB'@'127.0.0.1';"
check "the site, its database, user, backups and key are gone" \
  "[ ! -e /srv/own/sites/$DOM ] && [ ! -e /var/backups/own/$SITE ] && [ -z \"\$(mariadb -N -e \"SELECT 1 FROM mysql.user WHERE User='$DB'\")\" ] && ! jq -e --arg id $SITE '.sites[] | select(.id==\$id)' /var/lib/own/state.json >/dev/null"

echo "-- bringing it back from the kit"
check "the offsite copy lists the site" "c $P/api/backups/offsite/sites | jq -e --arg id $SITE '.ids | index(\$id)' >/dev/null"
RJ=$(post POST /api/backups/recover "{\"kit\":$(cat /tmp/own-kit.json),\"sites\":[\"$SITE\"]}" | jq -r .job)
if job "$RJ"; then ok "recovered"; else bad "recover"; fi
check "the job says it loads" "c $P/api/jobs/$RJ | jq -e '.result.sites[0].loads == true' >/dev/null"
check "the page shows the same row, through the same database password" "[ \"\$(via $DOM /check.php)\" = '$MARK' ]"
check "its files belong to this server's site user" "[ \"\$(stat -c %U /srv/own/sites/$DOM/public/check.php)\" = own_$SITE ]"
check "the panel lists the site and its database again" \
  "jq -e --arg id $SITE '.sites[] | select(.id==\$id)' /var/lib/own/state.json >/dev/null && jq -e --arg db $DB '.databases[] | select(.name==\$db)' /var/lib/own/state.json >/dev/null"
check "the recovery is in the activity log" "grep -q '\"backup.recover\"' /var/lib/own/audit.log"
if job "$(post POST "/api/sites/$SITE/backups" '{}' | jq -r .job)"; then ok "and it backs up again, offsite too"; else bad "backup after recovery"; fi

echo "-- offsite copies to S3 (rclone's S3 server in Docker)"
if ! command -v docker >/dev/null; then
  job "$(post POST /api/packages/install '{"names":["docker"]}' | jq -r .job)" >/dev/null
fi
mkdir -p /tmp/own-test-s3/own-test
docker rm -f own-test-s3 >/dev/null 2>&1
docker run -d --name own-test-s3 -p 127.0.0.1:9000:8080 -v /tmp/own-test-s3:/data docker.io/rclone/rclone:1.69.1 \
  serve s3 --auth-key owntest,owntest-secret-123 --addr :8080 /data >/dev/null
sleep 3
if job "$(post PUT /api/backups/offsite '{"kind":"s3","endpoint":"http://127.0.0.1:9000","bucket":"own-test","accessKey":"owntest","secretKey":"owntest-secret-123","path":"server1"}' | jq -r .job)"; then
  ok "connected to S3, and copied every site"; else bad "connect to S3"; fi
check "the copy is in the bucket" "[ -f /tmp/own-test-s3/own-test/server1/$SITE/config ]"
check "the secret key isn't in the panel's state or log" "! grep -q owntest-secret-123 /var/lib/own/state.json /var/lib/own/audit.log"
check "a wrong secret is refused and the working settings are kept" \
  "! job \$(post PUT /api/backups/offsite '{\"kind\":\"s3\",\"endpoint\":\"http://127.0.0.1:9000\",\"bucket\":\"own-test\",\"accessKey\":\"owntest\",\"secretKey\":\"wrong-secret-99\",\"path\":\"server1\"}' | jq -r .job) >/dev/null && grep -q owntest-secret-123 /etc/own/offsite.conf"
check "Doctor sees no failing copies" "! c $P/api/doctor | jq -e '.[] | select(.id==\"offsite-failing\")' >/dev/null"
check "turned off" "c -X DELETE -H \"X-CSRF-Token: $CSRF\" $P/api/backups/offsite | jq -e '.offsite == null' >/dev/null && [ ! -e /etc/own/offsite.conf ]"
docker rm -f own-test-s3 >/dev/null 2>&1
echo "== $pass passed, $fail failed"
