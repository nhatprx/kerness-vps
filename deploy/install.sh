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

# Puts a unit in place: unit NAME [CHANGED]. It restarts only when it is new, or when CHANGED says that its program is:
# visitors of websites feel that. The old unit stops first, because only it knows what it has set up.
unit() {
  if [ -n "${2:-}" ] || ! cmp -s "$here/$1" "/etc/systemd/system/$1"; then
    systemctl stop "$1" 2>/dev/null || true
    install -m 644 "$here/$1" /etc/systemd/system/
    systemctl daemon-reload
  fi
  systemctl enable -q "$1"
  systemctl start "$1"
}

dashboard() {
  sed "s/@USER@/$user/" "$here/vps-control.service" >/etc/systemd/system/vps-control.service
  systemctl daemon-reload
  install -m 755 "$here/vps-control" /usr/local/bin/vps-control.new
  mv /usr/local/bin/vps-control.new /usr/local/bin/vps-control
  install -d -m 700 -o "$user" -g "$(id -gn "$user")" /var/lib/vps-control
  systemctl enable -q vps-control
  unit vps-control-sites.service changed || true # after its program, so the sites are away for a moment only
  sync # or a power cut in the next half minute leaves empty files behind
}
if [ "$step" = dashboard ]; then
  dashboard
  exit
fi

if [ "$step" = all ]; then
  install -d -m 755 /var/lib/vps-control-update
  exec 9>/var/lib/vps-control-update/lock
  flock -n 9 || { echo "The dashboard is being updated. Try again in a few minutes" >&2; exit 1; }
  rm -rf /var/lib/vps-control-update/previous # of an update that was cut off, and must not be put back over this
fi
install -m 644 "$here/vps-control-update@.service" "$here/vps-control-recover.service" /etc/systemd/system/
systemctl daemon-reload
systemctl enable -q vps-control-recover

# Incus runs the projects, and ZFS gives each of them a disk with a size of its own.
if ! command -v incus >/dev/null || ! command -v zpool >/dev/null; then
  echo "Installing Incus and ZFS…"
  export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
  apt-get update -qq
  apt-get -o DPkg::Lock::Timeout=300 install -y -qq incus zfsutils-linux iptables >/dev/null
fi
# These get new versions of the dashboard, static sites and Agent Pool from GitHub. The rest of the VPS works without them.
if ! command -v git >/dev/null || ! command -v ssh >/dev/null; then
  echo "Installing git…"
  export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
  { apt-get update -qq && apt-get -o DPkg::Lock::Timeout=300 install -y -qq git openssh-client >/dev/null; } ||
    echo "Could not install git, so updates from the dashboard, sites and Agent Pool cannot be downloaded yet. Run this again later." >&2
fi
# By default ZFS caches in up to half of the memory, and then Windows never gets it back.
cache=$((1024 * 1024 * 1024))
echo "options zfs zfs_arc_max=$cache" >/etc/modprobe.d/vps-control.conf
modprobe zfs
echo "$cache" >/sys/module/zfs/parameters/zfs_arc_max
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
unit vps-control-firewall.service

# cloudflared brings visitors to the projects that have a domain. The checksums are from Cloudflare's release notes:
# https://github.com/cloudflare/cloudflared/releases
version=2026.12.2
case $(uname -m) in
  x86_64) arch=amd64 sum=758796d8fdea3c095a6899865e50a7a80b99d12d63a6e0e881ac14dcb1da51c2 ;;
  *) arch=arm64 sum=4dcab96c353485a9b7f3919c2762f2875560553469460c821a696b6f16e2d947 ;;
esac
getent passwd vps-control-web >/dev/null || useradd --system --user-group --no-create-home --shell /usr/sbin/nologin vps-control-web
install -d -m 750 -o root -g vps-control-web /var/lib/vps-control-web
install -d -m 755 /usr/local/lib/vps-control
program=/usr/local/lib/vps-control/cloudflared
changed=
if ! echo "$sum  $program" | sha256sum -c --status >/dev/null 2>&1; then
  echo "Downloading cloudflared…"
  # The rest of the VPS works without it, so a failure here does not end the installation.
  if curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1000 --speed-time 60 -o "$program.new" "https://github.com/cloudflare/cloudflared/releases/download/$version/cloudflared-linux-$arch" &&
    echo "$sum  $program.new" | sha256sum -c --status; then
    chmod 755 "$program.new"
    mv "$program.new" "$program"
    changed=yes
  else
    rm -f "$program.new"
    echo "Could not install cloudflared, so domains for projects do not work yet. Run this again later." >&2
  fi
fi
resolv=/usr/local/lib/vps-control/web-resolv.conf
printf 'nameserver 1.1.1.1\nnameserver 1.0.0.1\n' >$resolv.new
cmp -s $resolv.new $resolv || changed=yes
mv $resolv.new $resolv
unit vps-control-web.service "$changed" || true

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
    chmod 755 "$program.new"
    mv "$program.new" "$program"
  else
    echo "Could not install restic, so backups outside the VPS do not work yet. Run this again later." >&2
  fi
  rm -f "$program.bz2" "$program.new"
fi
install -m 644 "$here/vps-control-copy.service" /etc/systemd/system/

# Installs Agent Pool when the dashboard asks for it.
install -m 644 "$here/vps-control-pool.service" /etc/systemd/system/
systemctl daemon-reload
systemctl enable -q vps-control-pool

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
changed=
if ! echo "$sum  $program" | sha256sum -c --status >/dev/null 2>&1; then
  echo "Downloading Garage…"
  if curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1000 --speed-time 60 -o "$program.new" "https://garagehq.deuxfleurs.fr/_releases/v$version/$arch-unknown-linux-musl/garage" &&
    echo "$sum  $program.new" | sha256sum -c --status; then
    chmod 755 "$program.new"
    mv "$program.new" "$program"
    changed=yes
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
chmod 644 $config.new
cmp -s $config.new $config || changed=yes
mv $config.new $config
unit vps-control-storage.service "$changed" || true

if ufw status 2>/dev/null | grep -q "^Status: active"; then ufw allow 51820/udp >/dev/null; fi

# The dashboard writes the static sites, and a user without any rights serves them.
getent passwd vps-control-sites >/dev/null || useradd --system --user-group --no-create-home --shell /usr/sbin/nologin vps-control-sites
install -d -m 2750 -o "$user" -g vps-control-sites /var/lib/vps-control-sites
install -d -m 750 -o vps-control-sites -g vps-control-web /var/lib/vps-control-web/sites

# vps-control-web lets the dashboard show a site that has no domain yet.
for group in docker incus-admin systemd-journal vps-control-storage vps-control-web; do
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
$user ALL=(root) NOPASSWD: /usr/bin/systemctl start *, /usr/bin/systemctl stop *, /usr/bin/systemctl restart *, /usr/bin/systemctl reboot, /usr/bin/systemctl poweroff
RULE
visudo -cqf "$rule" >/dev/null
install -m 440 -o root -g root "$rule" /etc/sudoers.d/vps-control

if [ "$step" = parts ]; then exit; fi
dashboard
# A little later, because this very session may come in through the dashboard's own tunnel. deploy.sh checks the result.
systemd-run --quiet --collect --on-active=2 systemctl restart vps-control
