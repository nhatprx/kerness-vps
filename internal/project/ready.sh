#!/bin/sh
# Runs as root in a new container, and makes it what new projects are copied from: the operating system with Docker. So a
# project is ready at once, and the first app in it does not wait for the installation either. internal/apps/app.sh does
# the same in a project that comes without.
set -eu
tries=0
until getent hosts deb.debian.org >/dev/null; do
  tries=$((tries + 1))
  if [ $tries = 60 ]; then
    # build.go turns these exit codes into a sentence.
    [ -z "$(hostname -I | xargs)" ] || exit 95
    exit 96
  fi
  sleep 1
done
case $(. /etc/os-release && echo "$ID") in
  ubuntu) packages="docker.io docker-compose-v2 docker-buildx" ;;
  *) packages="docker.io docker-cli docker-compose docker-buildx" ;;
esac
# A container writes its log without end, unless somebody says how much. The address is the cache of the VPS for images,
# see internal/imagecache. A project can change all of this.
mkdir -p /etc/docker
cat >/etc/docker/daemon.json <<'END'
{
  "log-driver": "json-file",
  "log-opts": {"max-size": "10m", "max-file": "3"},
  "registry-mirrors": ["http://192.0.2.1:5000"]
}
END
export DEBIAN_FRONTEND=noninteractive
apt="apt-get -qq -o Acquire::http::Timeout=15 -o Acquire::Retries=3 -o DPkg::Lock::Timeout=300"
$apt update
$apt upgrade -y >/dev/null
# shellcheck disable=SC2086
$apt install -y --no-install-recommends $packages ca-certificates curl iptables >/dev/null
# Docker takes a lot of memory for a project that may never use it. So the first command that needs it starts it, and after a
# restart it comes back by itself only when there are containers.
systemctl disable -q docker.service containerd.service
systemctl enable -q docker.socket
cat >/etc/systemd/system/vps-docker.service <<'END'
[Unit]
Description=Start Docker when there are containers
After=docker.socket
ConditionDirectoryNotEmpty=|/var/lib/docker/containers
ConditionPathExists=|/var/lib/docker/swarm/docker-state.json

[Service]
Type=oneshot
ExecStart=/usr/bin/systemctl start --no-block docker.service

[Install]
WantedBy=multi-user.target
END
systemctl enable -q vps-docker.service
tries=0
until docker info >/dev/null 2>&1; do
  tries=$((tries + 1))
  [ $tries != 60 ] || { echo "Docker does not start" >&2; docker info >&2 || true; exit 1; }
  sleep 1
done
docker compose version && docker buildx version

# Each copy has to make what is its own by itself: the number of the machine, from which its address and the names of its
# networks come, and the keys of Docker and SSH.
systemctl stop docker.socket docker containerd
rm -rf /var/lib/docker /var/lib/containerd /etc/docker/key.json /etc/ssh/ssh_host_*
$apt clean
rm -rf /var/lib/apt/lists/* /var/log/journal/* /var/lib/systemd/random-seed /var/lib/systemd/credential.secret /tmp/* /var/tmp/* /root/.docker
[ -L /var/lib/dbus/machine-id ] || rm -f /var/lib/dbus/machine-id
: >/etc/machine-id
sync
