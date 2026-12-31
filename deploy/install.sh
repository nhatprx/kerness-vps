#!/bin/sh
# Runs on the VPS as root: install.sh USER. Comes with the installer for a new VPS, and with deploy.sh for updates.
# An update from the dashboard takes two steps, so that it can go back: "install.sh USER parts" and, while the dashboard
# is stopped, "install.sh USER dashboard". What needs the new program goes into the second one. See internal/update,
# which also has the list of files that it can put back: whatever is installed here has to be in that list.
# The settings in /var/lib/vps-control exist by then.
set -eu
user=$1
step=${2:-all}
here=$(dirname "$0")
[ "$(id -u)" = 0 ] || { echo "Please run this with sudo" >&2; exit 1; }
[ "$user" != root ] || { echo "Use an ordinary user, not root" >&2; exit 1; }
id "$user" >/dev/null

# Puts FILE.new in the place of FILE in one go, so that a power cut leaves the old or the new one: place MODE FILE.
# The functions here say "exit", because after "unit ... || true" the shell does not end at an error by itself.
place() {
  chmod "$1" "$2.new" && sync "$2.new" && mv "$2.new" "$2" || exit 1
}
copy_unit() {
  cp "$here/$1" "/etc/systemd/system/$1.new" || exit 1
  place 644 "/etc/systemd/system/$1"
}
# Stops a unit before its program or settings change. If this script is cut off after that, the next run starts the new ones.
stop() { systemctl stop "$1" 2>/dev/null || true; }
# Puts a unit in place and starts it. One that runs restarts only when it has changed, because visitors of websites feel
# that. The old unit stops first, because only it knows what it has set up.
unit() {
  if ! cmp -s "$here/$1" "/etc/systemd/system/$1"; then
    stop "$1"
    copy_unit "$1"
    systemctl daemon-reload || exit 1
  fi
  systemctl enable -q "$1"
  systemctl start "$1"
}
# The same for a unit that comes from stdin: made NAME.
made() {
  cat >"/etc/systemd/system/$1.new" || exit 1
  if cmp -s "/etc/systemd/system/$1.new" "/etc/systemd/system/$1"; then
    rm "/etc/systemd/system/$1.new"
  else
    stop "$1"
    place 644 "/etc/systemd/system/$1"
    systemctl daemon-reload || exit 1
  fi
  systemctl enable -q "$1"
  systemctl start "$1"
}

# The web server for static sites and the proxy that counts requests change without closing their doors: serve_on UNIT
# PROGRAM. A second one, "next", starts with the new program and takes over the sockets, see internal/handover. Then there
# is time to exchange the usual one, which takes them back. Both are the same file of a release, each with its own copy.
serve_on() {
  unit=$1 next=${1%.service}-next.service program=/usr/local/lib/vps-control/$2
  if cmp -s "$here/vps-sites" $program && cmp -s "$here/$unit" /etc/systemd/system/$unit; then
    unit $unit
    return
  fi
  cp "$here/vps-sites" $program.new && chmod 755 $program.new && sync $program.new || exit 1
  if systemctl is-active -q $unit; then
    install -d -m 755 /run/systemd/system
    # It ends by itself when this script is cut off.
    sed "s|^ExecStart=[^ ]*|ExecStart=$program.new|; s|^Restart=.*|Restart=no|; /^\[Service\]/a RuntimeMaxSec=10min" "$here/$unit" >/run/systemd/system/$next
    systemctl daemon-reload || exit 1
    if systemctl start $next && [ "$(systemctl show -P Type $unit)" != notify ]; then
      # The server from before version 1.0.1 would delete the new sockets at its end. Like this it cannot. It cuts off who it
      # still answers, so it gets a moment for them.
      sleep 3
      systemctl kill -s KILL $unit || true
    fi
  fi
  stop $unit # waits for who loads a large file
  place 755 $program
  copy_unit $unit
  systemctl daemon-reload || exit 1
  systemctl enable -q $unit
  systemctl start $unit || true
  stop $next
  rm -f /run/systemd/system/$next
  systemctl daemon-reload || exit 1
}

