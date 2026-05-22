下面是一套**最小依赖、可直接落地**的实施模板。

目标结构：

```bash
/opt/apps/myapp/
  app/
    app.jar
  bin/
    start.sh
    stop.sh
    appctl
  conf/
    app.env
    watchdog.conf
  logs/
  run/
  dumps/
  watchdog/
    watchdog.py
```

---

# 1. 通用配置：`conf/app.env`

```bash
APP_NAME=myapp
APP_HOME=/opt/apps/myapp
APP_USER=ec2-user

JAVA_BIN=/usr/bin/java
JAR_FILE=/opt/apps/myapp/app/app.jar

JAVA_XMS=512m
JAVA_XMX=1024m

SPRING_PROFILES_ACTIVE=prod
SERVER_PORT=8080
```

---

# 2. Legacy / Modern 共用启动脚本：`bin/start.sh`

```bash
#!/bin/bash
set -e

APP_HOME=/opt/apps/myapp
. "$APP_HOME/conf/app.env"

mkdir -p "$APP_HOME/logs" "$APP_HOME/run" "$APP_HOME/dumps"

DATE=$(date +%Y%m%d-%H%M%S)
LOG_FILE="$APP_HOME/logs/${APP_NAME}-${DATE}.log"

ln -sfn "$LOG_FILE" "$APP_HOME/logs/current.log"

echo $$ > "$APP_HOME/run/${APP_NAME}.pid"

exec "$JAVA_BIN" \
  -server \
  -Xms"$JAVA_XMS" \
  -Xmx"$JAVA_XMX" \
  -XX:+HeapDumpOnOutOfMemoryError \
  -XX:HeapDumpPath="$APP_HOME/dumps" \
  -XX:+CrashOnOutOfMemoryError \
  -Djava.security.egd=file:/dev/urandom \
  -Dspring.profiles.active="$SPRING_PROFILES_ACTIVE" \
  -Dserver.port="$SERVER_PORT" \
  -jar "$JAR_FILE" \
  >> "$LOG_FILE" 2>&1
```

授权：

```bash
chmod +x /opt/apps/myapp/bin/start.sh
```

---

# 3. 停止脚本：`bin/stop.sh`

```bash
#!/bin/bash

APP_HOME=/opt/apps/myapp
. "$APP_HOME/conf/app.env"

PID_FILE="$APP_HOME/run/${APP_NAME}.pid"

if [ ! -f "$PID_FILE" ]; then
  echo "PID file not found"
  exit 0
fi

PID=$(cat "$PID_FILE")

if ! kill -0 "$PID" 2>/dev/null; then
  echo "Process not running"
  rm -f "$PID_FILE"
  exit 0
fi

echo "Stopping $APP_NAME, pid=$PID"

kill -TERM "$PID"

for i in $(seq 1 30); do
  if ! kill -0 "$PID" 2>/dev/null; then
    echo "Stopped"
    rm -f "$PID_FILE"
    exit 0
  fi
  sleep 1
done

echo "Force killing $APP_NAME"
kill -KILL "$PID" 2>/dev/null || true
rm -f "$PID_FILE"
```

授权：

```bash
chmod +x /opt/apps/myapp/bin/stop.sh
```

---

# 4. systemd：应用服务

`/etc/systemd/system/myapp.service`

```ini
[Unit]
Description=MyApp
After=network.target

[Service]
Type=simple
User=ec2-user
WorkingDirectory=/opt/apps/myapp

ExecStart=/opt/apps/myapp/bin/start.sh
ExecStop=/opt/apps/myapp/bin/stop.sh

Restart=always
RestartSec=15

KillSignal=SIGTERM
TimeoutStopSec=40

[Install]
WantedBy=multi-user.target
```

启用：

```bash
sudo systemctl daemon-reload
sudo systemctl enable myapp
sudo systemctl start myapp
```

---

# 5. watchdog 配置：Legacy 示例

`conf/watchdog.conf`

