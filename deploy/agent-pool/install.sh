#!/bin/sh
# Runs on the VPS as root. Comes with deploy.sh. The accounts in /var/lib/agent-pool stay as they are.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
[ "$(id -u)" = 0 ] || { echo "Cần chạy bằng sudo" >&2; exit 1; }

if ! command -v node >/dev/null; then
  echo "Đang cài Node.js…"
  export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
  apt-get update -qq
  apt-get -o DPkg::Lock::Timeout=300 install -y -qq --no-install-recommends nodejs >/dev/null
fi
/usr/bin/node -e 'const [a, b] = process.versions.node.split(".").map(Number); process.exit(a > 22 || (a === 22 && b >= 15) ? 0 : 1)' ||
  { echo "Agent Pool cần Node.js 22.15 trở lên" >&2; exit 1; }

rm -rf /opt/agent-pool.new
install -d -m 755 /opt/agent-pool.new
for part in "$here"/*.tar; do tar -xf "$part" -C /opt/agent-pool.new --no-same-owner; done
install -m 644 "$here/start-proxy.mjs" /opt/agent-pool.new/
chmod -R a+rX /opt/agent-pool.new
install -m 644 "$here/agent-pool.service" /etc/systemd/system/
systemctl daemon-reload
systemctl enable -q agent-pool
systemctl stop agent-pool
rm -rf /opt/agent-pool
mv /opt/agent-pool.new /opt/agent-pool
systemctl start agent-pool
echo "Agent Pool đang chạy. Mở trang Agent Pool trên dashboard."
