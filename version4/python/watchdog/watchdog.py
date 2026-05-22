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