#!/bin/bash
# Live firewall test, part run inside WSL. Usage: test-fw.sh step
set -u
case "$1" in
  open)    own helper-run firewall.apply '{"ports":["80/tcp","443/tcp","443/udp"],"panelPort":8443,"autoRevert":false}' ;;
  close80) own helper-run firewall.apply '{"ports":["443/tcp"],"panelPort":8443,"autoRevert":true}' ;;
  timer)   systemctl list-timers --all --no-pager | grep -c own-firewall-revert ;;
  revert)  systemctl start own-firewall-revert.service; sleep 1; nft list table inet own_filter | grep -c 'dport 80 accept' ;;
  confirm) own helper-run firewall.confirm; systemctl list-timers --all --no-pager | grep -c own-firewall-revert ;;
  rules)   nft list table inet own_filter ;;
  local)   curl -fsS -o /dev/null -w '%{http_code}' -H 'Host: shop.test.local' http://127.0.0.1/ ;;
  ip)      hostname -I | awk '{print $1}' ;;
  unit)    systemctl is-enabled own-firewall.service ;;
esac
