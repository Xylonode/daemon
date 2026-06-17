#!/usr/bin/env bash
# Xylonode daemon installer. Run on a node you want to connect to your panel:
#
#   curl -fsSL <PANEL_URL>/install.sh | sudo PANEL_URL=<PANEL_URL> DAEMON_TOKEN=<token> bash
#
# Downloads the daemon binary from the panel, installs a systemd service, and
# starts it. The daemon dials OUT to the panel, so no inbound ports are needed.
set -euo pipefail

: "${PANEL_URL:?PANEL_URL must be set}"
: "${DAEMON_TOKEN:?DAEMON_TOKEN must be set}"

if [ "$(id -u)" -ne 0 ]; then
  echo "Please run as root (sudo)." >&2
  exit 1
fi

BIN=/usr/local/bin/xylonode-daemon
ENV_FILE=/etc/xylonode-daemon.env
UNIT=/etc/systemd/system/xylonode-daemon.service

echo "==> Downloading daemon from ${PANEL_URL}/dl/xylonode-daemon"
curl -fsSL "${PANEL_URL%/}/dl/xylonode-daemon" -o "$BIN"
chmod +x "$BIN"

echo "==> Writing ${ENV_FILE}"
umask 077
cat > "$ENV_FILE" <<ENV
PANEL_URL=${PANEL_URL%/}
DAEMON_TOKEN=${DAEMON_TOKEN}
ENV

echo "==> Installing systemd service"
cat > "$UNIT" <<'UNIT'
[Unit]
Description=Xylonode Daemon
After=network-online.target docker.service
Wants=network-online.target

[Service]
EnvironmentFile=/etc/xylonode-daemon.env
ExecStart=/usr/local/bin/xylonode-daemon
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
UNIT

systemctl daemon-reload
systemctl enable --now xylonode-daemon

echo "==> Done. Status:"
systemctl --no-pager --lines=5 status xylonode-daemon || true
