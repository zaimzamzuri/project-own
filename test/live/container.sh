#!/bin/bash
# A fresh Debian or Ubuntu in a systemd-nspawn container, booted with systemd
# and with a network of its own, to run the installer and the live suites in.
# GitHub's machines are never a fresh server: they come with web servers,
# databases and Docker, and some run a program of GitHub's own on port 443.
# Runs on any systemd host, as root.
#
#   container.sh up RELEASE SRC   Debian (bookworm, trixie) or Ubuntu (jammy,
#                                 noble) made with debootstrap (kept for the
#                                 next time), SRC's contents (install/, test/,
#                                 own) copied to /root/own-src inside, booted
#   container.sh run CMD...       a command inside, as root, its output here
#                                 and its exit status returned
#   container.sh down             stops it
set -u
M=own-debian
D=/var/lib/machines/$M
inside(){ systemd-run -M $M --wait --pipe -q --setenv=DEBIAN_FRONTEND=noninteractive "$@"; }
case "${1:-}" in
up)
  REL=${2:?release}; SRC=${3:?source folder}
  export DEBIAN_FRONTEND=noninteractive
  if ! command -v systemd-nspawn >/dev/null || ! command -v debootstrap >/dev/null; then
    apt-get install -y -q systemd-container debootstrap >/dev/null || exit 1
  fi
  B=/var/lib/machines/base-$REL
  case "$REL" in
    jammy|noble)
      FROM=http://ports.ubuntu.com/ubuntu-ports; [ "$(dpkg --print-architecture)" != amd64 ] || FROM=http://archive.ubuntu.com/ubuntu
      PARTS=main,universe ;;
    *) FROM=http://deb.debian.org/debian; PARTS=main ;;
  esac
  if [ ! -x $B/usr/bin/systemctl ]; then
    debootstrap --variant=minbase --components=$PARTS \
      --include=systemd,systemd-sysv,dbus,ca-certificates,curl,sudo,iproute2,procps,gnupg,kmod,iptables,nftables,openssh-server,cron,locales,jq,oathtool \
      "$REL" $B $FROM >/tmp/debootstrap.log 2>&1 </dev/null || { tail -20 /tmp/debootstrap.log; exit 1; }
    # updates and security fixes, as every real Ubuntu server has them
    [ $PARTS = main ] || printf 'deb %s %s main universe\n' $FROM "$REL" $FROM "$REL-updates" $FROM "$REL-security" > $B/etc/apt/sources.list
  fi
  machinectl terminate $M >/dev/null 2>&1; sleep 2
  rm -rf $D; cp -a $B $D   # a fresh system every time
  echo $M > $D/etc/hostname; echo "127.0.1.1 $M" >> $D/etc/hosts
  mkdir -p $D/root/own-src; cp -r "$SRC"/. $D/root/own-src/
  # a network of its own: 10.77.0.2 inside, 10.77.0.1 on the host, which
  # masquerades for it (systemd-networkd on both sides, fixed addresses: no
  # DHCP to wait for), with forwarding allowed even where Docker on the host
  # turned it off
  mkdir -p /etc/systemd/network $D/etc/systemd/network
  printf '[Match]\nName=ve-%s\n\n[Network]\nAddress=10.77.0.1/24\nIPMasquerade=ipv4\nLinkLocalAddressing=no\n' $M > /etc/systemd/network/10-own-debian.network
  printf '[Match]\nName=host0\n\n[Network]\nAddress=10.77.0.2/24\nGateway=10.77.0.1\nDNS=1.1.1.1\nLinkLocalAddressing=no\n' > $D/etc/systemd/network/10-host0.network
  systemctl enable systemd-networkd >/dev/null 2>&1; systemctl restart systemd-networkd
  sysctl -qw net.ipv4.ip_forward=1
  if command -v iptables >/dev/null; then
    iptables -C FORWARD -i ve-+ -j ACCEPT 2>/dev/null || iptables -I FORWARD -i ve-+ -j ACCEPT
    iptables -C FORWARD -o ve-+ -j ACCEPT 2>/dev/null || iptables -I FORWARD -o ve-+ -j ACCEPT
  fi
  systemctl --root=$D enable systemd-networkd >/dev/null 2>&1
  printf 'nameserver 1.1.1.1\nnameserver 8.8.8.8\n' > $D/etc/resolv.conf
  # Docker inside needs the kernel keyring and bpf calls nspawn filters out,
  # and to make device files when an image has some of its own (n8n's has a
  # /dev/console); Tailscale needs /dev/net/tun
  systemd-run --quiet --unit=own-debian-container \
    systemd-nspawn --boot --directory=$D --machine=$M --resolv-conf=off --network-veth --capability=all \
      --system-call-filter='add_key keyctl bpf' --bind=/dev/net/tun \
      --property=Delegate=yes --property='DeviceAllow=/dev/net/tun rwm' --property='DeviceAllow=char-* m'
  st=""
  for _ in $(seq 1 90); do
    st=$(inside systemctl is-system-running 2>/dev/null)
    case "$st" in running|degraded) break ;; esac; sleep 1
  done
  for _ in $(seq 1 60); do inside curl -sf -m 5 -o /dev/null https://deb.debian.org/ 2>/dev/null && break; sleep 2; done
  inside systemctl reset-failed 2>/dev/null
  echo "$M is up ($st): $(inside bash -c '. /etc/os-release; echo "$PRETTY_NAME $(dpkg --print-architecture)"')"
  inside systemctl --failed --no-legend --plain | sed 's/^/  failed unit: /'
  ;;
run) shift; inside "$@" ;;
down) machinectl terminate $M ;;
*) echo "usage: container.sh up RELEASE SRC | run CMD... | down"; exit 2 ;;
esac
