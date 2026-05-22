#!/bin/bash
set -e
mkdir -p /opt/logrotated/conf.d /opt/logrotated/logs /opt/logrotated/state
cp -n examples/conf.d/myapp.conf /opt/logrotated/conf.d/myapp.conf || true
cp examples/systemd/logrotated.service /etc/systemd/system/logrotated.service
systemctl daemon-reload
