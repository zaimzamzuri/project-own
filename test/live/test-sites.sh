#!/bin/bash
# Live test of the web server side: takeover, two sites, isolation, rollback.
set -u
pass=0; fail=0
ok()   { echo "PASS $*"; pass=$((pass+1)); }
bad()  { echo "FAIL $*"; fail=$((fail+1)); }
check(){ if eval "$2"; then ok "$1"; else bad "$1"; fi; }

A='{"id":"site0001","domain":"shop.test.local","aliases":["www.shop.test.local"],"kind":"php","phpVersion":"8.3","sysUser":"own_site0001"}'
B='{"id":"site0002","domain":"static.test.local","kind":"static","sysUser":"own_site0002"}'

own helper-run ols.apply '{"ServerName":"wsltest","Sites":[]}' >/tmp/o 2>&1 && ok "takeover with no sites" || { bad "takeover"; cat /tmp/o; }
check "admin console (7080) is off" "! ss -ltn | grep -q ':7080 '"
check "default page answers on port 80" "curl -fsS http://127.0.0.1/ | grep -q 'No site here yet'"

own helper-run site.prepare "$A" >/tmp/o 2>&1 && ok "prepare php site" || { bad "prepare php site"; cat /tmp/o; }
own helper-run site.prepare "$B" >/tmp/o 2>&1 && ok "prepare static site" || { bad "prepare static site"; cat /tmp/o; }
own helper-run ols.apply "{\"ServerName\":\"wsltest\",\"Sites\":[$A,$B]}" >/tmp/o 2>&1 && ok "apply two sites" || { bad "apply two sites"; cat /tmp/o; }

cat > /srv/own/sites/shop.test.local/public/info.php <<'EOF'
<?php
echo "user=" . get_current_user() . " uid=" . posix_geteuid() . " php=" . PHP_VERSION . "\n";
echo "other=" . (@file_get_contents('/srv/own/sites/static.test.local/public/index.html') === false ? "blocked" : "READABLE") . "\n";
echo "basedir=" . ini_get('open_basedir') . "\n";
EOF
chown own_site0001:nogroup /srv/own/sites/shop.test.local/public/info.php
out=$(curl -fsS -H 'Host: shop.test.local' http://127.0.0.1/info.php)
echo "     php says: $(echo "$out" | tr '\n' ' ')"
check "php runs as the site's own user" "echo \"\$out\" | grep -q \"uid=$(id -u own_site0001)\""
check "php can't read the other site" "echo \"\$out\" | grep -q 'other=blocked'"
check "alias answers" "curl -fsS -H 'Host: www.shop.test.local' http://127.0.0.1/ | grep -q 'shop.test.local is ready'"
check "static site answers" "curl -fsS -H 'Host: static.test.local' http://127.0.0.1/ | grep -q 'static.test.local is ready'"
check "static site doesn't run php" "! curl -fsS -H 'Host: static.test.local' http://127.0.0.1/index.php 2>/dev/null | grep -q '<?php'"
check "https works (temporary certificate)" "curl -ksS --resolve shop.test.local:443:127.0.0.1 https://shop.test.local/ | grep -q 'shop.test.local is ready'"
check "unknown host gets the default page" "curl -fsS -H 'Host: nothing.test.local' http://127.0.0.1/ | grep -q 'No site here yet'"
check "site dir is 2750 and not world-readable" "[ \$(stat -c %a /srv/own/sites/shop.test.local) = 2750 ]"

# a broken config must be refused and rolled back
cp /usr/local/lsws/conf/httpd_config.conf /tmp/before.conf
own helper-run ols.apply '{"ServerName":"bad name {","Sites":[]}' >/tmp/o 2>&1 && bad "bad server name accepted" || ok "bad server name refused"
check "config unchanged after refusal" "cmp -s /tmp/before.conf /usr/local/lsws/conf/httpd_config.conf"
own helper-run ols.apply "{\"ServerName\":\"wsltest\",\"Sites\":[{\"id\":\"site0003\",\"domain\":\"x.test.local\",\"kind\":\"php\",\"phpVersion\":\"8.6\",\"sysUser\":\"own_site0003\"}]}" >/tmp/o 2>&1 && bad "missing PHP accepted" || ok "missing PHP version refused: $(tail -1 /tmp/o)"
check "sites still served after refusals" "curl -fsS -H 'Host: shop.test.local' http://127.0.0.1/ | grep -q ready"

echo "== $pass passed, $fail failed"
