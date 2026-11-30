#!/bin/bash
# Choosing the web server: the same sites on OpenLiteSpeed, then Nginx, then
# Apache, then OpenLiteSpeed again. Each switch installs what's needed, moves
# every site, and leaves only the chosen server running. After each, a PHP
# site runs as its own user (through LSAPI, then PHP-FPM), a static site and
# a forward to an app answer, hidden files are refused, certificate checks
# are served, each site's log is written, and Apache honours .htaccess.
# Run after e2e.sh (PHP 8.4). Internet access.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-web; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){
  local id=$1 st
  # (an answer that doesn't come, or isn't a job, is asked again)
  for _ in $(seq 1 1800); do
    st=$(c --max-time 10 "$P/api/jobs/$id" | jq -r 'if .error then "gone" else (.status // empty) end' 2>/dev/null)
    case "$st" in done|failed|gone) break ;; esac
    sleep 1
  done
  [ "$st" = "done" ] || c "$P/api/jobs/$id" | jq -r '"     error: " + (.error // ""), ((.log // "") | split("\n") | .[-12:][] | "     log: " + .)'
  [ "$st" = "done" ]
}
web(){ curl -sk --max-time 10 --resolve "$1:443:127.0.0.1" "https://$1$2"; }
code(){ curl -sk -o /dev/null -w '%{http_code}' --max-time 10 --resolve "$1:443:127.0.0.1" "https://$1$2"; }
plain(){ curl -s --max-time 10 --resolve "$1:80:127.0.0.1" "http://$1$2"; }
put(){ # site domain, file, contents: as the site's own user would upload it
  local root=/srv/own/sites/$1/public owner
  owner=$(stat -c %U /srv/own/sites/$1)
  printf '%s\n' "$3" > "$root/$2"; chown "$owner:$owner" "$root/$2"
}
SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
PW="${OWN_TEST_PASSWORD:-correct horse battery}"
for _ in 1 2; do
  CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
  sleep $(( 31 - $(date +%s) % 30 ))
done
check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
check "OpenLiteSpeed is the web server to begin with" "c $P/api/packages | jq -e '.web == \"openlitespeed\"' >/dev/null"

# Ubuntu 26.04: no Nginx or Apache yet (Ondřej Surý's PHP packages are signed
# with a key it refuses). The panel doesn't offer them, and says why if asked.
if [ "$(. /etc/os-release && echo "$VERSION_CODENAME")" = resolute ]; then
  check "Ubuntu 26.04: the choice isn't offered, with the reason" "c $P/api/packages | jq -e '.webChoice == false and (.webBlocked | test(\"26.04\"))' >/dev/null"
  R=$(post POST /api/webserver '{"to":"nginx"}')
  check "and asking for Nginx is refused, nothing installed" "echo \"\$R\" | jq -e '.error | test(\"available on Ubuntu 26.04\")' >/dev/null && ! dpkg -s nginx >/dev/null 2>&1"
  check "OpenLiteSpeed still serves" "pgrep -f 'lshttpd - main' >/dev/null"
  echo "== $pass passed, $fail failed"
  exit 0
fi

# a PHP site, a static site, and a forward to an app on this server
R=$(post POST /api/sites '{"domain":"php.web.test","kind":"php","phpVersion":"8.4"}'); PHPS=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)" >/dev/null
R=$(post POST /api/sites '{"domain":"static.web.test","kind":"static"}'); STAT=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)" >/dev/null
R=$(post POST /api/sites '{"domain":"app.web.test","kind":"proxy","proxyPort":41999}'); APP=$(echo "$R" | jq -r .siteId); job "$(echo "$R" | jq -r .job)" >/dev/null
check "made a PHP site, a static site and a forward" "[ -n \"$PHPS\" ] && [ \"$PHPS\" != null ] && [ \"$STAT\" != null ] && [ \"$APP\" != null ]"
put php.web.test index.php '<?php echo "php ", PHP_VERSION, " ", php_sapi_name(), " as ", posix_getpwuid(posix_geteuid())["name"], " path ", $_SERVER["REQUEST_URI"];'
put php.web.test .env 'SECRET=never-served'
# as WordPress and Laravel ship it: OpenLiteSpeed and Apache read it, Nginx has the same rule built in
put php.web.test .htaccess 'Header set X-Own-Htaccess yes
RewriteEngine On
RewriteCond %{REQUEST_FILENAME} !-f
RewriteCond %{REQUEST_FILENAME} !-d
RewriteRule . /index.php [L]'
# OpenLiteSpeed reads a new .htaccess when it restarts (as it does after any change in the panel)
/usr/local/lsws/bin/lswsctrl restart >/dev/null 2>&1; sleep 3
put static.web.test index.html 'static page here'
OWNER=$(stat -c %U /srv/own/sites/php.web.test)
mkdir -p /tmp/own-web-app && echo 'the app answers' > /tmp/own-web-app/index.html
(cd /tmp/own-web-app && exec python3 -m http.server 41999 --bind 127.0.0.1 >/dev/null 2>&1) &
APPPID=$!
sleep 1
mkdir -p /srv/own/acme/php.web.test && echo "acme-token-ok" > /srv/own/acme/php.web.test/own-test-token

