#!/bin/bash
# A Rails app from Git: a fresh `rails new` app (with a scaffold) in a
# private repository over SSH, deployed to a Ruby 3.4 site with the panel's
# Rails quick settings: gems without the development and test groups,
# assets precompiled and the database prepared in the build, which sees the
# app's own settings (its secret key, and one set in the panel); storage
# (SQLite and uploads) kept between deploys. Then a record made through the
# app survives a second deploy. Run after e2e.sh (and test-ruby.sh, whose
# Ruby 3.4 it reuses; otherwise Ruby is built first, 5 to 15 minutes).
# Internet access: it installs Rails from rubygems.org.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-rails; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){ # waits up to 40 minutes: building Ruby and gems is slow on a small server
  local id=$1 st
  for _ in $(seq 1 2400); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  c "$P/api/jobs/$id" | jq -r '.log' | grep -v '^    ' | tail -3 | sed 's/^/     | /'
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
D=rails.own.test
A=/tmp/jar-rails-app; rm -f $A
app(){ curl -sk --max-time 20 -b $A -c $A --resolve "$D:443:127.0.0.1" "https://$D$1" "${@:2}"; }

SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"

echo "-- a Ruby 3.4 site"
R=$(post POST /api/sites "{\"domain\":\"$D\",\"kind\":\"ruby\",\"runtime\":\"ruby@3.4\",\"start\":\"bundle exec puma -b tcp://127.0.0.1:\$PORT\"}")
SID=$(echo "$R" | jq -r .siteId)
if job "$(echo "$R" | jq -r .job)"; then ok "made the site"; else bad "make the site"; fi
RT=/opt/own/runtimes/ruby-3.4

echo "-- a new Rails app, in a private repository"
# rails new starts a Git repository, and stops if it can't; the SSH server
# serves the private repository
command -v git >/dev/null || apt-get install -y -q git >/dev/null 2>&1
command -v sshd >/dev/null || apt-get install -y -q openssh-server >/dev/null 2>&1
systemctl start ssh 2>/dev/null || systemctl start sshd 2>/dev/null
G=/tmp/own-rails-gen; rm -rf $G /tmp/own-rails-src; mkdir -p $G
gen(){ env -i PATH="$G/gems/bin:$RT/bin:/usr/local/bin:/usr/bin:/bin" HOME=$G GEM_HOME=$G/gems LANG=C.UTF-8 BUNDLE_SILENCE_ROOT_WARNING=1 "$@"; }
gen gem install rails --no-document --quiet >/dev/null 2>&1
check "Rails is installed to make the app" "[ -x $G/gems/bin/rails ]"
(cd /tmp && gen rails new own-rails-src --quiet >/tmp/own-rails-new.log 2>&1)
check "rails new made an app" "[ -f /tmp/own-rails-src/config/application.rb ] && [ -f /tmp/own-rails-src/Gemfile.lock ]"
(cd /tmp/own-rails-src && gen bin/rails generate scaffold Note body:text --quiet >/dev/null 2>&1)
check "with a scaffold (notes)" "[ -f /tmp/own-rails-src/app/controllers/notes_controller.rb ]"
check "its production database is in storage, SQLite" "grep -q 'database: storage/production.sqlite3' /tmp/own-rails-src/config/database.yml"
id gitsrv >/dev/null 2>&1 || useradd -m -s /usr/bin/git-shell gitsrv 2>/dev/null || useradd -m gitsrv
rm -rf /srv/own-rails.git
git init -q --bare -b main /srv/own-rails.git
git -C /tmp/own-rails-src init -q -b main 2>/dev/null
git -C /tmp/own-rails-src -c user.name=t -c user.email=t@t add -A
git -C /tmp/own-rails-src -c user.name=t -c user.email=t@t commit -q -m "A new Rails app"
git -C /tmp/own-rails-src push -q /srv/own-rails.git main
chown -R gitsrv: /srv/own-rails.git
check "config/master.key stays out of the repository" "! git -C /tmp/own-rails-src ls-files | grep -q master.key"