dashboard() {
  sed "s/@USER@/$user/" "$here/vps-control.service" >/etc/systemd/system/vps-control.service.new
  place 644 /etc/systemd/system/vps-control.service
  systemctl daemon-reload
  cp "$here/vps-control" /usr/local/bin/vps-control.new
  place 755 /usr/local/bin/vps-control
  install -d -m 700 -o "$user" -g "$(id -gn "$user")" /var/lib/vps-control
  systemctl enable -q vps-control
  sync # or a power cut in the next half minute leaves empty files behind
}
if [ "$step" = dashboard ]; then
  dashboard
  exit
fi

if [ "$step" = all ]; then
  install -d -m 755 /var/lib/vps-control-update
  exec 9>/var/lib/vps-control-update/lock
  flock -n 9 || {
    # It can also be this script: it goes on for a moment when the window is closed that has started it.
    echo "Waiting for an update or another installation that still runs…"
    flock -w 600 9 || { echo "The dashboard is being updated. Try again in a few minutes" >&2; exit 1; }
  }
  rm -rf /var/lib/vps-control-update/previous # of an update that was cut off, and must not be put back over this
fi
# A VPS from a cloud image has no swap, and then one heavy build can take the dashboard and the websites with it. Swap of the
# owner is enough, also when it is off now. Other file systems than these two need more than a file.
swap=/var/lib/vps-control-swap
if [ ! -e $swap/file ] && [ -z "$(swapon --show=NAME --noheadings)" ] && ! grep -qsE '^[^#]+[[:space:]]swap[[:space:]]' /etc/fstab &&
  df --output=fstype /var/lib | grep -qxE 'ext4|xfs' && [ "$(df --output=avail -BG /var/lib | tail -1 | tr -dc 0-9)" -ge 24 ]; then
  echo "Making a swap file…"
  # The VPS works without it, as it did before.
  { install -d -m 700 $swap && rm -f $swap/file.new && (umask 077 && fallocate -l 4GiB $swap/file.new) && mkswap $swap/file.new >/dev/null &&
    sync $swap/file.new && mv $swap/file.new $swap/file; } || { rm -f $swap/file.new; echo "Could not make a swap file" >&2; }
fi
copy_unit vps-control-update@.service
copy_unit vps-control-recover.service
copy_unit vps-control-reclaim.service
copy_unit vps-control-trim.service
systemctl daemon-reload
systemctl enable -q vps-control-recover
unit vps-control-swap.service || true
# Both give back what projects do not use any more. The first trim comes soon, for a VPS that never did it before.
made vps-control-reclaim.timer <<'UNIT'
[Unit]
Description=Memory that idle projects of VPS Control do not use

[Timer]
OnCalendar=*:0/10
AccuracySec=2min

[Install]
WantedBy=timers.target
UNIT
made vps-control-trim.timer <<'UNIT'
[Unit]
Description=Free disk of VPS Control projects

[Timer]
OnActiveSec=1h
OnCalendar=Sun 04:30
RandomizedDelaySec=30min

[Install]
WantedBy=timers.target
UNIT

# Incus runs the projects, and ZFS gives each of them a disk with a size of its own.
if ! command -v incus >/dev/null || ! command -v zpool >/dev/null; then
  echo "Installing Incus and ZFS…"
  export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
  apt-get update -qq
  apt-get -o DPkg::Lock::Timeout=300 install -y -qq incus zfsutils-linux iptables >/dev/null
fi
# These get static sites from GitHub. The rest of the VPS works without them.
if ! command -v git >/dev/null || ! command -v ssh >/dev/null; then
  echo "Installing git…"
  export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
  { apt-get update -qq && apt-get -o DPkg::Lock::Timeout=300 install -y -qq git openssh-client >/dev/null; } ||
    echo "Could not install git, so static sites cannot be downloaded yet. Run this again later." >&2
