#!/usr/bin/env bash
# Project OWN installer.
#
#   curl -fsSL https://zaimzamzuri.my/project-own/install | sudo bash
#   curl -fsSL https://zaimzamzuri.my/project-own/install | sudo bash -s -- --minimal
#
# It checks this server, installs only what the panel itself needs, sets up
# the panel and its helper as services, and prints a one-time setup link.
# Running it again is safe: it picks up where it stopped, or upgrades.
#
# Options:
#   --minimal          skip swap and automatic security updates (bare minimum)
#   --binary=PATH      use a local own binary instead of downloading one
#   --version=VERSION  install a specific release (default: latest)
#   --port=PORT        panel port (default 8443)
#   --web=SERVER       the web server: openlitespeed (the default), nginx or
#                        apache; switch later on the panel's Packages page
#   --force            install even if another web server or panel is found
#   --desktop          for your own computer (Project OWN Desktop: in WSL on
#                        Windows; --desktop=mac on a Mac): the panel listens
#                        only on this machine, and you sign in with
#                        `sudo own desktop-link` instead of a setup link
#   --download-only=DIR  only download and check the program into DIR, for
#                        servers without internet access; then use --binary
#   --proxy=URL        reach the internet through an HTTP proxy, such as
#                        http://proxy.example.com:3128: for apt, downloads,
#                        updates and offsite copies (--proxy=off to stop)
set -euo pipefail

OWN_REPO="zaimzamzuri/project-own"
OWN_VERSION="latest"
DOWNLOAD_ONLY=""
BINARY=""
PORT="8443"
MINIMAL=0
FORCE=0
WEB=""
DESKTOP=0
ON="" # the computer a desktop install is on: mac, or empty for a Windows PC
PROXY=""
if [ -f /etc/own/desktop ]; then # stays a desktop install on upgrades
  DESKTOP=1
  if grep -qx "on=mac" /etc/own/desktop; then ON=mac; fi
fi
for arg in "$@"; do
  case "$arg" in
    --minimal) MINIMAL=1 ;;
    --force) FORCE=1 ;;
    --desktop) DESKTOP=1 ;;
    --desktop=mac) DESKTOP=1; ON=mac ;;
    --binary=*) BINARY="${arg#*=}" ;;
    --version=*) OWN_VERSION="${arg#*=}" ;;
    --download-only=*) DOWNLOAD_ONLY="${arg#*=}" ;;
    --port=*) PORT="${arg#*=}" ;;
    --web=*) WEB="${arg#*=}" ;;
    --proxy=*) PROXY="${arg#*=}" ;;
    -h|--help) sed -n '2,28p' "$0" 2>/dev/null || true; exit 0 ;;
    *) echo "Unknown option: $arg" >&2; exit 2 ;;
  esac
done

bold=$(printf '\033[1m'); green=$(printf '\033[32m'); red=$(printf '\033[31m'); reset=$(printf '\033[0m')
[ -t 1 ] || { bold=""; green=""; red=""; reset=""; }
step() { printf '%s==>%s %s\n' "$bold" "$reset" "$*"; }
ok()   { printf '    %s✓%s %s\n' "$green" "$reset" "$*"; }
fail() { printf '\n%sProject OWN can'"'"'t be installed:%s %s\n' "$red" "$reset" "$*" >&2; exit 1; }

export DEBIAN_FRONTEND=noninteractive LC_ALL=C.UTF-8
STATE_DIR=/var/lib/own
MARK="$STATE_DIR/.installed"
case "$OWN_VERSION" in latest|v*) ;; *) OWN_VERSION="v$OWN_VERSION" ;; esac

# An HTTP proxy for everything that goes out, given now or kept from before.
[ -z "$PROXY" ] && [ -f /etc/own/proxy ] && PROXY=$(cat /etc/own/proxy)
case "$PROXY" in
  ''|off) ;;
  http://*|https://*)
    case "$PROXY" in *[[:space:]\"\'\\]*) fail "the proxy address can't have spaces, quotes or backslashes" ;; esac
    export http_proxy="$PROXY" https_proxy="$PROXY" HTTP_PROXY="$PROXY" HTTPS_PROXY="$PROXY"
    export no_proxy="localhost,127.0.0.1,::1" NO_PROXY="localhost,127.0.0.1,::1" ;;
  *) fail "--proxy must look like http://proxy.example.com:3128 (or off)" ;;
esac

