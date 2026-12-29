#!/bin/sh
# Puts Agent Pool on the VPS, or updates it: deploy/agent-pool/deploy.sh vps@vps [SOURCE] [VERSION]
# SOURCE is a git checkout of Agent Pool. Only files that are in git are sent, never its data folder.
set -eu
target=${1:?Cách dùng: deploy/agent-pool/deploy.sh user@vps [thư mục agent-pool] [phiên bản]}
here=$(cd "$(dirname "$0")" && pwd)
source=${2:-$here/../../../agent-pool}
version=${3:-$(git -C "$source" describe --tags --abbrev=0)}
font=node_modules/@fontsource/questrial/files

out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
echo "Đang gửi Agent Pool ${version}…"
git -C "$source" archive -o "$out/app.tar" "$version" package.json src engine assets/logo.svg
# The font is the only package that it needs. Without it the page uses another font.
if [ -d "$source/$font" ]; then COPYFILE_DISABLE=1 tar --no-xattrs -C "$source" -cf "$out/font.tar" "$font"; fi
cp "$here/install.sh" "$here/agent-pool.service" "$here/start-proxy.mjs" "$out/"

# A private directory: a fixed path in /tmp could be tampered with before sudo runs it.
remote=$(ssh "$target" mktemp -d)
scp -q "$out"/* "$target:$remote/"
ssh -t "$target" "sudo sh '$remote/install.sh'; code=\$?; rm -rf '$remote'; exit \$code"
