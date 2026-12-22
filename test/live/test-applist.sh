#!/bin/bash
# One app or language at a version that isn't on the app list yet: installed
# at the version servers have now and brought up to it, for what Project OWN
# updates, then installed at it from nothing. The app list's workflow
# (.github/workflows/app-list.yml) runs this on a fresh server before it
# lists a version. Run right after install/install.sh, or after e2e.sh:
#
#   test-applist.sh KEY CANDIDATE.json
#
# KEY is docker/n8n, php/wordpress, runtime/node@22 and so on, and
# CANDIDATE.json a list with only that version in it (tools/applist makes
# them). Internet access.
set -u
KEY=${1:?which app}; NEW=${2:?a list with the version to try}
KIND=${KEY%%/*}; NAME=${KEY#*/}
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }
P=https://127.0.0.1:8443
J=/tmp/jar-applist; rm -f $J
c()  { curl -sk -b $J -c $J "$@"; }
post(){ c -X "$1" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${CSRF:-}" "$P$2" -d "$3"; }
job(){ # wait for a job; its last lines, and why if it failed
  local id=$1 st
  for _ in $(seq 1 5400); do
    st=$(c "$P/api/jobs/$id" | jq -r .status)
    [ "$st" != running ] && break
    sleep 1
  done
  if [ "$st" = "done" ]; then c "$P/api/jobs/$id" | jq -r .log | grep -v '^    ' | tail -2 | sed 's/^/     | /'; return 0; fi
  c "$P/api/jobs/$id" | jq -r '.log + "\nerror: " + (.error // "")' | tail -15 | sed 's/^/     /'
  return 1
}
result(){ c "$P/api/jobs/$1" | jq -r ".result$2 // empty"; }
# shellcheck disable=SC2120 # the page asked for is its front page without one
page(){ curl -sk -L --max-time 30 --resolve "$D:443:127.0.0.1" --resolve "$D:80:127.0.0.1" "https://$D${1:-/}"; }
code(){ curl -sk -o /dev/null -w '%{http_code}' --max-time 30 --resolve "$D:443:127.0.0.1" "https://$D/"; }
end(){ echo "== $pass passed, $fail failed"; exit "$((fail > 0))"; }
D=app.own.test
candidate(){ install -m 644 "$NEW" /etc/own/app-list.json; }
rm -f /etc/own/app-list.json

PW="${OWN_TEST_PASSWORD:-correct horse battery}"
if c $P/api/setup/status | jq -e '.hasOwner == false' >/dev/null; then
  post POST /api/setup/begin "{\"token\":\"$(cat /var/lib/own/setup-token)\"}" >/dev/null
  SECRET=$(post POST /api/setup/owner "{\"username\":\"boss\",\"password\":\"$PW\"}" | jq -r .secret)
  CSRF=$(post POST /api/setup/totp "{\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
  # only what the app needs: a web server and backups, with PHP and MariaDB for a PHP app
  SET=static; [ "$KIND" = php ] && SET=wordpress
  if job "$(post POST /api/setup/preset "{\"preset\":\"$SET\"}" | jq -r .job)"; then ok "server set up"; else bad "set the server up"; end; fi
  post POST /api/setup/finish '{}' >/dev/null; post POST /api/firewall/confirm '{}' >/dev/null
else
  SECRET=$(jq -r '.users[] | select(.username=="boss") | .totpSecret' /var/lib/own/state.json)
  for _ in 1 2; do
    CSRF=$(post POST /api/login "{\"username\":\"boss\",\"password\":\"$PW\",\"code\":\"$(oathtool --totp -b "$SECRET")\"}" | jq -r .csrf)
    [ -n "$CSRF" ] && [ "$CSRF" != null ] && break
    sleep $(( 31 - $(date +%s) % 30 ))
  done
  check "signed in" "[ -n \"$CSRF\" ] && [ \"$CSRF\" != null ]"
fi

# --- Docker apps ---

now(){ c "$P/api/apps" | jq -r --arg id "$ID" ".installed[] | select(.id==\$id) | $1"; }
app_install(){ # sets ID
  local body="{\"name\":\"$NAME\",\"domain\":\"$D\",\"anyway\":true}" R
  case $NAME in minecraft-*) body="{\"name\":\"$NAME\",\"eula\":true,\"memoryMb\":1024,\"anyway\":true}" ;; esac
  R=$(post POST /api/apps "$body"); ID=$(echo "$R" | jq -r .appId)
  [ "$ID" != null ] || { echo "     $R"; return 1; }
  job "$(echo "$R" | jq -r .job)"
}
app_steady(){ # it answers, and a minute later still does, without having stopped
  sleep 60
  check "it's still running after a minute, and never stopped" "[ \"\$(now .status.running)\" = true ] && ! docker inspect -f '{{.RestartCount}}' \$(docker ps -aq --filter name=own-$ID-) | grep -qv '^0\$'"
  case $NAME in
    minecraft-*) ;;
    *) check "it answers at its address ($(code))" "[ \"\$(code)\" != 000 ] && [ \"\$(code)\" -lt 500 ]" ;;
  esac
}
docker_app(){
  local to from J2
  to=$(jq -r --arg n "$NAME" '.docker[$n][0].version' "$NEW")
  if [ "$NAME" = roundcube ]; then job "$(post POST /api/packages/install '{"names":["mail"]}' | jq -r .job)" || bad "install email, which webmail needs"; fi
  if app_install; then
    from=$(now .version); ok "installed $NAME $from, the version servers have now"
    candidate
    check "the panel says $to is out" "[ \"\$(now 'select(.updateAvailable) | .latest')\" = '$to' ] || [ '$from' = '$to' ]"
    J2=$(post POST "/api/apps/$ID/update" '{}' | jq -r .job)
    if job "$J2"; then ok "updated it"; else bad "update it"; fi
    check "it runs $to" "[ \"\$(now .version)\" = '$to' ]"
    [ "$from" = "$to" ] || check "a safety snapshot of $from was taken first" "[ -n \"\$(result $J2 .safetySnapshot)\" ]"
    app_steady
  else
    bad "install the version servers have now"
  fi
  job "$(c -X DELETE -H "X-CSRF-Token: $CSRF" "$P/api/apps/$ID?deleteData=1" | jq -r .job)" >/dev/null || bad "remove it"
  candidate
  if app_install; then ok "installed $to from nothing"; else bad "install $to from nothing"; return; fi
  check "it's $to" "[ \"\$(now .version)\" = '$to' ]"
  app_steady
}

