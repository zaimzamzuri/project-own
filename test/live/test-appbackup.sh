#!/bin/bash
# Backups of apps and game servers:
# - Vaultwarden stops for its backup and starts again; a restore brings its
#   data back. Then it's lost completely (app, data, local backups, key) and
#   comes back from the recovery kit and an offsite copy over SFTP.
# - Jellyfin's media folder is left out of backups, and a restore leaves it
#   as it is.
# - A Minecraft Java server keeps running during its backup (saving paused).
# Run after e2e.sh, on a server with at least 4 GB of memory.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-appbackup; rm -f $J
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
started(){ docker inspect -f '{{.State.StartedAt}}' "$(docker ps -q --filter "label=com.docker.compose.project=own-$1" | head -1)" 2>/dev/null; }
newest(){ c "$P/api/apps/$1/backups" | jq -r '[.backups[] | select(.kind != "safety")][0].id'; }
# vwalive: Vaultwarden answers its health check (a quoted timestamp), not just any page.
vwalive(){ curl -s -H 'Host: vault.example.test' http://127.0.0.1/alive | grep -Eq '^"20[0-9]{2}-[0-9]{2}-[0-9]{2}T'; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- Vaultwarden: stopped for the moment of its backup"
R=$(post POST /api/apps '{"name":"vaultwarden","domain":"vault.example.test"}')
VW=$(echo "$R" | jq -r .appId)
if job "$(echo "$R" | jq -r .job)"; then ok "installed"; else bad "install Vaultwarden"; fi
check "a web app's backups start off" "c $P/api/apps/$VW/backups | jq -e '.plan.schedule == \"off\"' >/dev/null"
echo "first" > "/srv/own/apps/$VW/data/own-test-marker.txt"
T0=$(started "$VW")
if job "$(post POST "/api/apps/$VW/backups" '{}' | jq -r .job)"; then ok "backed up"; else bad "back up Vaultwarden"; fi
check "it was stopped and started again for it" "[ \"\$(started $VW)\" != '$T0' ] && vwalive"
check "the backup is in its own encrypted store" "[ -f /var/backups/own/$VW/config ] && [ \"\$(stat -c '%a %U' /etc/own/backup-keys/$VW.key)\" = '600 root' ]"
SNAP=$(newest "$VW")
echo "changed" > "/srv/own/apps/$VW/data/own-test-marker.txt"
if job "$(post POST "/api/apps/$VW/restore" "{\"snapshot\":\"$SNAP\"}" | jq -r .job)"; then ok "restored"; else bad "restore Vaultwarden"; fi
check "its data is as it was in the backup" "[ \"\$(cat /srv/own/apps/$VW/data/own-test-marker.txt)\" = first ]"
check "and it answers again" "vwalive"
check "a safety backup was taken first" "c $P/api/apps/$VW/backups | jq -e '[.backups[] | select(.kind == \"safety\")] | length == 1' >/dev/null"

echo "-- Jellyfin: the media folder is left out"
R=$(post POST /api/apps '{"name":"jellyfin","domain":"media.example.test"}')
JF=$(echo "$R" | jq -r .appId)
if job "$(echo "$R" | jq -r .job)"; then ok "installed"; else bad "install Jellyfin"; fi
echo "config-before" > "/srv/own/apps/$JF/config/own-test-marker.txt"
echo "film" > "/srv/own/apps/$JF/media/own-test-film.txt"
job "$(post POST "/api/apps/$JF/backups" '{}' | jq -r .job)" >/dev/null
check "the backup holds its settings but not the media" \
  "restic -r /var/backups/own/$JF -p /etc/own/backup-keys/$JF.key ls latest 2>/dev/null | grep -q 'config/own-test-marker.txt' && ! restic -r /var/backups/own/$JF -p /etc/own/backup-keys/$JF.key ls latest 2>/dev/null | grep -q '/media/'"
echo "config-after" > "/srv/own/apps/$JF/config/own-test-marker.txt"
echo "new film" > "/srv/own/apps/$JF/media/own-test-film-2.txt"
job "$(post POST "/api/apps/$JF/restore" "{\"snapshot\":\"$(newest "$JF")\"}" | jq -r .job)" >/dev/null
check "a restore brings the settings back" "[ \"\$(cat /srv/own/apps/$JF/config/own-test-marker.txt)\" = config-before ]"
check "and leaves the media as it is (nothing lost, nothing added)" "[ -f /srv/own/apps/$JF/media/own-test-film-2.txt ] && [ -f /srv/own/apps/$JF/media/own-test-film.txt ]"
job "$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$JF?deleteData=1" | jq -r .job)" >/dev/null

