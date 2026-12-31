# Runs as root in a new Debian container, and makes it the machine that builds of websites start from.
set -eu
# The checksum of Node.js is from https://nodejs.org/dist/, the one of Corepack from the file in the npm registry.
node=24.24.0
case $(uname -m) in
  x86_64) arch=x64 sum=e18f625c59096773a08eabc889e41a9b44a265478ca3ad36441b66f8216dde17 ;;
  *) arch=arm64 sum=1d72b6c0f94bed300f455af7a57c373b1b899cf6768c51176b336a200db5de31 ;;
esac
corepack=0.37.0
corepack_sum=6d6d915f2ff791d251248003ba839842735be525adec278f7058755c51f5ef60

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
# Some npm packages compile a part of themselves.
$apt install -y --no-install-recommends ca-certificates curl git xz-utils python3 make g++ >/dev/null
$apt clean

download() {
  echo "Downloading $1"
  curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1000 --speed-time 60 -o "$2" "$1"
  echo "$3  $2" | sha256sum -c --quiet
}
cd "$(mktemp -d)"
download "https://nodejs.org/dist/v$node/node-v$node-linux-$arch.tar.xz" node.tar.xz $sum
tar -xJf node.tar.xz -C /usr/local --strip-components=1 --no-same-owner --exclude='*.md' --exclude='*/LICENSE'
# Corepack gets the version of pnpm or Yarn that a project asks for.
download "https://registry.npmjs.org/corepack/-/corepack-$corepack.tgz" corepack.tgz $corepack_sum
npm install --global --no-audit --no-fund ./corepack.tgz >/dev/null
corepack enable
rm -rf "$PWD"

useradd --uid 1000 --user-group --home-dir /build --shell /bin/sh builder
install -d -o builder -g builder /build /build/code
echo "The machine for builds is ready"