```bash
APP_NAME=myapp
APP_HOME=/opt/apps/myapp

MODE=legacy

PROCESS_KEYWORD=app.jar

PORT_ENABLED=true
PORT_HOST=127.0.0.1
PORT=8080

HTTP_ENABLED=false
HTTP_URL=http://127.0.0.1:8080/actuator/health/liveness

CHECK_INTERVAL=15
FAILURE_THRESHOLD=3
RESTART_COOLDOWN=60
MAX_RESTART_PER_HOUR=5

LOG_KEEP_DAYS=7
DUMP_KEEP_COUNT=3
```

Legacy 推荐：

```bash
MODE=legacy
```

检查逻辑：

```text
process 存活 + 可选 port 检查
```

---

# 6. watchdog 配置：Modern Spring Boot 示例

```bash
APP_NAME=myapp
APP_HOME=/opt/apps/myapp

MODE=modern

PROCESS_KEYWORD=app.jar

PORT_ENABLED=true
PORT_HOST=127.0.0.1
PORT=8080

HTTP_ENABLED=true
HTTP_URL=http://127.0.0.1:8080/actuator/health/liveness

CHECK_INTERVAL=15
FAILURE_THRESHOLD=3
RESTART_COOLDOWN=60
MAX_RESTART_PER_HOUR=5

LOG_KEEP_DAYS=7
DUMP_KEEP_COUNT=3
```

Modern 推荐：

```bash
MODE=modern
```

检查逻辑：

```text
process + port + liveness
```

---

# 7. 低依赖 watchdog：`watchdog/watchdog.py`

不依赖 `requests`、`psutil`、`yaml`，只用 Python 标准库。