# serves SERVER SAPI: the checks every web server must pass
# OpenLiteSpeed's main process: its LSB service shows inactive after a graceful
# restart (systemd loses track of the new main process), so this is what counts.
ols_runs(){ pgrep -f 'lshttpd - main' >/dev/null; }
serves(){
  local name=$1 sapi=$2
  check "$name: only $name runs" "$3"
  check "$name: PHP runs as the site's own user ($sapi)" "web php.web.test / | grep -Eq '^php 8\.4\.[0-9]+ $sapi as $OWNER'"
  check "$name: pretty links reach index.php" "web php.web.test /some/pretty/link | grep -q 'path /some/pretty/link'"
  check "$name: hidden files are never served" "[ \"\$(code php.web.test /.env)\" != 200 ] && ! web php.web.test /.env | grep -q never-served"
  check "$name: the static site answers" "web static.web.test / | grep -q 'static page here'"
  check "$name: the forward reaches the app" "web app.web.test / | grep -q 'the app answers'"
  check "$name: certificate checks are served over plain HTTP" "plain php.web.test /.well-known/acme-challenge/own-test-token | grep -q acme-token-ok"
  : > /srv/own/sites/static.web.test/logs/access.log 2>/dev/null
  web static.web.test /logged-$name >/dev/null; sleep 1
  check "$name: the site's own log is written" "grep -q 'logged-$name' /srv/own/sites/static.web.test/logs/access.log"
  check "$name: the panel says so" "c $P/api/packages | jq -e '.web == \"$name\"' >/dev/null"
}
switch(){
  local r; r=$(post POST /api/webserver "{\"to\":\"$1\"}")
  if job "$(echo "$r" | jq -r .job)"; then ok "switched to $1"; else bad "switch to $1: $r"; fi
}

echo "-- OpenLiteSpeed"
serves openlitespeed litespeed "ols_runs && ! systemctl is-active -q nginx && ! systemctl is-active -q apache2"

echo "-- Nginx"
start=$(date +%s); switch nginx; echo "     ($(( $(date +%s) - start )) s, installing Nginx and PHP-FPM included)"
serves nginx fpm-fcgi "systemctl is-active -q nginx && ! ols_runs && ! systemctl is-active -q apache2"
check "nginx: each PHP site has a pool of its own, as its own user" "grep -q '^user = $OWNER' /etc/php/8.4/fpm/pool.d/own-$PHPS.conf && ps -o user= -C php-fpm8.4 | grep -qx '$OWNER'"
check "nginx: it runs as nobody, like OpenLiteSpeed (site files need no change)" "ps -o user= -C nginx | grep -qx nobody"
check "nginx: it doesn't read .htaccess" "! curl -skI --resolve php.web.test:443:127.0.0.1 https://php.web.test/ | grep -qi x-own-htaccess"

echo "-- Apache"
switch apache
serves apache fpm-fcgi "systemctl is-active -q apache2 && ! systemctl is-active -q nginx && ! ols_runs"
check "apache: it reads .htaccess" "curl -skI --resolve php.web.test:443:127.0.0.1 https://php.web.test/ | grep -qi 'x-own-htaccess: yes'"
check "apache: it runs as nobody, like OpenLiteSpeed" "ps -o user= -C apache2 | grep -qx nobody"

echo "-- back to OpenLiteSpeed"
switch openlitespeed
serves openlitespeed litespeed "ols_runs && ! systemctl is-active -q nginx && ! systemctl is-active -q apache2"
check "the PHP-FPM pools are gone with the switch back" "[ -z \"\$(ls /etc/php/*/fpm/pool.d/own-*.conf 2>/dev/null)\" ] || ! systemctl is-active -q php8.4-fpm"
check "Doctor sees OpenLiteSpeed running (systemd knows it)" "c $P/api/doctor | jq -e '[.[] | select(.id | startswith(\"service-\"))] | length == 0' >/dev/null && c $P/api/doctor | jq -e '.[] | select(.id==\"services\") | .detail | test(\"lsws|lshttpd\")' >/dev/null"

echo "-- removing"
kill $APPPID 2>/dev/null
# (deleting a site answers straight away, with no job to follow)
for id in $PHPS $STAT $APP; do c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/sites/$id" >/dev/null; done
rm -rf /tmp/own-web-app /srv/own/acme/php.web.test
echo "== $pass passed, $fail failed"
