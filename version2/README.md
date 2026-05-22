**可落地的生产版方案**，兼容：

* 新程序：有 HTTP `/health`
* 老程序：只有进程 / 端口 / PID 文件
* EC2 当前环境
* 后续迁移到 Docker / ECS / K8s

---

# 1. 推荐目录结构

```bash
/opt/myapp/
  app/
    app.jar
  bin/
    start.sh
    stop.sh
  watchdog/
    watchdog.py
    config.yaml
  logs/
    watchdog.log
  run/
    myapp.maintenance
```

---

# 2. systemd 管理应用本体

`/etc/systemd/system/myapp.service`

```ini
[Unit]
Description=MyApp Service
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=ec2-user
WorkingDirectory=/opt/myapp/app

ExecStart=/usr/bin/java -jar /opt/myapp/app/app.jar
ExecStop=/bin/kill -TERM $MAINPID

Restart=always
RestartSec=10

StartLimitIntervalSec=300
StartLimitBurst=5

KillSignal=SIGTERM
TimeoutStopSec=30

StandardOutput=journal
StandardError=journal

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

# 3. watchdog 配置文件

`/opt/myapp/watchdog/config.yaml`

```yaml
service:
  name: myapp
  restart_command: "sudo systemctl restart myapp"
  status_command: "systemctl is-active myapp"

maintenance:
  file: "/opt/myapp/run/myapp.maintenance"

check:
  mode: "auto"
  interval_seconds: 15
  failure_threshold: 3

process:
  keyword: "app.jar"

pid:
  file: ""

port:
  enabled: true
  host: "127.0.0.1"
  port: 8080

http:
  enabled: false
  url: "http://127.0.0.1:8080/health"
  timeout_seconds: 3
  expected_status: 200

restart_policy:
  cooldown_seconds: 60
  max_restarts_per_hour: 5
  fatal_file: "/opt/myapp/run/myapp.watchdog.fatal"

alert:
  enabled: false
  webhook_url: ""
```

老程序建议：

```yaml
check:
  mode: "process"
```

TCP 服务建议：

```yaml
check:
  mode: "port"
```

新程序建议：

```yaml
check:
  mode: "http"
```

不确定时用：

```yaml
check:
  mode: "auto"
```

---

# 4. 生产版 watchdog.py

`/opt/myapp/watchdog/watchdog.py`

```python
#!/usr/bin/env python3

import os
import time
import socket
import logging
import subprocess
from pathlib import Path
from collections import deque
from datetime import datetime, timedelta

import yaml
import requests


CONFIG_PATH = "/opt/myapp/watchdog/config.yaml"


def load_config():
    with open(CONFIG_PATH, "r", encoding="utf-8") as f:
        return yaml.safe_load(f)


def setup_logger(service_name):
    log_path = f"/opt/myapp/logs/{service_name}-watchdog.log"
    logging.basicConfig(
        filename=log_path,
        level=logging.INFO,
        format="%(asctime)s %(levelname)s %(message)s",
    )