fi
# By default ZFS caches in up to half of the memory, and then Windows never gets it back. A PC that is the VPS itself can have
# ZFS disks of its owner. How much of them is cached stays his decision.
cache=$((1024 * 1024 * 1024))
if [ ! -e /etc/modprobe.d/vps-control.conf ] &&
  { grep -qs zfs_arc_max /etc/modprobe.d/*.conf || zpool list -H -o name 2>/dev/null | grep -qvx projects; }; then
  cache=
fi
if [ -n "$cache" ]; then
  echo "options zfs zfs_arc_max=$cache" >/etc/modprobe.d/vps-control.conf.new
  place 644 /etc/modprobe.d/vps-control.conf
fi
modprobe zfs
[ -z "$cache" ] || echo "$cache" >/sys/module/zfs/parameters/zfs_arc_max
# Right after its first start Incus may not answer, or start and never finish. So this waits, and tries again.
incus admin waitready --timeout=120 || true
tries=0
until timeout 30 incus storage show projects >/dev/null 2>&1; do
  tries=$((tries + 1))
  [ $tries != 5 ] || { echo "Incus could not make the disk for projects" >&2; exit 1; }
  # Three quarters of the free disk at most. The file only takes up what the projects really use.
  size=$(df --output=avail -BG /var/lib | tail -1 | tr -dc 0-9)
  timeout 120 incus storage create projects zfs size=$((size * 3 / 4))GiB volume.zfs.use_refquota=true || sleep 5
done
# For each socket that a project gets from the VPS, Incus runs a program outside of the limits of the project. It takes 55 KB
# for a connection, so a project that opens very many could use up the memory of the VPS. With a limit, Linux ends the
# largest of these programs, and Incus goes on. The projects themselves do not count here. It works without a restart.
# This is a third of the memory, as a number: a percentage would follow what a virtual machine has while it starts, which
# can be little. Incus itself needs some of it to unpack images and backups.
limit=/etc/systemd/system/incus.service.d/vps-control.conf
install -d -m 755 "${limit%/*}"
most=$(($(awk '/^MemTotal:/ {print $2}' /proc/meminfo) / 3 / 1024))
[ $most -ge 1536 ] || most=1536
cat >$limit.new <<LIMIT
[Service]
MemoryMax=${most}M
MemorySwapMax=0
OOMPolicy=continue
LIMIT
place 644 $limit
systemctl daemon-reload
unit vps-control-firewall.service
# Docker in the projects gets public images from the VPS, see internal/imagecache. Without it, Docker asks the registries.
unit vps-control-address.service || true
copy_unit vps-control-images.service
made vps-control-images.socket <<'UNIT' || true
[Unit]
Description=Images of Docker for all projects of VPS Control
After=vps-control-address.service
# That one closes the port when it starts again.
PartOf=vps-control-address.service

[Socket]
ListenStream=192.0.2.1:5000
FreeBind=yes
ExecStartPost=/usr/sbin/iptables -w -I INPUT -i vc-+ -d 192.0.2.1 -p tcp --dport 5000 -j ACCEPT
ExecStopPre=-/usr/sbin/iptables -w -D INPUT -i vc-+ -d 192.0.2.1 -p tcp --dport 5000 -j ACCEPT

[Install]
WantedBy=sockets.target
UNIT

# cloudflared brings visitors to the projects that have a domain. The checksums are from Cloudflare's release notes:
# https://github.com/cloudflare/cloudflared/releases
version=2026.12.2
case $(uname -m) in
  x86_64) arch=amd64 sum=758796d8fdea3c095a6899865e50a7a80b99d12d63a6e0e881ac14dcb1da51c2 ;;
  *) arch=arm64 sum=4dcab96c353485a9b7f3919c2762f2875560553469460c821a696b6f16e2d947 ;;
esac
getent passwd vps-control-web >/dev/null || useradd --system --user-group --no-create-home --shell /usr/sbin/nologin vps-control-web
# This group has no members. Only the unit of cloudflared gets it, and with it the sockets of the dashboard. The group
# vps-control-web would not do: the web server for static sites has it too.
getent group vps-control-door >/dev/null || groupadd --system vps-control-door
install -d -m 750 -o root -g vps-control-web /var/lib/vps-control-web
install -d -m 755 /usr/local/lib/vps-control
program=/usr/local/lib/vps-control/cloudflared
if ! echo "$sum  $program" | sha256sum -c --status >/dev/null 2>&1; then
  echo "Downloading cloudflared…"
  # The rest of the VPS works without it, so a failure here does not end the installation.
  if curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1000 --speed-time 60 -o "$program.new" "https://github.com/cloudflare/cloudflared/releases/download/$version/cloudflared-linux-$arch" &&
    echo "$sum  $program.new" | sha256sum -c --status; then
    stop vps-control-web.service
    place 755 "$program"
  else
    rm -f "$program.new"
    echo "Could not install cloudflared, so domains for projects do not work yet. Run this again later." >&2
  fi
fi
# What stands between cloudflared and the projects, and counts the requests. The dashboard leads visitors around it when it
# does not work, so it ends no installation.
getent passwd vps-control-traffic >/dev/null || useradd --system --user-group --no-create-home --shell /usr/sbin/nologin vps-control-traffic
serve_on vps-control-traffic.service vps-traffic || true
resolv=/usr/local/lib/vps-control/web-resolv.conf
printf 'nameserver 1.1.1.1\nnameserver 1.0.0.1\n' >$resolv.new
cmp -s $resolv.new $resolv || stop vps-control-web.service
place 644 $resolv
# Version 1.1.0 gave cloudflared one more group, which only the names of the dashboard need, and a later one protected it
# when the memory runs out. Visitors of websites shall not feel that, so one that runs goes on. The dashboard restarts it
# when the owner turns such a name on, and the protection can be given to a program that runs.
web=vps-control-web.service quiet='^(SupplementaryGroups|OOMScoreAdjust|MemorySwapMax)='
if systemctl is-active -q $web && [ "$(grep -vE "$quiet" "$here/$web")" = "$(grep -vE "$quiet" /etc/systemd/system/$web)" ] &&
  ! cmp -s "$here/$web" /etc/systemd/system/$web; then
  copy_unit $web
  systemctl daemon-reload || exit 1
  choom -n -900 -p "$(systemctl show -P MainPID $web)" >/dev/null 2>&1 || true
fi
unit $web || true

# restic encrypts the backups and brings them to a place outside the VPS. Its releases come packed. The checksums are
# of the unpacked program, taken from files that match SHA256SUMS at https://github.com/restic/restic/releases
version=0.20.0
case $arch in
  amd64) sum=c109579d3a1a4d26094bef5400ac5645fceb1043414c05f51b8fb48272001c72 ;;
  *) sum=763416877dfa22cd26ac032b9cf45ea3f3363c6dad1070fa97044e4b7cf90e7b ;;
esac
program=/usr/local/lib/vps-control/restic
if ! echo "$sum  $program" | sha256sum -c --status >/dev/null 2>&1; then
  echo "Downloading restic…"
  command -v bunzip2 >/dev/null || apt-get -o DPkg::Lock::Timeout=300 install -y -qq bzip2 >/dev/null || true
  if curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1000 --speed-time 60 -o "$program.bz2" "https://github.com/restic/restic/releases/download/v$version/restic_${version}_linux_$arch.bz2" &&
    bunzip2 -c "$program.bz2" >"$program.new" && echo "$sum  $program.new" | sha256sum -c --status; then
    place 755 "$program"
  else
    echo "Could not install restic, so backups outside the VPS do not work yet. Run this again later." >&2
  fi
  rm -f "$program.bz2" "$program.new"
fi
copy_unit vps-control-copy.service

# Agent Pool comes with the release and is off until the owner turns it on. It needs Node.js. The checksums are of the
# unpacked program, taken from files that match https://nodejs.org/dist/v24.24.0/SHASUMS256.txt
version=24.24.0
case $(uname -m) in
  x86_64) arch=x64 sum=33a44002e9325102d5c6b62ded489d780fa5de598991538bc3c83187718ce48f ;;
  *) arch=arm64 sum=b8f5804352b9aa4f85b08680b5f0f9d98b3fa1f8962ba6666b81bc9d4e1bc04d ;;
esac
program=/usr/local/lib/vps-control/node
code=/usr/local/lib/vps-control/agent-pool.tar
if [ -e "$here/agent-pool.tar" ]; then
  getent passwd vps-control-pool >/dev/null || useradd --system --user-group --no-create-home --shell /usr/sbin/nologin vps-control-pool
  # systemd would make it too, but only at the first start, and a backup can come back before that.
  install -d -m 700 -o vps-control-pool -g vps-control-pool /var/lib/vps-control-pool
  if ! echo "$sum  $program" | sha256sum -c --status >/dev/null 2>&1; then
    echo "Downloading Node.js…"
    packed=xz
    command -v xz >/dev/null || packed=gz # larger, with the same program in it
    if curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1000 --speed-time 60 -o "$program.tar" "https://nodejs.org/dist/v$version/node-v$version-linux-$arch.tar.$packed" &&
      tar -xOf "$program.tar" "node-v$version-linux-$arch/bin/node" >"$program.new" && rm "$program.tar" &&
      echo "$sum  $program.new" | sha256sum -c --status; then
      stop vps-control-pool.service
      place 755 "$program"
    else
      rm -f "$program.tar" "$program.new"
      if [ -e "$program" ]; then
        echo "Could not install the new Node.js, so Agent Pool goes on with the one it has. Run this again later." >&2
      else
        echo "Could not install Node.js, so Agent Pool cannot be turned on yet. Run this again later." >&2
      fi
    fi
  fi
  if ! cmp -s "$here/agent-pool.tar" $code; then
    stop vps-control-pool.service
    cp "$here/agent-pool.tar" $code.new
    place 644 $code
  fi
  copy_unit vps-control-pool-erase.service
  systemctl daemon-reload
  # The dashboard works without it, so an Agent Pool that does not start ends neither an installation nor an update.
  unit vps-control-pool.service || true
else
  # This release was built without it. The accounts stay, for a later one.
  systemctl disable -q --now vps-control-pool.service 2>/dev/null || true
  rm -f /etc/systemd/system/vps-control-pool.service /etc/systemd/system/vps-control-pool-erase.service $code "$program"
  systemctl daemon-reload
fi

# Garage is the S3 server of Storage. Its makers publish no checksums. These are of the files at garagehq.deuxfleurs.fr,
# which are the same as in their image dxflrs/garage on Docker Hub. An update that fails brings the old Garage back, but not
# the old form of what it stores: before a new one, check that the old one still reads that.
version=2.6.0
case $(uname -m) in
  x86_64) arch=x86_64 sum=c270bd65431ca32f0b0d5df23bab71e3b64a08517fdf9037968f146ed17c51c7 ;;
  *) arch=aarch64 sum=529903efab83da4a0284e66891edcec6491af26e2dacca148f860245d39e7ff4 ;;
esac
getent passwd vps-control-storage >/dev/null || useradd --system --user-group --no-create-home --shell /usr/sbin/nologin vps-control-storage
install -d -m 700 -o vps-control-storage -g vps-control-storage /var/lib/vps-control-storage
program=/usr/local/lib/vps-control/garage
if ! echo "$sum  $program" | sha256sum -c --status >/dev/null 2>&1; then
  echo "Downloading Garage…"
  if curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1000 --speed-time 60 -o "$program.new" "https://garagehq.deuxfleurs.fr/_releases/v$version/$arch-unknown-linux-musl/garage" &&
    echo "$sum  $program.new" | sha256sum -c --status; then
    stop vps-control-storage.service
    place 755 "$program"
  else
    rm -f "$program.new"
    echo "Could not install Garage, so Storage does not work yet. Run this again later." >&2
  fi
fi
# The fsync settings and SQLite are what makes it survive a power cut. Everybody on the VPS may open the S3 socket, where
# each request needs a key. The admin socket is for the dashboard, through its group.
config=/usr/local/lib/vps-control/garage.toml
cat >$config.new <<'CONFIG'
metadata_dir = "/var/lib/vps-control-storage/meta"
data_dir = "/var/lib/vps-control-storage/data"
db_engine = "sqlite"
metadata_fsync = true
data_fsync = true
compression_level = "none"
block_ram_buffer_max = "64MiB"
replication_factor = 1
rpc_bind_addr = "127.0.0.1:3901"
rpc_public_addr = "127.0.0.1:3901"

[s3_api]
s3_region = "garage"
api_bind_addr = "/run/vps-control-storage/s3.sock"

[admin]
api_bind_addr = "/run/vps-control-storage/admin.sock"
CONFIG
cmp -s $config.new $config || stop vps-control-storage.service
place 644 $config
unit vps-control-storage.service || true

if ufw status 2>/dev/null | grep -q "^Status: active"; then ufw allow 51820/udp >/dev/null; fi

# The dashboard writes the static sites, and a user without any rights serves them.
getent passwd vps-control-sites >/dev/null || useradd --system --user-group --no-create-home --shell /usr/sbin/nologin vps-control-sites
install -d -m 2750 -o "$user" -g vps-control-sites /var/lib/vps-control-sites
install -d -m 750 -o vps-control-sites -g vps-control-web /var/lib/vps-control-web/sites
serve_on vps-control-sites.service vps-sites

# vps-control-web lets the dashboard show a site that has no domain yet, and vps-control-pool the page of Agent Pool.
for group in docker incus-admin systemd-journal vps-control-storage vps-control-web vps-control-pool; do
  if getent group "$group" >/dev/null; then usermod -aG "$group" "$user"; fi
done

# The first use of the incus command prints advice for beginners. Get that over with, or it shows up in a terminal.
runuser -u "$user" -- incus list >/dev/null 2>&1 || true

# Nothing tells the SSH server that a device in the tunnel is gone, for example a laptop that sleeps, and its session
# would stay until the next restart. So the server asks the device. The tunnel comes from this address; other sessions
# stay as they are. Sessions that are open now do not notice the restart.
# The server refuses to start with a mistake in any of its files, which would lock the owner out. So it is only restarted
# when all of them are fine, and otherwise gets this with its next restart.
config=/etc/ssh/sshd_config.d/vps-control.conf
if [ -d "${config%/*}" ]; then
  cat >$config.new <<'CONFIG'
Match Address 127.0.0.1
  ClientAliveInterval 60
  ClientAliveCountMax 3
CONFIG
  chmod 644 $config.new
  if cmp -s $config.new $config; then
    rm $config.new
  else
    mv $config.new $config
    { sshd -t && systemctl try-restart ssh; } || true
  fi
fi

# Validate the rule before it goes live: a broken file in sudoers.d can disable sudo.
rule=$(mktemp)
trap 'rm -f "$rule"' EXIT
cat >"$rule" <<RULE
$user ALL=(root) NOPASSWD: /usr/bin/systemctl start *, /usr/bin/systemctl stop *, /usr/bin/systemctl restart *
RULE
visudo -cqf "$rule" >/dev/null
cp "$rule" /etc/sudoers.d/vps-control.new # sudo ignores names with a dot
place 440 /etc/sudoers.d/vps-control

if [ "$step" = parts ]; then exit; fi
dashboard
# A little later, because this very session may come in through the dashboard's own tunnel. deploy.sh checks the result
# after 6 seconds, and without the accuracy systemd may take a minute longer: then deploy.sh would look at the old version.
systemd-run --quiet --collect --on-active=2 --timer-property=AccuracySec=100ms systemctl restart vps-control
