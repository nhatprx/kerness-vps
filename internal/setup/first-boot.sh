#!/bin/sh
# Runs as root at every start of the VPS, see vps-setup.service. It installs everything, once, and reports to the installer
# on the computer that runs the VPS: over the serial port of Hyper-V, or the virtio console of QEMU and vfkit.
# The power can go at any moment, so all of this has to work when it runs again.
set -eu
here=$(dirname "$0")
user=vps
log=/var/log/vps-setup.log
tty=/dev/ttyS0
[ ! -c /dev/hvc0 ] || tty=/dev/hvc0
say() { [ ! -c "$tty" ] || echo "@@vps $*" >"$tty" 2>/dev/null || true; } # without the device this would make a file
finish() {
  code=$?
  [ $code = 0 ] && return
  tail -n 15 "$log" | while read -r line; do say "log $line"; done
  for try in 1 2 3; do say "failed"; sleep 1; done # other programs write to this port too
}
trap finish EXIT

# Says where the VPS is for as long as it lives: only the installer knows when setup is done, and until then the router
# may give the VPS another address.
announce() {
  find "$here" -mindepth 1 ! -name first-boot.sh ! -name ready -delete # keys, among others
  while :; do
    say "ready $(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')"
    sleep 10
  done
}
if [ -e "$here/ready" ]; then announce; fi
exec >"$log" 2>&1
touch /etc/cloud/cloud-init.disabled # its work is done, and it must not begin again when the CD is gone

# Downloads go on where they stopped, so trying again is cheap.
say "step Downloading Docker, Incus and ZFS"
export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
for try in $(seq 40); do
  dpkg --configure -a || true # after a power cut nothing can be installed before this
  if apt-get -o APT::Update::Error-Mode=any -o Acquire::http::Timeout=15 update &&
    apt-get -o DPkg::Lock::Timeout=300 -o Acquire::http::Timeout=15 -o Acquire::Retries=2 install -y --fix-broken \
      docker.io docker-compose-v2 ufw incus zfsutils-linux iptables git openssh-client; then
    break
  fi
  [ "$try" != 40 ] || exit 1
  say "step The network is slow or Ubuntu is busy. Trying again, number $try"
  sleep 10
done
# SSH comes in through the tunnel, so its port stays closed. install.sh opens the one of WireGuard.
ufw --force enable

say "step Installing the dashboard"
install -d -m 700 -o "$user" -g "$user" /var/lib/vps-control
for file in config.json tunnel.json; do
  to=/var/lib/vps-control/$file
  if [ -s "$to" ]; then continue; fi # the dashboard may have changed it since
  install -m 600 -o "$user" -g "$user" "$here/$file" "$to.new"
  sync
  mv "$to.new" "$to"
done
sh "$here/install.sh" "$user"

say "step Starting the dashboard"
for try in $(seq 60); do
  sleep 2
  if ss -lunH | grep -q ':51820 '; then break; fi
  [ "$try" != 60 ] || { journalctl -u vps-control -n 15 --no-pager; exit 1; }
done
sync # or a power cut in the next half minute leaves empty files behind
touch "$here/ready"
sync
announce