```python
#!/usr/bin/env python3

import os
import time
import socket
import subprocess
import urllib.request
from pathlib import Path
from datetime import datetime, timedelta
from collections import deque


CONF_FILE = "/opt/apps/myapp/conf/watchdog.conf"


def load_conf(path):
    conf = {}
    with open(path, "r") as f:
        for line in f:
            line = line.strip()
            if not line or line.startswith("#"):
                continue
            if "=" in line:
                k, v = line.split("=", 1)
                conf[k.strip()] = v.strip()
    return conf


def bool_value(v):
    return str(v).lower() in ("1", "true", "yes", "on")


def log(app_home, message):
    log_dir = Path(app_home) / "logs"
    log_dir.mkdir(parents=True, exist_ok=True)

    line = "%s %s\n" % (
        datetime.now().strftime("%Y-%m-%d %H:%M:%S"),
        message,
    )

    with open(log_dir / "watchdog.log", "a") as f:
        f.write(line)


def shell_ok(command):
    r = subprocess.run(
        command,
        shell=True,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    return r.returncode == 0


def check_process(keyword):
    if not keyword:
        return False
    return shell_ok("pgrep -f '%s'" % keyword)


def check_port(host, port, timeout=3):
    try:
        s = socket.create_connection((host, int(port)), timeout)
        s.close()
        return True
    except Exception:
        return False


def check_http(url, timeout=3):
    try:
        req = urllib.request.Request(url, method="GET")
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return 200 <= resp.status < 300
    except Exception:
        return False


def cleanup_logs(app_home, keep_days):
    log_dir = Path(app_home) / "logs"
    if not log_dir.exists():
        return

    now = time.time()
    keep_seconds = int(keep_days) * 86400

    for p in log_dir.glob("*.log"):
        if p.is_symlink():
            continue
        if p.name == "watchdog.log":
            continue
        try:
            if now - p.stat().st_mtime > keep_seconds:
                p.unlink()
        except Exception:
            pass


def cleanup_dumps(app_home, keep_count):
    dump_dir = Path(app_home) / "dumps"
    if not dump_dir.exists():
        return

    dumps = sorted(
        list(dump_dir.glob("*.hprof")),
        key=lambda x: x.stat().st_mtime,
        reverse=True,
    )

    for p in dumps[int(keep_count):]:
        try:
            p.unlink()
        except Exception:
            pass


class Watchdog:
    def __init__(self):
        self.failures = 0
        self.restart_times = deque()

    def run(self):
        while True:
            conf = load_conf(CONF_FILE)
            app_home = conf["APP_HOME"]

            try:
                self.run_once(conf)
                cleanup_logs(app_home, conf.get("LOG_KEEP_DAYS", "7"))
                cleanup_dumps(app_home, conf.get("DUMP_KEEP_COUNT", "3"))
            except Exception as e:
                log(app_home, "watchdog error: %s" % e)

            time.sleep(int(conf.get("CHECK_INTERVAL", "15")))

    def run_once(self, conf):
        app_name = conf["APP_NAME"]
        app_home = conf["APP_HOME"]

        maintenance_file = Path(app_home) / "run" / "maintenance.flag"
        fatal_file = Path(app_home) / "run" / "fatal.flag"

        if maintenance_file.exists():
            log(app_home, "maintenance mode, skip")
            return

        if fatal_file.exists():
            log(app_home, "fatal mode, skip")
            return

        healthy = self.check_health(conf)

        if healthy:
            if self.failures > 0:
                log(app_home, "service recovered")
            self.failures = 0
            return

        self.failures += 1
        log(app_home, "health failed count=%s" % self.failures)

        threshold = int(conf.get("FAILURE_THRESHOLD", "3"))

        if self.failures >= threshold:
            self.restart(conf)
            self.failures = 0

    def check_health(self, conf):
        mode = conf.get("MODE", "legacy")

        process_ok = check_process(conf.get("PROCESS_KEYWORD", ""))

        if not process_ok:
            return False

        port_enabled = bool_value(conf.get("PORT_ENABLED", "false"))
        http_enabled = bool_value(conf.get("HTTP_ENABLED", "false"))

        if port_enabled:
            port_ok = check_port(
                conf.get("PORT_HOST", "127.0.0.1"),
                conf.get("PORT", "8080"),
            )
            if not port_ok:
                return False

        if mode == "modern" and http_enabled:
            http_ok = check_http(conf["HTTP_URL"])
            if not http_ok:
                return False

        return True

    def restart_allowed(self, conf):
        app_home = conf["APP_HOME"]
        fatal_file = Path(app_home) / "run" / "fatal.flag"

        now = datetime.utcnow()

        while self.restart_times and self.restart_times[0] < now - timedelta(hours=1):
            self.restart_times.popleft()

        max_per_hour = int(conf.get("MAX_RESTART_PER_HOUR", "5"))

        if len(self.restart_times) >= max_per_hour:
            fatal_file.write_text("restart storm detected\n")
            log(app_home, "fatal: restart storm detected")
            return False

        cooldown = int(conf.get("RESTART_COOLDOWN", "60"))

        if self.restart_times:
            last = self.restart_times[-1]
            if now < last + timedelta(seconds=cooldown):
                log(app_home, "restart skipped due to cooldown")
                return False

        return True

    def restart(self, conf):
        app_name = conf["APP_NAME"]
        app_home = conf["APP_HOME"]

        if not self.restart_allowed(conf):
            return

        log(app_home, "restarting service: %s" % app_name)

        r = subprocess.run(
            "systemctl restart %s" % app_name,
            shell=True,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )

        self.restart_times.append(datetime.utcnow())

        if r.returncode == 0:
            log(app_home, "restart success")
        else:
            log(app_home, "restart failed")


if __name__ == "__main__":
    Watchdog().run()
```

授权：

```bash
chmod +x /opt/apps/myapp/watchdog/watchdog.py
```

---

# 8. watchdog systemd

`/etc/systemd/system/myapp-watchdog.service`

```ini
[Unit]
Description=MyApp Watchdog
After=network.target myapp.service

[Service]
Type=simple
User=root
WorkingDirectory=/opt/apps/myapp/watchdog

ExecStart=/usr/bin/python3 /opt/apps/myapp/watchdog/watchdog.py

Restart=always
RestartSec=15

[Install]
WantedBy=multi-user.target
```

启用：

```bash
sudo systemctl daemon-reload
sudo systemctl enable myapp-watchdog
sudo systemctl start myapp-watchdog
```

---

# 9. 统一运维入口：`bin/appctl`

