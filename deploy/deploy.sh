#!/bin/sh
# Updates the dashboard on the VPS, and vps-connect for this computer: deploy/deploy.sh vps@vps
# A new VPS comes from the installer for Windows instead; see release.sh.
set -eu
target=${1:?Cách dùng: deploy/deploy.sh user@vps}
cd "$(dirname "$0")/.."

case $(ssh "$target" uname -m) in
  x86_64) arch=amd64 ;;
  aarch64) arch=arm64 ;;
  *) echo "Kiến trúc CPU chưa được hỗ trợ" >&2; exit 1 ;;
esac
npm ci --silent
npm run build
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
# Counts as newer than every release until now, so that the dashboard does not offer one of those. In UTC, as in release.sh.
version=$(date -u +%Y.%m.%d-%H%M)
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags="-s -w -X vps-control/internal/update.Version=$version" -o "$out/vps-control" ./cmd/vps-control
go build -trimpath -ldflags='-s -w' -o bin/vps-connect ./cmd/vps-connect
cp deploy/install.sh deploy/*.service "$out/"

# A private directory: a fixed path in /tmp could be tampered with before sudo runs it.
remote=$(ssh "$target" mktemp -d)
scp -q "$out"/* "$target:$remote/"
# -t lets sudo ask for a password.
ssh -t "$target" "sudo sh '$remote/install.sh' \"\$(id -un)\"; code=\$?; rm -rf '$remote'; exit \$code"

echo "Đang chờ dashboard khởi động lại…"
sleep 6
tries=0
until ssh -o ConnectTimeout=5 "$target" 'systemctl is-active --quiet vps-control && [ "$(systemctl show -P NRestarts vps-control)" = 0 ]' 2>/dev/null; do
  tries=$((tries + 1))
  if [ $tries = 20 ]; then
    echo "Dashboard chưa chạy lại được:" >&2
    ssh "$target" journalctl -u vps-control -n 30 --no-pager
    exit 1
  fi
  sleep 5
done
echo "Dashboard đang chạy, phiên bản $version. Nếu vps-connect cũng có thay đổi: bin/vps-connect install"
