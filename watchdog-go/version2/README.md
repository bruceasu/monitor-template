# watchdogd v1

Lightweight runtime control plane for EC2 and legacy/modern Java services.

## Build

```bash
go build -o watchdogd ./cmd/watchdogd
go build -o watchdogctl ./cmd/watchdogctl
```

## Install layout

```bash
sudo sh scripts/install-layout.sh
sudo cp watchdogd watchdogctl /opt/watchdog/bin/
sudo cp configs/examples/*.conf /opt/watchdog/conf.d/
sudo cp configs/systemd/watchdogd.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable watchdogd
sudo systemctl start watchdogd
```

## Config examples

Legacy:

```conf
NAME=legacy-order
MODE=legacy
RESTART_COMMAND=systemctl restart legacy-order
PROCESS_KEYWORD=legacy-order.jar
PORT_ENABLED=true
PORT_HOST=127.0.0.1
PORT=9000
```

Modern Spring Boot:

```conf
NAME=payment
MODE=modern
RESTART_COMMAND=systemctl restart payment
PROCESS_KEYWORD=payment.jar
PORT_ENABLED=true
PORT_HOST=127.0.0.1
PORT=8080
HTTP_ENABLED=true
HTTP_URL=http://127.0.0.1:8080/actuator/health/liveness
```

## CLI

```bash
/opt/watchdog/bin/watchdogctl list
/opt/watchdog/bin/watchdogctl status payment
/opt/watchdog/bin/watchdogctl restart payment
/opt/watchdog/bin/watchdogctl maintenance on payment
/opt/watchdog/bin/watchdogctl maintenance off payment
/opt/watchdog/bin/watchdogctl fatal clear payment
/opt/watchdog/bin/watchdogctl reload
```

## REST API

```bash
curl http://127.0.0.1:18080/api/services
curl http://127.0.0.1:18080/api/services/payment
curl -X POST http://127.0.0.1:18080/api/services/payment/restart
curl -X POST http://127.0.0.1:18080/api/services/payment/maintenance/on
curl -X POST http://127.0.0.1:18080/api/services/payment/maintenance/off
curl -X POST http://127.0.0.1:18080/api/services/payment/fatal/clear
curl -X POST http://127.0.0.1:18080/api/reload
```

## Design notes

- No hot reload. Config changes are applied only after `watchdogctl reload` or `POST /api/reload`.
- Query API has no side effects.
- Command API performs explicit operations.
- Auto-restart is local and policy-based.
- Restart storm creates `/opt/watchdog/runtime/fatal/<service>.flag`.
- Maintenance creates `/opt/watchdog/runtime/maintenance/<service>.flag`.
- Log rotation is intentionally not integrated. Use the separate `logrotated` tool or system logrotate.
