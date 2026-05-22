# logrotate-go

Minimal Go log rotation daemon for legacy EC2/Linux hosts where system `logrotate` may be unavailable.

It uses `copy + truncate` so JVM/Spring Boot processes can keep writing to the same `current.log` file without reopening file descriptors.

## Features

- No runtime dependencies beyond the compiled Go binary
- Multi-file config via `conf.d/*.conf`
- Size-based rotation
- Optional gzip compression
- Retention by days and max file count
- REST API for AI/automation
- CLI wrapper
- One-shot mode for cron/manual use

## Build

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o logrotated ./cmd/logrotated
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o logrotatectl ./cmd/logrotatectl
```

## Layout

```text
/opt/logrotated/
  logrotated
  logrotatectl
  conf.d/
    myapp.conf
  logs/
    logrotated.log
  state/
    services.json
```

## Config

```conf
NAME=myapp
PATH=/opt/apps/myapp/logs/current.log
ARCHIVE_DIR=/opt/apps/myapp/logs/archive
MAX_SIZE_MB=500
COMPRESS=true
KEEP_DAYS=7
KEEP_FILES=20
ENABLED=true
```

## Run daemon

```bash
/opt/logrotated/logrotated --conf-dir /opt/logrotated/conf.d --interval 30 --listen 127.0.0.1:18082
```

## One-shot mode

```bash
/opt/logrotated/logrotated --conf-dir /opt/logrotated/conf.d --once
/opt/logrotated/logrotated --conf-dir /opt/logrotated/conf.d --once --force
```

## API

```bash
curl http://127.0.0.1:18082/api/logs
curl -X POST http://127.0.0.1:18082/api/reload
curl -X POST 'http://127.0.0.1:18082/api/rotate?name=myapp'
curl -X POST 'http://127.0.0.1:18082/api/rotate?name=myapp&force=1'
```

## CLI

```bash
logrotatectl list
logrotatectl reload
logrotatectl rotate myapp
logrotatectl force-rotate myapp
```

## Notes

- Keep the API bound to `127.0.0.1` unless protected by VPN/auth/reverse proxy.
- This is intended as a legacy fallback, not a replacement for centralized logging.
- For container/ECS/Kubernetes, prefer stdout and platform log drivers.