```bash
#!/bin/bash

APP_HOME=/opt/apps/myapp
. "$APP_HOME/conf/app.env"

SERVICE="$APP_NAME"
WATCHDOG="${APP_NAME}-watchdog"

case "$1" in
  start)
    sudo systemctl start "$SERVICE"
    ;;

  stop)
    sudo systemctl stop "$SERVICE"
    ;;

  restart)
    sudo systemctl restart "$SERVICE"
    ;;

  status)
    systemctl status "$SERVICE" --no-pager
    ;;

  logs)
    tail -f "$APP_HOME/logs/current.log"
    ;;

  watchdog-start)
    sudo systemctl start "$WATCHDOG"
    ;;

  watchdog-stop)
    sudo systemctl stop "$WATCHDOG"
    ;;

  watchdog-status)
    systemctl status "$WATCHDOG" --no-pager
    ;;

  watchdog-logs)
    tail -f "$APP_HOME/logs/watchdog.log"
    ;;

  maintenance-on)
    mkdir -p "$APP_HOME/run"
    touch "$APP_HOME/run/maintenance.flag"
    sudo systemctl stop "$SERVICE"
    echo "maintenance enabled"
    ;;

  maintenance-off)
    rm -f "$APP_HOME/run/maintenance.flag"
    rm -f "$APP_HOME/run/fatal.flag"
    sudo systemctl start "$SERVICE"
    echo "maintenance disabled"
    ;;

  fatal-clear)
    rm -f "$APP_HOME/run/fatal.flag"
    echo "fatal flag cleared"
    ;;

  health)
    echo "Process:"
    pgrep -af "$APP_NAME|app.jar" || true

    echo
    echo "Port:"
    if command -v nc >/dev/null 2>&1; then
      nc -z 127.0.0.1 "$SERVER_PORT" && echo "port ok" || echo "port failed"
    else
      echo "nc not installed, skipped"
    fi

    echo
    echo "Maintenance:"
    [ -f "$APP_HOME/run/maintenance.flag" ] && echo "ON" || echo "OFF"

    echo
    echo "Fatal:"
    [ -f "$APP_HOME/run/fatal.flag" ] && echo "ON" || echo "OFF"
    ;;

  *)
    echo "Usage:"
    echo "  appctl start"
    echo "  appctl stop"
    echo "  appctl restart"
    echo "  appctl status"
    echo "  appctl logs"
    echo "  appctl watchdog-start"
    echo "  appctl watchdog-stop"
    echo "  appctl watchdog-status"
    echo "  appctl watchdog-logs"
    echo "  appctl maintenance-on"
    echo "  appctl maintenance-off"
    echo "  appctl fatal-clear"
    echo "  appctl health"
    exit 1
    ;;
esac
```

授权：

```bash
chmod +x /opt/apps/myapp/bin/appctl
ln -sfn /opt/apps/myapp/bin/appctl /usr/local/bin/appctl
```

---

# 10. Spring Boot Modern 配置

`application-prod.yml`

```yaml
server:
  shutdown: graceful

spring:
  lifecycle:
    timeout-per-shutdown-phase: 30s

management:
  endpoints:
    web:
      exposure:
        include: health,info

  endpoint:
    health:
      probes:
        enabled: true
      show-details: never

  health:
    livenessstate:
      enabled: true
    readinessstate:
      enabled: true
```

watchdog 用这个：

```bash
HTTP_URL=http://127.0.0.1:8080/actuator/health/liveness
```

不要用 readiness 做自动重启依据。

---

# 11. 两种策略怎么选

## 老系统

用：

```bash
MODE=legacy
HTTP_ENABLED=false
PORT_ENABLED=true
```

特点：

```text
process + port
```

适合：

* Java 8 老项目
* 非 Web 程序
* 没有 Actuator
* 不方便改代码

---

## 新系统 Spring Boot

用：

```bash
MODE=modern
HTTP_ENABLED=true
PORT_ENABLED=true
```

特点：

```text
process + port + liveness
```

适合：

* Spring Boot 2 / 3
* 可改代码
* 未来迁移 ECS / K8s

---

# 12. 常用命令

```bash
appctl start
appctl stop
appctl restart
appctl status
appctl logs

appctl maintenance-on
appctl maintenance-off

appctl watchdog-status
appctl watchdog-logs

appctl fatal-clear
appctl health
```

这套方案的核心是：

```text
老系统：保活优先
新系统：健康检查优先
运维入口：保持一致
```

这样不会把老系统复杂化，也不会限制新系统演进。