# --- one-click PHP apps ---

php_install(){ # APP: sets SITE and RES
  local R
  R=$(post POST /api/sites "{\"domain\":\"$D\",\"kind\":\"php\",\"phpVersion\":\"8.4\"}"); SITE=$(echo "$R" | jq -r .siteId)
  job "$(echo "$R" | jq -r .job)" >/dev/null || return 1
  R=$(post POST "/api/sites/$SITE/phpapp" "{\"app\":\"$1\",\"title\":\"Test shop\",\"email\":\"admin@example.com\"}")
  RES=$(echo "$R" | jq -r .job); job "$RES"
}
php_works(){ # APP: its page is its own
  case $1 in
    wordpress) check "it serves the blog, and its sign-in page" "page | grep -q 'Test shop' && page /wp-login.php | grep -q user_login" ;;
    joomla) check "it serves the site, and its admin" "page | grep -qi 'Test shop' && page /administrator/ | grep -qi joomla" ;;
    mediawiki) check "it serves the wiki" "page '/index.php?title=Main_Page' | grep -q 'Test shop'" ;;
    nextcloud) check "it says it's installed" "page /status.php | jq -e '.installed == true and .needsDbUpgrade == false' >/dev/null" ;;
    drupal) check "its installer answers" "page /core/install.php | grep -qi drupal" ;;
    matomo) check "its installer answers" "page | grep -qi matomo" ;;
    venturi) check "its Studio sign-in page answers" "page /studio/login | grep -q 'name=\"email\"'" ;;
  esac
}
php_app(){
  local app=$NAME to
  to=$(jq -r --arg n "$NAME" '.php[$n][0].version' "$NEW")
  [ "$app" = wp-cli ] && app=wordpress # it's what installs WordPress
  if [ "$app" = venturi ]; then # the one Project OWN updates
    if php_install venturi; then
      ok "installed Venturi $(result "$RES" .version), the version servers have now"
      candidate
      check "the panel says $to is out" "[ \"\$(c $P/api/sites/$SITE/phpapp | jq -r '.app | select(.newer) | .newest')\" = '$to' ]"
      if job "$(post POST "/api/sites/$SITE/phpapp/update" '{}' | jq -r .job)"; then ok "updated it"; else bad "update it"; fi
      check "it runs $to" "[ \"\$(c $P/api/sites/$SITE/phpapp | jq -r .app.version)\" = '$to' ]"
      php_works venturi
    else
      bad "install the version servers have now"
    fi
    D=new.own.test
  fi
  candidate
  if php_install "$app"; then ok "installed $app from nothing"; else bad "install $app from nothing"; return; fi
  if [ "$NAME" = wp-cli ]; then check "with wp-cli $to" "[ -s /opt/own/tools/wp-cli-$to.phar ]"; else check "it's $to" "[ \"\$(result $RES .version)\" = '$to' ]"; fi
  php_works "$app"
}

# --- languages ---

