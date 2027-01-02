#!/usr/bin/env bash
# Builds the relay and copies it to the server: cmd/vicerelay/deploy.sh root@server [ssh options]
# The one that is running stays until someone runs vicerelay-activate there,
# which disconnects everyone; hosts reconnect by themselves within a few seconds.
set -euo pipefail
cd "$(dirname "$0")/../.."
server=$1; shift
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$work/vicerelay.new" ./cmd/vicerelay
tr -d '\r' < cmd/vicerelay/vicerelay.service > "$work/vicerelay.service.new"
tr -d '\r' < cmd/vicerelay/vicerelay-activate > "$work/vicerelay-activate"
tr -d '\r' < .env.example | sed 's|^VATSIM_URL=.*|VATSIM_URL=https://auth.vatsim.net|; s|^# VATSIM login settings.*|# VATSIM login settings for the relay. After a change, run: vicerelay-activate|; s|^# .env holds a secret.*|# This file holds a secret: never share it.|' > "$work/vatsim.env"
tar -C "$work" -cz . | ssh "$@" "$server" '
  set -e
  tmp=$(mktemp -d); trap "rm -rf $tmp" EXIT
  tar -C "$tmp" -xz --no-same-owner
  mkdir -p /opt/vicerelay && mkdir -p -m 700 /etc/vicerelay
  install -m 755 "$tmp/vicerelay.new" /opt/vicerelay/vicerelay.new
  install -m 644 "$tmp/vicerelay.service.new" /opt/vicerelay/vicerelay.service.new
  install -m 755 "$tmp/vicerelay-activate" /usr/local/sbin/vicerelay-activate
  test -e /etc/vicerelay/vatsim.env || install -m 600 "$tmp/vatsim.env" /etc/vicerelay/vatsim.env
  echo "Copied. Check /etc/vicerelay/vatsim.env, and then run vicerelay-activate on the server."'