echo "-- Minecraft Java: keeps running during its backup"
R=$(post POST /api/apps '{"name":"minecraft-java","eula":true,"memoryMb":1024}')
MC=$(echo "$R" | jq -r .appId)
if job "$(echo "$R" | jq -r .job)"; then ok "installed"; else bad "install Minecraft"; fi
check "a game's world is backed up daily from the start" "c $P/api/apps/$MC/backups | jq -e '.plan.schedule == \"daily\"' >/dev/null"
T0=$(started "$MC")
if job "$(post POST "/api/apps/$MC/backups" '{}' | jq -r .job)"; then ok "backed up"; else bad "back up Minecraft"; fi
check "without restarting the server" "[ \"\$(started $MC)\" = '$T0' ]"
check "saving was paused and resumed" "docker compose -p own-$MC logs mc 2>/dev/null | grep -qi 'Automatic saving is now disabled' && docker compose -p own-$MC logs mc 2>/dev/null | grep -qi 'Automatic saving is now enabled'"
check "the world is in the backup" "restic -r /var/backups/own/$MC -p /etc/own/backup-keys/$MC.key ls latest 2>/dev/null | grep -q 'level.dat'"
job "$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$MC?deleteData=1" | jq -r .job)" >/dev/null

echo "-- losing Vaultwarden, and bringing it back from the kit"
if ! command -v sshd >/dev/null && [ ! -x /usr/sbin/sshd ]; then
  DEBIAN_FRONTEND=noninteractive apt-get install -y -q openssh-server >/dev/null 2>&1
fi
systemctl start ssh.socket 2>/dev/null || systemctl start ssh 2>/dev/null || systemctl start sshd 2>/dev/null
id offsitetest >/dev/null 2>&1 || useradd -m -s /bin/bash offsitetest
install -d -m 700 -o offsitetest -g offsitetest /home/offsitetest/.ssh
c "$P/api/backups/offsite/key" | jq -r .publicKey > /home/offsitetest/.ssh/authorized_keys
chown offsitetest: /home/offsitetest/.ssh/authorized_keys; chmod 600 /home/offsitetest/.ssh/authorized_keys
if job "$(post PUT /api/backups/offsite '{"kind":"sftp","host":"127.0.0.1","user":"offsitetest","path":"apps-test"}' | jq -r .job)"; then ok "offsite copies on, apps copied too"; else bad "offsite copies"; fi
check "the app's backups are offsite" "[ -f /home/offsitetest/apps-test/$VW/config ]"
c "$P/api/backups/kit" > /tmp/own-kit-apps.json
check "the recovery kit has it" "jq -e --arg id $VW '.apps[] | select(.id==\$id and .domain==\"vault.example.test\" and (.key|length) > 30)' /tmp/own-kit-apps.json >/dev/null"
job "$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$VW?deleteData=1" | jq -r .job)" >/dev/null
rm -rf "/var/backups/own/$VW" "/etc/own/backup-keys/$VW.key"
check "it's gone: app, data, local backups and key" "[ ! -e /srv/own/apps/$VW ] && [ ! -e /var/backups/own/$VW ] && ! vwalive"
RJ=$(post POST /api/backups/recover "{\"kit\":$(cat /tmp/own-kit-apps.json),\"sites\":[\"$VW\"]}" | jq -r .job)
if job "$RJ"; then ok "brought back from the kit"; else bad "recover Vaultwarden"; fi
check "its data is back" "[ \"\$(cat /srv/own/apps/$VW/data/own-test-marker.txt)\" = first ]"
check "it answers at its address again" "vwalive"
check "with its admin token from before" "grep -q \"\$(jq -r .admin_token /srv/own/apps/$VW/secrets.json)\" /srv/own/apps/$VW/compose.yaml"
post DELETE /api/backups/offsite '{}' >/dev/null
job "$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$VW?deleteData=1" | jq -r .job)" >/dev/null
echo "== $pass passed, $fail failed"
