#!/bin/sh
# Runs as root in a new Debian container after machine.sh, and makes it the machine that builds of apps start from.
# The checksums are those of the release at https://github.com/railwayapp/railpack/releases. The frontend is the other half of
# Railpack, which BuildKit gets for each build. Both must have the same version.
railpack=0.46.1
case $(uname -m) in
  x86_64) arch=x86_64 sum=3430e5a918f53b8a55aa3a9ee7f8265c1438947ecc587bc7491397cf1d372a60 ;;
  *) arch=arm64 sum=caec7d54b001862d87df480fe6b1d27991bc91910c16dfbc4cb4e65179d355ba ;;
esac
frontend=ghcr.io/railwayapp/railpack-frontend:v0.46.1@sha256:b496b103f716c43992c61bb525411f505942136811c336b30329421a038a59ef

# shellcheck disable=SC2154
$apt install -y --no-install-recommends ca-certificates curl jq iptables docker.io docker-cli docker-compose docker-buildx >/dev/null
$apt clean
download "https://github.com/railwayapp/railpack/releases/download/v$railpack/railpack-v$railpack-$arch-unknown-linux-musl.tar.gz" railpack.tar.gz $sum
tar -xzf railpack.tar.gz -C /usr/local/bin --no-same-owner railpack
railpack --version
echo "$frontend" >/etc/railpack-frontend
cd /
rm -rf "$OLDPWD"

# All that Docker keeps goes to one place, where each build gets the cache of its project. Railpack needs the images of
# containerd, because only with them BuildKit can put layers together. The address is the cache of the VPS for public images,
# see internal/imagecache.
systemctl disable --quiet --now docker.socket docker containerd
rm -rf /var/lib/docker /var/lib/containerd
mkdir -p /var/lib/docker /etc/docker /etc/containerd /build/code
echo '{"features": {"containerd-snapshotter": true}, "log-driver": "none", "registry-mirrors": ["http://192.0.2.1:5000"]}' >/etc/docker/daemon.json
printf 'version = 2\nroot = "/var/lib/docker/containerd"\ndisabled_plugins = ["io.containerd.grpc.v1.cri"]\n' >/etc/containerd/config.toml
echo "The machine for builds of apps is ready"
