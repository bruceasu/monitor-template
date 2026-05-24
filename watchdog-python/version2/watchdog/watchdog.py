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

# sudo pip3 install pyyaml requests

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