#!/usr/bin/env bash
# Builds the relay and installs it on the server: cmd/vicerelay/deploy.sh root@server [ssh options]
# This disconnects everyone; hosts reconnect by themselves within a few seconds.
set -euo pipefail
cd "$(dirname "$0")/../.."
server=$1; shift
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$work/vicerelay" ./cmd/vicerelay
tr -d '\r' < cmd/vicerelay/vicerelay.service > "$work/vicerelay.service"
tar -C "$work" -cz vicerelay vicerelay.service | ssh "$@" "$server" '
  set -e
  test -s /etc/vicerelay/vatsim.env || { echo "Put the VATSIM settings in /etc/vicerelay/vatsim.env first; see README.md" >&2; exit 1; }
  mkdir -p /opt/vicerelay && cd /opt/vicerelay && tar -xz --no-same-owner
  chmod 755 vicerelay && mv vicerelay.service /etc/systemd/system/
  systemctl daemon-reload && systemctl enable -q vicerelay && systemctl restart vicerelay
  sleep 2; systemctl is-active vicerelay'
