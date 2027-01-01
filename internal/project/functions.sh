# shellcheck shell=sh disable=SC2154
# Runs after machine.sh and node.sh in a new Debian container, and makes it the machine that those with functions are copied
# from. internal/functions/step.sh does the rest in each of them.
cd /
rm -rf "$OLDPWD"
# Functions can print without end. What they print stays over a restart.
mkdir -p /etc/systemd/journald.conf.d /var/log/journal
cat >/etc/systemd/journald.conf.d/functions.conf <<'END'
[Journal]
Storage=persistent
SystemMaxUse=100M
SystemMaxFileSize=10M
RateLimitIntervalSec=10s
RateLimitBurst=2000
END
# Nothing in these machines needs it, and nobody signs in there.
systemctl disable -q apt-daily.timer apt-daily-upgrade.timer systemd-timesyncd.service 2>/dev/null || true
# Each copy makes these itself.
$apt clean
rm -rf /var/lib/apt/lists/* /var/log/journal/* /var/lib/systemd/random-seed /var/lib/systemd/credential.secret /tmp/* /var/tmp/*
[ -L /var/lib/dbus/machine-id ] || rm -f /var/lib/dbus/machine-id
: >/etc/machine-id
echo "The machine for functions is ready"