runtime(){
  local lang=${NAME%@*} line=${NAME#*@} to start site root owner
  to=$(jq -r --arg l "$lang" --arg n "$line" '[.runtimes[] | select(.runtime==$l and .line==$n)][0].version' "$NEW")
  case $lang in
    node) start="node app.js" ;; python) start="python app.py" ;; ruby) start="ruby app.rb" ;; bun) start="bun app.ts" ;;
    deno) start="deno run --allow-net --allow-env app.ts" ;; go) start="go run ." ;; java) start="java App.java" ;;
  esac
  # a line servers don't have yet is only installed
  c "$P/api/runtimes" | jq -e --arg l "$lang" --arg n "$line" '.kinds[] | select(.kind.name==$l) | .lines | index($n) != null' >/dev/null || candidate
  R=$(post POST /api/sites "{\"domain\":\"$D\",\"kind\":\"$lang\",\"runtime\":\"$NAME\",\"start\":\"$start\"}"); site=$(echo "$R" | jq -r .siteId)
  if job "$(echo "$R" | jq -r .job)"; then ok "made a site on $NAME"; else bad "make a site on $NAME"; return; fi
  root=/srv/own/sites/$D/public; owner=$(stat -c %U /srv/own/sites/$D)
  case $lang in
    node) echo 'require("http").createServer((q, s) => s.end("runs " + process.versions.node)).listen(process.env.PORT, "127.0.0.1")' > $root/app.js ;;
    bun) echo 'Bun.serve({ port: process.env.PORT, hostname: "127.0.0.1", fetch: () => new Response("runs " + Bun.version) })' > $root/app.ts ;;
    deno) echo 'Deno.serve({ port: Number(Deno.env.get("PORT")), hostname: "127.0.0.1" }, () => new Response("runs " + Deno.version.deno))' > $root/app.ts ;;
    python) cat > $root/app.py <<'PY'
import http.server, os, ssl, sqlite3, sys
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.end_headers(); self.wfile.write(("runs " + sys.version.split()[0]).encode())
http.server.HTTPServer(("127.0.0.1", int(os.environ["PORT"])), H).serve_forever()
PY
    ;;
    ruby) cat > $root/app.rb <<'RB'
require "socket"; require "openssl"; require "yaml"
server = TCPServer.new("127.0.0.1", ENV["PORT"].to_i)
loop { s = server.accept; while (l = s.gets) && l != "\r\n"; end; b = "runs #{RUBY_VERSION}"; s.print "HTTP/1.1 200 OK\r\nContent-Length: #{b.bytesize}\r\nConnection: close\r\n\r\n#{b}"; s.close }
RB
    ;;
    go) printf 'module own.test/app\n\ngo 1.22\n' > $root/go.mod; cat > $root/main.go <<'GO'
package main

import ("fmt"; "net/http"; "os"; "runtime"; "strings")

func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "runs ", strings.TrimPrefix(runtime.Version(), "go")) })
	http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"), nil)
}
GO
    ;;
    java) cat > $root/App.java <<'JAVA'
import com.sun.net.httpserver.HttpServer;
import java.net.InetSocketAddress;

public class App {
    public static void main(String[] a) throws Exception {
        HttpServer s = HttpServer.create(new InetSocketAddress("127.0.0.1", Integer.parseInt(System.getenv("PORT"))), 0);
        byte[] b = ("runs " + System.getProperty("java.runtime.version")).getBytes();
        s.createContext("/", x -> { x.sendResponseHeaders(200, b.length); x.getResponseBody().write(b); x.close(); });
        s.start();
    }
}
JAVA
    ;;
  esac
  chown -R "$owner:$owner" $root/*
  answers(){ for _ in $(seq 1 90); do [ "$(page)" = "runs $1" ] && return 0; sleep 1; done; return 1; }
  job "$(post POST "/api/sites/$site/app/restart" '{}' | jq -r .job)" >/dev/null
  have=$(c "$P/api/runtimes/here" | jq -r --arg l "$lang" --arg n "$line" '.runtimes[] | select(.runtime==$l and .line==$n) | .version')
  answers "$have"; check "its app runs on $have ($(page))" "[ \"\$(page)\" = 'runs $have' ]"
  if [ "$have" != "$to" ]; then
    candidate
    if job "$(post POST /api/runtimes/update "{\"runtime\":\"$lang\",\"line\":\"$line\"}" | jq -r .job)"; then ok "updated it"; else bad "update it"; fi
    answers "$to"
  fi
  check "its app runs on $to ($(page))" "[ \"\$(page)\" = 'runs $to' ]"
  # the language's own tools
  case $lang in
    node) check "npm works" "PATH=/opt/own/runtimes/node-$line/bin:\$PATH npm --version | grep -q '^[0-9]'" ;;
    python) check "pip works in the site's own environment" "runuser -u $owner -- /srv/own/sites/$D/venv/bin/pip --version | grep -q '^pip '" ;;
    ruby) check "gem and bundler work" "PATH=/opt/own/runtimes/ruby-$line/bin:\$PATH gem --version | grep -q '^[0-9]' && PATH=/opt/own/runtimes/ruby-$line/bin:\$PATH bundle --version | grep -q '[0-9]'" ;;
  esac
}

case $KIND in
  docker) docker_app ;;
  php) php_app ;;
  runtime) runtime ;;
  *) bad "$KEY isn't something the app list has" ;;
esac
rm -f /etc/own/app-list.json
end