# Releases from v0.21.1 on are signed with Project OWN's release key, an
# Ed25519 key that only the release workflow holds; this is its public half
# (also in install/release-key.pem and in the program itself). The checksum
# list must carry a good signature before anything in it is trusted.
OWN_RELEASE_KEY='-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAsCNPufe4G7JEZIKKMgHQuczsHUUqMan48y3Ni6LP94o=
-----END PUBLIC KEY-----'
FIRST_SIGNED="v0.21.1"
OWN_TAG=""
SIGNED=0

# older A B: is release A older than release B (v0.21.0, v0.21.1)?
older() { [ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n 1)" = "$1" ]; }

# fetch_own DIR: download this server's program and the release's checksum
# list into DIR, check the list's signature, and refuse a download that
# doesn't match its checksum.
fetch_own() {
  local dir=$1 tag=$OWN_VERSION base_url want got key
  if [ "$tag" = "latest" ]; then
    # GitHub's "latest release" page leads to the release by name.
    tag=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$OWN_REPO/releases/latest") ||
      fail "couldn't reach GitHub to find the latest release"
    tag=${tag##*/}
  fi
  case "$tag" in
    *[!0-9A-Za-z.-]*) fail "couldn't tell which release to install ($tag)" ;;
    v[0-9]*.[0-9]*.[0-9]*) ;;
    *) fail "couldn't tell which release to install ($tag)" ;;
  esac
  base_url="https://github.com/$OWN_REPO/releases/download/$tag"
  curl -fsSL -o "$dir/own" "$base_url/own-linux-$ARCH" || fail "couldn't download Project OWN ($tag, $ARCH)"
  curl -fsSL -o "$dir/SHA256SUMS" "$base_url/SHA256SUMS" || fail "couldn't download the checksum list"
  if curl -fsSL -o "$dir/SHA256SUMS.sig" "$base_url/SHA256SUMS.sig" 2>/dev/null; then
    command -v openssl >/dev/null 2>&1 || fail "openssl is needed to check the release's signature: apt-get install openssl"
    key=$(mktemp)
    printf '%s\n' "$OWN_RELEASE_KEY" > "$key"
    if ! openssl pkeyutl -verify -pubin -inkey "$key" -rawin -in "$dir/SHA256SUMS" -sigfile "$dir/SHA256SUMS.sig" >/dev/null 2>&1; then
      rm -f "$key"
      fail "the release's signature doesn't match Project OWN's release key, so nothing was installed"
    fi
    rm -f "$key"
    SIGNED=1
  elif older "$tag" "$FIRST_SIGNED"; then
    SIGNED=0 # made before releases were signed: its checksum list is all there is
  else
    fail "$tag has no signature, so it wasn't installed"
  fi
  want=$(awk -v f="own-linux-$ARCH" '$2==f {print $1}' "$dir/SHA256SUMS")
  got=$(sha256sum "$dir/own" | awk '{print $1}')
  if [ -z "$want" ] || [ "$want" != "$got" ]; then fail "the download didn't match its checksum, so it wasn't installed"; fi
  chmod 0755 "$dir/own"
  OWN_TAG=$tag
}

# checked: how the download was checked, for the messages below.
checked() {
  if [ "$SIGNED" = 1 ]; then echo "signature and checksum checked"
  else echo "checksum checked; $OWN_TAG was made before releases were signed"; fi
}

if [ -n "$DOWNLOAD_ONLY" ]; then
  ARCH=$(dpkg --print-architecture 2>/dev/null || uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
  mkdir -p "$DOWNLOAD_ONLY" && fetch_own "$DOWNLOAD_ONLY"
  ok "Downloaded $DOWNLOAD_ONLY/own ($OWN_TAG, $ARCH; $(checked)). Copy it to the server and run this installer with --binary=PATH."
  exit 0
fi

# ---------------------------------------------------------------- checks
step "Checking this server"
[ "$(id -u)" -eq 0 ] || fail "run it as root, for example: curl -fsSL https://zaimzamzuri.my/project-own/install | sudo bash"
[ -r /etc/os-release ] || fail "this doesn't look like Debian or Ubuntu"
# Read os-release in a subshell: it defines VERSION, NAME and others that
# would otherwise overwrite this script's own settings.
# shellcheck source=/dev/null
OS_CODENAME=$(. /etc/os-release && echo "${VERSION_CODENAME:-}")
# shellcheck source=/dev/null
OS_NAME=$(. /etc/os-release && echo "${PRETTY_NAME:-this system}")
case "$OS_CODENAME" in
  trixie|bookworm|resolute|noble|jammy) ok "$OS_NAME" ;;
  *) fail "$OS_NAME isn't supported yet. Use Debian 12 or 13, or Ubuntu 22.04, 24.04 or 26.04." ;;