def shell_ok(command):
    result = subprocess.run(
        command,
        shell=True,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    return result.returncode == 0


def command_output(command):
    result = subprocess.run(
        command,
        shell=True,
        capture_output=True,
        text=True,
    )
    return result.returncode, result.stdout.strip(), result.stderr.strip()


def check_process(keyword):
    if not keyword:
        return False
    return shell_ok(f"pgrep -f '{keyword}'")


def check_pid_file(pid_file):
    if not pid_file:
        return False

    path = Path(pid_file)
    if not path.exists():
        return False

    try:
        pid = int(path.read_text().strip())
        os.kill(pid, 0)
        return True
    except Exception:
        return False


def check_port(host, port, timeout=3):
    try:
        with socket.create_connection((host, int(port)), timeout=timeout):
            return True
    except Exception:
        return False


def check_http(url, timeout, expected_status):
    try:
        r = requests.get(url, timeout=timeout)
        return r.status_code == expected_status
    except Exception:
        return False


def send_alert(config, message):
    alert = config.get("alert", {})
    if not alert.get("enabled"):
        return

    webhook_url = alert.get("webhook_url")
    if not webhook_url:
        return

    try:
        requests.post(
            webhook_url,
            json={"text": message},
            timeout=5,
        )
    except Exception as e:
        logging.warning("alert failed: %s", e)


class Watchdog:
    def __init__(self, config):
        self.config = config
        self.service_name = config["service"]["name"]
        self.failure_count = 0
        self.restart_times = deque()

    def maintenance_enabled(self):
        file_path = self.config["maintenance"]["file"]
        return Path(file_path).exists()

    def fatal_enabled(self):
        fatal_file = self.config["restart_policy"]["fatal_file"]
        return Path(fatal_file).exists()

    def set_fatal(self, reason):
        fatal_file = self.config["restart_policy"]["fatal_file"]
        Path(fatal_file).write_text(reason, encoding="utf-8")
        logging.error("fatal mode enabled: %s", reason)
        send_alert(self.config, f"[{self.service_name}] fatal mode: {reason}")

    def clean_old_restart_times(self):
        now = datetime.utcnow()
        while self.restart_times and self.restart_times[0] < now - timedelta(hours=1):
            self.restart_times.popleft()

    def restart_allowed(self):
        policy = self.config["restart_policy"]
        self.clean_old_restart_times()

        max_per_hour = int(policy["max_restarts_per_hour"])
        if len(self.restart_times) >= max_per_hour:
            self.set_fatal(f"restart limit exceeded: {max_per_hour}/hour")
            return False

        cooldown = int(policy["cooldown_seconds"])
        if self.restart_times:
            last_restart = self.restart_times[-1]
            if datetime.utcnow() < last_restart + timedelta(seconds=cooldown):
                logging.warning("restart skipped due to cooldown")
                return False

        return True

    def restart_service(self):
        if not self.restart_allowed():
            return

        command = self.config["service"]["restart_command"]
        logging.warning("restarting service: %s", command)

        code, out, err = command_output(command)

        self.restart_times.append(datetime.utcnow())

        if code == 0:
            logging.info("restart command succeeded")
            send_alert(self.config, f"[{self.service_name}] restarted")
        else:
            logging.error("restart command failed: %s", err)
            send_alert(self.config, f"[{self.service_name}] restart failed: {err}")

    def check_health(self):
        mode = self.config["check"]["mode"]

        if mode == "process":
            return self.check_process_mode()

        if mode == "pid":
            return self.check_pid_mode()

        if mode == "port":
            return self.check_port_mode()

        if mode == "http":
            return self.check_http_mode()

        if mode == "auto":
            return self.check_auto_mode()

        logging.error("unknown check mode: %s", mode)
        return False

    def check_process_mode(self):
        keyword = self.config["process"]["keyword"]
        return check_process(keyword)

    def check_pid_mode(self):
        pid_file = self.config["pid"]["file"]
        return check_pid_file(pid_file)

    def check_port_mode(self):
        port_cfg = self.config["port"]
        return check_port(port_cfg["host"], port_cfg["port"])

    def check_http_mode(self):
        http_cfg = self.config["http"]
        return check_http(
            http_cfg["url"],
            int(http_cfg["timeout_seconds"]),
            int(http_cfg["expected_status"]),
        )

    def check_auto_mode(self):
        http_cfg = self.config["http"]
        port_cfg = self.config["port"]

        if http_cfg.get("enabled"):
            if not self.check_http_mode():
                return False

        if port_cfg.get("enabled"):
            if not self.check_port_mode():
                return False

        return self.check_process_mode()

    def run_once(self):
        if self.maintenance_enabled():
            logging.info("maintenance mode enabled, skip check")
            return

        if self.fatal_enabled():
            logging.error("fatal mode enabled, skip restart")
            return

        healthy = self.check_health()

        if healthy:
            if self.failure_count > 0:
                logging.info("service recovered")
            self.failure_count = 0
            return

        self.failure_count += 1
        logging.warning("health check failed: %s", self.failure_count)

        threshold = int(self.config["check"]["failure_threshold"])

        if self.failure_count >= threshold:
            self.restart_service()
            self.failure_count = 0

    def run_forever(self):
        interval = int(self.config["check"]["interval_seconds"])

        logging.info("watchdog started for %s", self.service_name)

        while True:
            try:
                self.config = load_config()
                self.run_once()
            except Exception as e:
                logging.exception("watchdog loop error: %s", e)

            time.sleep(interval)


def main():
    config = load_config()
    setup_logger(config["service"]["name"])
    Watchdog(config).run_forever()


if __name__ == "__main__":
    main()
```

依赖：

```bash
sudo pip3 install pyyaml requests
```

---

# 5. watchdog 也用 systemd 管

`/etc/systemd/system/myapp-watchdog.service`

```ini
[Unit]
Description=MyApp Watchdog
After=network-online.target myapp.service
Wants=network-online.target

[Service]
Type=simple
User=root
WorkingDirectory=/opt/myapp/watchdog

ExecStart=/usr/bin/python3 /opt/myapp/watchdog/watchdog.py

Restart=always
RestartSec=10

StandardOutput=journal
StandardError=journal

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

# 6. 运维命令标准化

进入维护模式：

```bash
sudo touch /opt/myapp/run/myapp.maintenance
sudo systemctl stop myapp
```

退出维护模式：

```bash
sudo rm -f /opt/myapp/run/myapp.maintenance
sudo rm -f /opt/myapp/run/myapp.watchdog.fatal
sudo systemctl start myapp
```

查看应用：

```bash
systemctl status myapp
journalctl -u myapp -f
```

查看 watchdog：

```bash
systemctl status myapp-watchdog
tail -f /opt/myapp/logs/myapp-watchdog.log
```

---

# 7. logrotate

`/etc/logrotate.d/myapp-watchdog`

```conf
/opt/myapp/logs/*-watchdog.log {
    daily
    rotate 14
    compress
    missingok
    notifempty
    copytruncate
}
```

---

# 8. 老程序支持策略

## 只有进程

```yaml
check:
  mode: "process"

process:
  keyword: "legacy-app"
```

## 有 PID 文件

```yaml
check:
  mode: "pid"

pid:
  file: "/var/run/legacy.pid"
```

## 有 TCP 端口

```yaml
check:
  mode: "port"

port:
  enabled: true
  host: "127.0.0.1"
  port: 9000
```

## 有 HTTP health

```yaml
check:
  mode: "http"

http:
  enabled: true
  url: "http://127.0.0.1:8080/actuator/health"
```

---

# 9. 新程序标准

新程序尽量统一提供：

```text
/health/live     进程是否活着
/health/ready    是否可接流量
/metrics         Prometheus metrics
```

最低要求：

```text
/health
```

并支持：

* SIGTERM 优雅关闭
* 日志 stdout/stderr
* 配置外置
* 启动失败直接退出
* 不要静默吞异常

---

# 10. 推荐生产运维体系

## Phase 1：EC2 标准化

```text
systemd
watchdog
maintenance flag
journalctl
logrotate
```

适合现在。

---

## Phase 2：监控报警

建议加：

```text
CloudWatch Agent
CloudWatch Alarm
SNS / Slack / Teams webhook
```

监控：

* CPU
* Memory
* Disk
* systemd service failed
* watchdog fatal file exists
* restart count

---

## Phase 3：部署标准化

建议目录：

```text
/opt/myapp/releases/20260522-001/
/opt/myapp/current -> releases/20260522-001
```

回滚：

```bash
ln -sfn /opt/myapp/releases/old-version /opt/myapp/current
systemctl restart myapp
```

---

## Phase 4：Docker 化

保留：

* `/health`
* maintenance 概念
* restart policy
* 日志 stdout

Docker 替代：

```text
systemd restart
```

---

## Phase 5：ECS / Kubernetes

迁移为：

| EC2                 | ECS / K8s                          |
| ------------------- | ---------------------------------- |
| systemd Restart     | task / pod restart                 |
| watchdog http check | health check / livenessProbe       |
| maintenance file    | scale down / drain / readiness off |
| journalctl          | CloudWatch / Loki                  |
| release symlink     | image tag                          |

---

# 我的最终建议

现在就采用：

```text
systemd 管进程
watchdog 判断健康
maintenance flag 控制人工维护
restart storm 防护
fatal mode 防止无限重启
```

新程序逐步补：

```text
/health
/metrics
SIGTERM graceful shutdown
```

老程序先接入：

```text
process / pid / port check
```

这套方案迁移成本低，不会把你锁死在 EC2。
