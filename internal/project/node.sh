# shellcheck shell=sh disable=SC2154
# Runs after machine.sh, which has download and $apt. Node.js and Python for the machines in which websites and functions are
# built, and for those in which functions run: what is built in the one has to work in the other.
# The checksum is from https://nodejs.org/dist/.
node=24.24.0
case $(uname -m) in
  x86_64) arch=x64 sum=e18f625c59096773a08eabc889e41a9b44a265478ca3ad36441b66f8216dde17 ;;
  *) arch=arm64 sum=1d72b6c0f94bed300f455af7a57c373b1b899cf6768c51176b336a200db5de31 ;;
esac
# shellcheck disable=SC2086
$apt install -y --no-install-recommends ca-certificates curl xz-utils python3 >/dev/null
$apt clean
download "https://nodejs.org/dist/v$node/node-v$node-linux-$arch.tar.xz" node.tar.xz $sum
tar -xJf node.tar.xz -C /usr/local --strip-components=1 --no-same-owner --exclude='*.md' --exclude='*/LICENSE'
