# watchdogd

Lightweight runtime manager for EC2 and legacy Linux environments.

## Scope

- Multi-service watchdog daemon
- Explicit config reload, no hot reload
- Process / port / HTTP liveness checks
- Maintenance and fatal flags
- Restart storm protection
- REST API for AI or automation
- CLI for SSH/manual operation
- No runtime dependencies after build

## Build

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/watchdogd ./cmd/watchdogd
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o bin/watchdogctl ./cmd/watchdogctl
```

## Install

```bash
sudo ./scripts/install.sh
```

## Directory

```text
/opt/watchdog/
  watchdogd
  watchdogctl
  watchdogd.toml
  conf.d/*.toml
  runtime/maintenance/*.flag
  runtime/fatal/*.flag
  logs/watchdogd.log
  state/services.json
```

## Service config

Copy an example:

```bash
sudo cp examples/payment-modern.toml /opt/watchdog/conf.d/payment.toml
sudo watchdogctl reload
```

## CLI

```bash
watchdogctl list
watchdogctl status payment
watchdogctl restart payment
watchdogctl check payment
watchdogctl maintenance on payment
watchdogctl maintenance off payment
watchdogctl fatal-clear payment
watchdogctl reload
```

## REST API

```bash
curl http://127.0.0.1:8765/api/services
curl -X POST http://127.0.0.1:8765/api/services/payment/restart
curl -X POST http://127.0.0.1:8765/api/services/payment/maintenance/on
curl -X POST http://127.0.0.1:8765/api/services/payment/maintenance/off
curl -X POST http://127.0.0.1:8765/api/services/payment/fatal/clear
curl -X POST http://127.0.0.1:8765/api/reload
```

If `api_token` is set in `watchdogd.toml`, add:

```bash
-H "Authorization: Bearer <token>"
```

## Health strategy

Legacy services should normally use process + optional port checks.

Modern Spring Boot services should use process + port + `/actuator/health/liveness`.
Do not use readiness as the restart trigger.

## Notes

`reload` only reloads watchdogd service configs. It does not restart application services.