esac
ARCH=$(dpkg --print-architecture)
case "$ARCH" in amd64|arm64) ok "Processor: $ARCH" ;; *) fail "the $ARCH processor type isn't supported (amd64 and arm64 are)" ;; esac
[ -d /run/systemd/system ] || fail "systemd isn't running. On WSL, add [boot] systemd=true to /etc/wsl.conf and restart it."
MEM_MB=$(awk '/MemTotal/ {print int($2/1024)}' /proc/meminfo)
[ "$MEM_MB" -ge 400 ] || fail "this server has ${MEM_MB} MB of memory; Project OWN needs at least 512 MB"
ok "Memory: ${MEM_MB} MB"
case "$PORT" in ''|*[!0-9]*) fail "--port must be a number" ;; esac
case "$WEB" in ''|openlitespeed|nginx|apache) ;; *) fail "--web must be openlitespeed, nginx or apache" ;; esac
if [ "$OS_CODENAME" = resolute ] && { [ "$WEB" = nginx ] || [ "$WEB" = apache ]; }; then
  fail "Nginx and Apache aren't available on Ubuntu 26.04 yet (the PHP they use is signed with a key it no longer accepts); leave out --web to use OpenLiteSpeed"
fi
VIRT=$(systemd-detect-virt 2>/dev/null || echo none)
case "$VIRT" in
  openvz) fail "this server runs on OpenVZ, where the firewall and other features don't work. Choose a KVM-based server." ;;
  lxc|lxc-libvirt) printf '    Note: this is an LXC container; the firewall and swap may be limited.\n' ;;
esac

if [ ! -f "$MARK" ] && [ "$FORCE" -eq 0 ]; then
  found=""
  for p in /usr/local/cpanel /usr/local/hestia /usr/local/vesta /usr/local/CyberCP /usr/local/directadmin /www/server/panel /opt/cloudpanel; do
    [ -e "$p" ] && found="$found $p"
  done
  for pkg in apache2 nginx caddy; do
    dpkg-query -W -f='${Status}' "$pkg" 2>/dev/null | grep -q "install ok installed" && found="$found $pkg"
  done
  if [ -e /usr/local/lsws ] && [ ! -e /etc/apt/sources.list.d/own-litespeed.list ]; then found="$found openlitespeed"; fi
  [ -z "$found" ] || fail "this server already has:$found. Project OWN is made for a fresh server. To install anyway, add --force."
  for p in 80 443 "$PORT"; do
    if ss -Hltn "sport = :$p" 2>/dev/null | grep -q .; then
      fail "something is already using port $p. Project OWN is made for a fresh server; add --force to install anyway."
    fi
  done
  ok "Fresh server, nothing in the way"
fi

# ---------------------------------------------------------------- packages
step "Installing the basics"
# Wait (up to 10 minutes) if automatic updates hold the package lock, as
# they often do on a freshly started cloud server.
apt_wait() {
  for _ in $(seq 1 60); do
    out=$(apt-get -o DPkg::Lock::Timeout=600 "$@" 2>&1) && return 0
    case "$out" in *"Could not get lock"*|*"Unable to lock"*) sleep 10 ;; *) echo "$out" | tail -3 >&2; return 1 ;; esac
  done
  return 1
}
if [ -n "$PROXY" ] && [ "$PROXY" != off ]; then
  printf '// Set by Project OWN (--proxy): reach the package servers through this proxy.\nAcquire::http::Proxy "%s";\nAcquire::https::Proxy "%s";\n' "$PROXY" "$PROXY" > /etc/apt/apt.conf.d/90own-proxy
  ok "Through the proxy $PROXY"
elif [ "$PROXY" = off ]; then
  rm -f /etc/apt/apt.conf.d/90own-proxy
fi
apt_wait update -q || fail "couldn't refresh the package lists; check the internet connection${PROXY:+ and the proxy}"
base="ca-certificates curl nftables"
[ "$MINIMAL" -eq 1 ] || base="$base unattended-upgrades"
# shellcheck disable=SC2086
apt_wait install -y -q --no-install-recommends $base || fail "couldn't install: $base"
ok "$base"
if [ "$MINIMAL" -eq 0 ]; then
  cat > /etc/apt/apt.conf.d/20auto-upgrades <<'EOF'
