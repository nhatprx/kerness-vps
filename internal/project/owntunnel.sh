#!/bin/sh
# The Cloudflare Tunnel for the domains of a developer. It runs as root inside a project, never on the VPS itself.
# The exit codes from 90 on are in owntunnel.go.
set -eu
unit=/etc/systemd/system/vps-control-tunnel.service
[ -d /run/systemd/system ] || exit 95

case $1 in
prepare)
  # Only root may get to the token, and the file itself belongs to a user of the VPS that does not exist here.
  mkdir -p /etc/vps-control-tunnel /var/lib/vps-control-tunnel
  chmod 700 /etc/vps-control-tunnel
  chmod 755 /var/lib/vps-control-tunnel
  ;;
on) # ID: of the tunnel. It is in the unit, so that another tunnel means a restart
  # Both files come from the VPS and are in no snapshot. Where they were, a copy of this project has empty ones, so the
  # tunnel does not start there.
  cat >"$unit.new" <<UNIT
# The tunnel $2
[Unit]
Description=Cloudflare Tunnel for the domains of this project
Wants=network-online.target
After=network-online.target
ConditionFileNotEmpty=/etc/vps-control-tunnel/token
ConditionFileNotEmpty=/var/lib/vps-control-tunnel/cloudflared
StartLimitIntervalSec=0

[Service]
DynamicUser=yes
# Its user must not read the folder of the token. LoadCredential would be made for this, but the images for containers
# turn it off for all services.
RuntimeDirectory=vps-control-tunnel
RuntimeDirectoryMode=0700
ExecStartPre=+/bin/cp /etc/vps-control-tunnel/token %t/vps-control-tunnel/token
ExecStart=/var/lib/vps-control-tunnel/cloudflared tunnel --no-autoupdate --grace-period 5s run --token-file %t/vps-control-tunnel/token
# Also after the project has run out of memory: nothing in a project can be kept from ending then.
Restart=always
RestartSec=5
NoNewPrivileges=yes
CapabilityBoundingSet=
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
UNIT
  # Right after the start of the project, systemd does not answer yet.
  tries=0
  until systemctl list-units --type=target >/dev/null 2>&1; do
    tries=$((tries + 1))
    [ $tries != 20 ] || exit 96
    sleep 1
  done
  verb=start
  if cmp -s "$unit.new" "$unit"; then
    rm "$unit.new"
  else
    mv "$unit.new" "$unit"
    systemctl daemon-reload
    verb=restart
  fi
  systemctl enable --quiet vps-control-tunnel.service
  systemctl $verb --no-block vps-control-tunnel.service
  ;;
off)
  systemctl disable --quiet --now vps-control-tunnel.service || true
  rm -f "$unit"
  systemctl daemon-reload
  ;;
esac
