#!/bin/bash
# Ruby apps: a site on Ruby 3.4, built once from ruby-lang.org's official
# source (checked, compiled as nobody, installed where only root can change
# it), whose gems install into the site's own folder as the site's own user,
# native parts (Puma) included; it serves a Rack app in production, with its
# own secret key. Then a site on the server's own Ruby package. Run after
# e2e.sh. Internet access; building Ruby takes 5 to 15 minutes.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-ruby; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){ # waits up to 40 minutes: building Ruby is slow on a small server
  local id=$1 st
  for _ in $(seq 1 2400); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // "")'
  [ "$st" = "done" ]
}
site(){ curl -sk --max-time 5 --resolve "$1:443:127.0.0.1" "https://$1/"; }
# run_job METHOD PATH BODY: starts a job and waits for it. When no job comes
# back (once, on Debian 12 on arm64, the reply was empty), it says what did
# come back and asks again: restarting an app twice does no harm.
run_job(){
  local out code rj
  for _ in 1 2 3 4 5; do
    out=$(c -w '\n%{http_code}' -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"); code=$?
    rj=$(printf '%s\n' "$out" | sed '$d' | jq -r '.job // empty' 2>/dev/null)
    if [ -n "$rj" ]; then job "$rj" >/dev/null; return; fi
    echo "     no job from $1 $2 (curl exit $code, HTTP $(printf '%s\n' "$out" | tail -1)): $(printf '%s\n' "$out" | sed '$d' | head -c 200)"
    sleep 3
  done
  return 1
}
# wait_site DOMAIN PATTERN: up to 30 seconds for the site to answer with PATTERN
wait_site(){
  for _ in $(seq 1 30); do site "$1" | grep -Eq "$2" && return 0; sleep 1; done
  return 1
}
put_code(){ # site domain, file name, contents: as the site's own user would upload it
  local root=/srv/own/sites/$1/public owner
  owner=$(stat -c %U /srv/own/sites/$1)
  printf '%s\n' "$3" > "$root/$2"; chown "$owner:$owner" "$root/$2"
}
# bundle_install DOMAIN RUBY_BIN: what a deploy's build command does, as the
# site's own user, with the environment the panel gives it.
bundle_install(){
  local d=/srv/own/sites/$1 owner
  owner=$(stat -c %U "$d")
  runuser -u "$owner" -- /usr/bin/env -i PATH="$d/gems/bin:$2:/usr/local/bin:/usr/bin:/bin" HOME="$d" LANG=C.UTF-8 \
    GEM_HOME="$d/gems" RAILS_ENV=production RACK_ENV=production /bin/sh -c "cd $d/public && bundle install --quiet" 2>&1 | tail -5
}
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
check "Ruby is offered: 4.0, 3.4 and 3.3, and the server's own" \
  "c $P/api/runtimes | jq -e '.kinds[] | select(.kind.name==\"ruby\") | .kind.system and (.lines == [\"4.0\",\"3.4\",\"3.3\"])' >/dev/null"

APP='require "rack"
run lambda { |env|
  [200, {"content-type" => "text/plain"}, ["ruby #{RUBY_VERSION} #{Gem.dir} #{ENV["RAILS_ENV"]} #{ENV["RACK_ENV"]} secret:#{ENV["SECRET_KEY_BASE"].to_s.size}"]]
}'
GEMS='source "https://rubygems.org"
gem "puma"
gem "rack"
gem "rackup"'

echo "-- Ruby 3.4, from its official source"
R=$(post POST /api/sites '{"domain":"rb.own.test","kind":"ruby","runtime":"ruby@3.4","start":"bundle exec puma -b tcp://127.0.0.1:$PORT"}')
RB=$(echo "$R" | jq -r .siteId); RJ=$(echo "$R" | jq -r .job)
start=$(date +%s)
if job "$RJ"; then ok "made a Ruby 3.4 site ($(( ($(date +%s) - start) / 60 )) minutes, building Ruby included)"; else bad "make the Ruby site"; fi
c "$P/api/jobs/$RJ" | jq -r .log | grep -E 'Building Ruby|Built ruby' | sed 's/^/     | /'
RT=/opt/own/runtimes/ruby-3.4
check "Ruby 3.4 was built from ruby-lang.org's source and checked" "c $P/api/jobs/$RJ | jq -r .log | grep -q 'Building Ruby 3.4' && $RT/bin/ruby -v | grep -q '^ruby 3\.4\.'"
check "with OpenSSL, YAML and zlib" "$RT/bin/ruby -ropenssl -rpsych -rzlib -e 'exit 0'"
check "only root can change it" "[ \"\$(stat -c %U $RT/bin/ruby)\" = root ] && [ -z \"\$(find $RT -perm -002 ! -type l | head -1)\" ]"
check "nothing of the build is left behind" "[ ! -e $RT.build ] && [ ! -e $RT.stage ] && [ ! -e $RT.new ] && [ ! -e $RT.download ]"
check "the app has its own secret key for Rails, kept root-only" "grep -q '^SECRET_KEY_BASE=\"[0-9a-f]\{128\}\"' /etc/own/app-env/$RB.env && [ \"\$(stat -c %a /etc/own/app-env/$RB.env)\" = 600 ]"
check "its service has its gems and production settings" "grep -q 'Environment=GEM_HOME=/srv/own/sites/rb.own.test/gems' /etc/systemd/system/own-app-$RB.service && grep -q 'Environment=RAILS_ENV=production' /etc/systemd/system/own-app-$RB.service"
put_code rb.own.test config.ru "$APP"
put_code rb.own.test Gemfile "$GEMS"
bundle_install rb.own.test $RT/bin | sed 's/^/     | /'
OWNER=$(stat -c %U /srv/own/sites/rb.own.test)
check "bundle install put the gems in the site's own folder, as its own user" "ls -d /srv/own/sites/rb.own.test/gems/gems/puma-* >/dev/null 2>&1 && [ -z \"\$(find /srv/own/sites/rb.own.test/gems ! -user $OWNER | head -1)\" ]"
check "Puma's native part was compiled" "ls /srv/own/sites/rb.own.test/gems/extensions/*/*/puma-*/puma/puma_http11.so >/dev/null 2>&1"
run_job POST /api/sites/$RB/app/restart '{}'; wait_site rb.own.test '^ruby 3\.4\.'
OUT=$(site rb.own.test)
check "it serves the app on Ruby 3.4, its own gems, in production ($OUT)" "echo '$OUT' | grep -Eq '^ruby 3\.4\.[0-9]+ /srv/own/sites/rb.own.test/gems production production secret:128$'"
check "the app runs as the site's own user" "ps -o user= -p \$(systemctl show -p MainPID --value own-app-$RB.service) | grep -qx '$OWNER'"

echo "-- the server's own Ruby"
R=$(post POST /api/sites '{"domain":"rbsys.own.test","kind":"ruby","start":"bundle exec puma -b tcp://127.0.0.1:$PORT"}')
RS=$(echo "$R" | jq -r .siteId)
if job "$(echo "$R" | jq -r .job)"; then ok "made a site on the server's own Ruby (the Ruby package installed with it)"; else bad "make the site on the server's own Ruby"; fi
check "the Ruby package is installed" "[ -x /usr/bin/ruby ] && [ -x /usr/bin/bundle ] && [ -x /usr/bin/gcc ]"
put_code rbsys.own.test config.ru "$APP"
put_code rbsys.own.test Gemfile "$GEMS"
bundle_install rbsys.own.test /usr/bin | sed 's/^/     | /'
run_job POST /api/sites/$RS/app/restart '{}'; wait_site rbsys.own.test '^ruby '
SYSV=$(/usr/bin/ruby -e 'print RUBY_VERSION')
OUT=$(site rbsys.own.test)
check "it serves the app on the server's own Ruby $SYSV ($OUT)" "echo '$OUT' | grep -q '^ruby $SYSV /srv/own/sites/rbsys.own.test/gems production'"

echo "-- removing"
for id in $RB $RS; do RJ=$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$id" | jq -r .job); job "$RJ" >/dev/null; done
check "the apps' services are gone" "[ ! -e /etc/systemd/system/own-app-$RB.service ] && [ ! -e /etc/systemd/system/own-app-$RS.service ]"
check "their settings are gone" "[ ! -e /etc/own/app-env/$RB.env ] && [ ! -e /etc/own/app-env/$RS.env ]"
echo "== $pass passed, $fail failed"
