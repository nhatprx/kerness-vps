#!/bin/sh
# Runs once, as root, when a new VPS starts for the first time. Reports to the installer on Windows over the serial port.
set -eu
here=$(dirname "$0")
user=vps
log=/var/log/vps-setup.log
say() { echo "@@vps $*" >/dev/ttyS0 2>/dev/null || true; }
finish() {
  code=$?
  [ $code = 0 ] && return
  tail -n 15 "$log" | while read -r line; do say "log $line"; done
  for try in 1 2 3; do say "failed"; sleep 1; done # other programs write to this port too
}
trap finish EXIT
exec >"$log" 2>&1

# Downloads go on where they stopped, so trying again is cheap.
say "step Downloading Docker, Incus and ZFS"
export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
for try in $(seq 40); do
  if apt-get -o APT::Update::Error-Mode=any -o Acquire::http::Timeout=15 update &&
    apt-get -o DPkg::Lock::Timeout=300 -o Acquire::http::Timeout=15 -o Acquire::Retries=2 install -y \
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
  install -m 600 -o "$user" -g "$user" "$here/$file" /var/lib/vps-control/
done
sh "$here/install.sh" "$user"

say "step Starting the dashboard"
for try in $(seq 60); do
  sleep 2
  if ss -lunH | grep -q ':51820 '; then break; fi
  [ "$try" != 60 ] || { journalctl -u vps-control -n 15 --no-pager; exit 1; }
done
touch /etc/cloud/cloud-init.disabled # its work is done
address=$(ip -4 route get 1.1.1.1 | sed -n 's/.* src \([0-9.]*\).*/\1/p')
sync # or a power cut in the next half minute leaves empty files behind
say "ready $address"
# Goes on for an hour, in case the installer has to be started again.
systemd-run --quiet --collect sh -c 'for try in $(seq 720); do echo "@@vps ready $1" >/dev/ttyS0; sleep 5; done' announce "$address"
