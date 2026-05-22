import os
import time
import subprocess
import requests
from pathlib import Path

# maintenance mode 怎么用
# 进入维护：
# touch /tmp/maintenance
# 恢复：
# rm /tmp/maintenance

HEALTH_URL = "http://127.0.0.1:8080/health"

START_CMD = "/app/start.sh"

MAINTENANCE_FILE = "/tmp/maintenance"

CHECK_INTERVAL = 15

RESTART_COOLDOWN = 60

FAIL_THRESHOLD = 3

fail_count = 0
last_restart = 0


def in_maintenance():
    return Path(MAINTENANCE_FILE).exists()


def healthy():
    try:
        r = requests.get(HEALTH_URL, timeout=3)
        return r.status_code == 200
    except:
        return False


def restart():
    global last_restart

    now = time.time()

    if now - last_restart < RESTART_COOLDOWN:
        print("restart cooldown")
        return

    print("restarting app")

    subprocess.run(["pkill", "-f", "app.py"])

    time.sleep(3)

    subprocess.Popen(
        START_CMD,
        shell=True,
    )

    last_restart = now


while True:

    if in_maintenance():
        print("maintenance mode")
        time.sleep(CHECK_INTERVAL)
        continue

    if healthy():
        fail_count = 0
    else:
        fail_count += 1
        print(f"health failed {fail_count}")

    if fail_count >= FAIL_THRESHOLD:
        restart()
        fail_count = 0

    time.sleep(CHECK_INTERVAL)