echo "-- the Rails quick settings, and a setting of the app's own"
ENV=$(c "$P/api/sites/$SID/app/env" | jq -c '.env + {"OWN_TEST_SETTING": "seen-by-the-build $HOME"}')
job "$(post PUT "/api/sites/$SID/app/env" "{\"env\":$ENV}" | jq -r .job)" >/dev/null
# The same build commands as the panel's Rails quick settings, plus two
# lines that show what the build saw.
BUILD="bundle config set --local without 'development test'\nbundle install\nbin/rails assets:precompile\nbin/rails db:prepare\nprintenv OWN_TEST_SETTING > storage/build-saw.txt\nprintenv SECRET_KEY_BASE | wc -c > storage/build-secret.txt"
post PUT "/api/sites/$SID/deploy" "{\"repo\":\"gitsrv@127.0.0.1:/srv/own-rails.git\",\"branch\":\"main\",\"webDir\":\"\",\"build\":\"$BUILD\",\"shared\":[\"storage\"],\"auto\":false}" >/dev/null
# the site's deploy key, which it has once a repository is connected, opens the repository
install -d -m 700 -o gitsrv -g gitsrv /home/gitsrv/.ssh
c "$P/api/sites/$SID/deploy" | jq -r .publicKey > /home/gitsrv/.ssh/authorized_keys
chown gitsrv: /home/gitsrv/.ssh/authorized_keys; chmod 600 /home/gitsrv/.ssh/authorized_keys
check "the site has a deploy key, given to the repository" "grep -q '^ssh-' /home/gitsrv/.ssh/authorized_keys"
start=$(date +%s)
if job "$(post POST "/api/sites/$SID/deploy" '{}' | jq -r .job)"; then ok "deployed the Rails app ($(( ($(date +%s) - start) / 60 )) minutes)"; else bad "deploy the Rails app"; fi
ROOT=/srv/own/sites/$D
OWNER=$(stat -c %U $ROOT)
check "the build saw the app's own setting, as written" "[ \"\$(cat $ROOT/shared/storage/build-saw.txt 2>/dev/null)\" = 'seen-by-the-build \$HOME' ]"
check "and its secret key (128 characters and a newline)" "[ \"\$(tr -d ' ' < $ROOT/shared/storage/build-secret.txt 2>/dev/null)\" = 129 ]"
check "the gems went into the site's own folder, without the development and test groups" "ls -d $ROOT/gems/gems/rails-* >/dev/null 2>&1 && ! ls -d $ROOT/gems/gems/web-console-* >/dev/null 2>&1"
CUR=$(readlink -f $ROOT/public)
check "the assets were precompiled into the release" "ls $CUR/public/assets/*.css >/dev/null 2>&1"
check "the database was made in storage, kept between deploys" "[ -L $CUR/storage ] && [ -s $ROOT/shared/storage/production.sqlite3 ]"
check "storage belongs to the site's own user" "[ -d $ROOT/shared/storage ] && [ -z \"\$(find $ROOT/shared/storage ! -user $OWNER | head -1)\" ]"
sleep 3
check "Rails answers its health check" "[ \"\$(app /up -o /dev/null -w '%{http_code}')\" = 200 ]"
PAGE=$(app /notes)
check "the notes page renders, in production" "echo \"\$PAGE\" | grep -q '<h1>Notes</h1>'"
CSS=$(echo "$PAGE" | grep -o '/assets/[^\"]*\.css' | head -1)
check "with its precompiled stylesheet ($CSS)" "[ -n \"$CSS\" ] && [ \"\$(app $CSS -o /dev/null -w '%{http_code}')\" = 200 ]"
TOKEN=$(app /notes/new | grep -o 'name="authenticity_token" value="[^"]*"' | head -1 | sed 's/.*value="//; s/"$//')
app /notes -o /dev/null --data-urlencode "authenticity_token=$TOKEN" --data-urlencode "note[body]=kept between deploys"
check "a note made through the app is in its database" "app /notes | grep -q 'kept between deploys'"

echo "-- deploying again"
if job "$(post POST "/api/sites/$SID/deploy" '{}' | jq -r .job)"; then ok "deployed again"; else bad "deploy again"; fi
check "a new release is live" "[ \"\$(readlink -f $ROOT/public)\" != \"$CUR\" ]"
sleep 3
check "the note is still there (storage kept)" "app /notes | grep -q 'kept between deploys'"
check "the app runs as the site's own user" "ps -o user= -p \$(systemctl show -p MainPID --value own-app-$SID.service) | grep -qx '$OWNER'"

echo "-- removing"
job "$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$SID" | jq -r .job)" >/dev/null
check "the site, its service and settings are gone" "[ ! -e $ROOT ] && [ ! -e /etc/systemd/system/own-app-$SID.service ] && [ ! -e /etc/own/app-env/$SID.env ]"
rm -rf $G /tmp/own-rails-src /srv/own-rails.git
echo "== $pass passed, $fail failed"
