#!/bin/bash
set -e

BASE=/opt/watchdog
mkdir -p "$BASE/conf.d" "$BASE/runtime/maintenance" "$BASE/runtime/fatal" "$BASE/logs" "$BASE/state"

cp ./bin/watchdogd "$BASE/watchdogd"
cp ./bin/watchdogctl "$BASE/watchdogctl"
chmod +x "$BASE/watchdogd" "$BASE/watchdogctl"

if [ ! -f "$BASE/watchdogd.toml" ]; then
  cp ./examples/watchdogd.toml "$BASE/watchdogd.toml"
fi

cp ./deploy/watchdogd.service /etc/systemd/system/watchdogd.service
ln -sfn "$BASE/watchdogctl" /usr/local/bin/watchdogctl

systemctl daemon-reload
systemctl enable watchdogd
systemctl restart watchdogd

echo "installed watchdogd"