// Set by Project OWN: install security updates automatically.
APT::Periodic::Update-Package-Lists "1";
APT::Periodic::Unattended-Upgrade "1";
EOF
  ok "Automatic security updates on"
fi

if [ "$MINIMAL" -eq 0 ] && [ "$MEM_MB" -lt 2048 ] && [ "$(awk 'NR>1' /proc/swaps | wc -l)" -eq 0 ] && [ "$VIRT" != "wsl" ] && [ "$VIRT" != "lxc" ]; then
  size=$(( MEM_MB < 1024 ? 1024 : 2048 ))
  if fallocate -l "${size}M" /swapfile 2>/dev/null || dd if=/dev/zero of=/swapfile bs=1M count="$size" status=none; then
    chmod 600 /swapfile && mkswap -q /swapfile >/dev/null && swapon /swapfile && \
      { grep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap sw 0 0' >> /etc/fstab; }
    sysctl -q -w vm.swappiness=10 >/dev/null; echo 'vm.swappiness=10' > /etc/sysctl.d/90-own-swap.conf
    ok "Added ${size} MB of swap as a safety margin"
  fi
fi

# ---------------------------------------------------------------- the program
step "Installing Project OWN"
getent group own >/dev/null || groupadd --system own
id own >/dev/null 2>&1 || useradd --system --gid own --home-dir "$STATE_DIR" --no-create-home --shell /usr/sbin/nologin --comment "Project OWN panel" own
install -d -m 0700 -o own -g own "$STATE_DIR"
install -d -m 0755 /etc/own
# The web server, chosen now for a new server; later, on the Packages page.
if [ -n "$WEB" ] && [ ! -f "$MARK" ]; then
  if [ "$WEB" = openlitespeed ]; then rm -f /etc/own/webserver; else echo "$WEB" > /etc/own/webserver; fi
  ok "Web server: $WEB (installed with the first sites)"
fi
PANEL_ADDR=""
if [ "$DESKTOP" -eq 1 ]; then
  # On your own computer the panel answers only this machine (WSL passes
  # localhost through to Windows, and the Mac app to macOS), so it needs no
  # setup link or two-factor.
  echo "Project OWN Desktop: the panel listens on localhost only." > /etc/own/desktop
  [ -z "$ON" ] || echo "on=$ON" >> /etc/own/desktop
  PANEL_ADDR="127.0.0.1"
fi
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
if [ -n "$BINARY" ]; then
  [ -f "$BINARY" ] || fail "$BINARY doesn't exist"
  cp "$BINARY" "$tmp/own"
else
  fetch_own "$tmp"
  ok "Downloaded $OWN_TAG ($(checked))"
fi
chmod 0755 "$tmp/own"
"$tmp/own" version >/dev/null || fail "the program doesn't run on this server"
install -m 0755 "$tmp/own" /usr/local/bin/own
ok "$(/usr/local/bin/own version)"

cat > /etc/tmpfiles.d/own.conf <<'EOF'
# Project OWN: sockets for the panel and its helper
d /run/own 0770 root own -
EOF
systemd-tmpfiles --create /etc/tmpfiles.d/own.conf

cat > /etc/systemd/system/own-helper.service <<'EOF'
[Unit]
Description=Project OWN helper (the only part with administrator rights)
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/own helper
Restart=on-failure
RestartSec=2
# The helper installs software and writes server config, so it can't be
# locked down like the panel. It only accepts its fixed list of actions,
# and only from the panel's user.
UMask=0022

[Install]
WantedBy=multi-user.target
EOF

cat > /etc/systemd/system/own-panel.service <<EOF
[Unit]
Description=Project OWN panel
After=network-online.target own-helper.service
Wants=network-online.target own-helper.service

[Service]
User=own
Group=own
Environment=OWN_PANEL_PORT=$PORT
Environment=OWN_PANEL_ADDR=$PANEL_ADDR
Environment=OWN_DESKTOP=$DESKTOP
Environment=OWN_DESKTOP_ON=$ON
ExecStart=/usr/local/bin/own panel
Restart=on-failure
RestartSec=2
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ReadWritePaths=$STATE_DIR /run/own
CapabilityBoundingSet=
AmbientCapabilities=
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
RestrictNamespaces=yes
RestrictRealtime=yes
LockPersonality=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
SystemCallArchitectures=native
MemoryMax=300M

[Install]
WantedBy=multi-user.target
EOF

# The proxy, for the panel's and helper's own downloads, update checks and
# offsite copies (and Docker's, which the helper sets when it installs it).
for unit in own-helper own-panel; do
  if [ -n "$PROXY" ] && [ "$PROXY" != off ]; then
    install -d -m 0755 "/etc/systemd/system/$unit.service.d"
    printf '# Written by Project OWN (--proxy).\n[Service]\nEnvironment=HTTP_PROXY=%s\nEnvironment=HTTPS_PROXY=%s\nEnvironment=NO_PROXY=localhost,127.0.0.1,::1\n' "$PROXY" "$PROXY" > "/etc/systemd/system/$unit.service.d/90-proxy.conf"
  else
    rm -f "/etc/systemd/system/$unit.service.d/90-proxy.conf"
  fi
done
if [ -n "$PROXY" ] && [ "$PROXY" != off ]; then
  echo "$PROXY" > /etc/own/proxy
else
  rm -f /etc/own/proxy
fi

systemctl daemon-reload
systemctl enable own-helper.service >/dev/null 2>&1
# Restart, not just start: on an upgrade the old helper is still running.
systemctl restart own-helper.service
systemctl enable own-panel.service >/dev/null 2>&1
systemctl restart own-panel.service
for _ in $(seq 1 30); do
  [ -S /run/own/helper.sock ] && ss -Hltn "sport = :$PORT" | grep -q . && break
  sleep 0.5
done
# Docker, if it's here, pulls through the same proxy (or stops using one).
/usr/local/bin/own helper-run proxy.apply >/dev/null 2>&1 || true
# Some cloud images (Oracle Cloud's Ubuntu, for one) come with iptables rules
# that reject everything except SSH. Let the panel through so the setup link
# works; Project OWN's own firewall takes over from those rules during setup.
if command -v iptables >/dev/null 2>&1 && iptables -S INPUT 2>/dev/null | grep -Eq '^-A INPUT -j (REJECT|DROP)'; then
  iptables -C INPUT -p tcp --dport "$PORT" -m comment --comment own-setup -j ACCEPT 2>/dev/null || \
    iptables -I INPUT -p tcp --dport "$PORT" -m comment --comment own-setup -j ACCEPT
  ok "Let the panel through this server's existing firewall"
fi
systemctl is-active --quiet own-helper || fail "the helper didn't start: journalctl -u own-helper"
systemctl is-active --quiet own-panel || fail "the panel didn't start: journalctl -u own-panel"
ok "Panel and helper running"
date -u +%FT%TZ > "$MARK"

# ---------------------------------------------------------------- done
echo
if [ "$DESKTOP" -eq 1 ]; then
  printf '%sProject OWN is installed on this '"$([ "$ON" = mac ] && echo Mac || echo PC)"'.%s Open the panel from Project OWN Desktop, or with a one-time link:

' "$bold" "$reset"
  echo "  sudo own desktop-link"
  exit 0
elif [ -f "$STATE_DIR/state.json" ] && grep -q '"role": "owner"' "$STATE_DIR/state.json" 2>/dev/null; then
  printf '%sProject OWN is up to date.%s Sign in at:\n' "$bold" "$reset"
  for ip in $(hostname -I); do case "$ip" in *:*) ;; *) echo "  https://$ip:$PORT" ;; esac; done
else
  printf '%sProject OWN is installed.%s\n\n' "$bold" "$reset"
  OWN_PANEL_PORT="$PORT" /usr/local/bin/own setup-link
fi

# Cloud providers with a firewall of their own: the ports must be opened there too.
tag=$(cat /sys/class/dmi/id/chassis_asset_tag 2>/dev/null || true)
vendor=$(cat /sys/class/dmi/id/sys_vendor 2>/dev/null || true)
cloud=""; where=""
case "$tag|$vendor" in
  "OracleCloud.com|"*) cloud="Oracle Cloud"; where="the Security List of the server's subnet" ;;
  *"|Amazon EC2") cloud="AWS"; where="the instance's Security Group" ;;
  *"|Google") cloud="Google Cloud"; where="the VPC firewall rules" ;;
  "7783-7084-3265-9085-8269-3286-77|"*) cloud="Azure"; where="the Network Security Group" ;;
esac
if [ -n "$cloud" ]; then
  printf '\n%sOne more step:%s this server runs on %s, which has a firewall of its own.\n' "$bold" "$reset" "$cloud"
  printf 'Open TCP ports %s, 80 and 443 in %s, or the link above won'"'"'t load.\n' "$PORT" "$where"
fi
