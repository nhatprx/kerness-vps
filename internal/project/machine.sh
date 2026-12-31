#!/bin/sh
# The beginning of build.sh and appbuild.sh: it waits for the network of a new Debian container, and updates it.
set -eu
tries=0
until getent hosts deb.debian.org >/dev/null; do
  tries=$((tries + 1))
  if [ $tries = 60 ]; then
    # build.go turns these exit codes into a sentence, and adds what the kernel of the VPS says.
    address=$(hostname -I | xargs)
    [ -z "$address" ] || { echo "The container has the address $address, but it does not find deb.debian.org" >&2; exit 95; }
    echo "The container got no network address. Its network services:" >&2
    for service in systemd-networkd systemd-resolved; do echo "  $service: $(systemctl is-active $service || true)" >&2; done
    journalctl -q -b --no-pager -o cat -n 10 -u systemd-networkd >&2 || true
    exit 96
  fi
  sleep 1
done
export DEBIAN_FRONTEND=noninteractive
apt="apt-get -qq -o Acquire::http::Timeout=15 -o Acquire::Retries=3"
$apt update
$apt upgrade -y >/dev/null

download() {
  echo "Downloading $1"
  curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1000 --speed-time 60 -o "$2" "$1"
  echo "$3  $2" | sha256sum -c --quiet
}
cd "$(mktemp -d)"
