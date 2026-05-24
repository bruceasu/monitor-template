可以，而且我更建议你用 **Go watchdog**。

优点：

```text
无 Python 版本问题
无 pip 依赖
可编译成单个 Linux amd64 二进制
适合老服务器
部署简单
```

下面是可落地版本。

---

# 1. 配置文件

`/opt/apps/myapp/conf/watchdog.conf`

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

Spring Boot 新系统：

```bash
MODE=modern
HTTP_ENABLED=true
HTTP_URL=http://127.0.0.1:8080/actuator/health/liveness
```

老系统：

```bash
MODE=legacy
HTTP_ENABLED=false
```

---

# 2. Go watchdog：`watchdog.go`

```go
package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const confFile = "/opt/apps/myapp/conf/watchdog.conf"

type Config map[string]string

type Watchdog struct {
	failures     int
	restartTime []time.Time
}

func loadConfig(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	conf := Config{}
	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}

		conf[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
	}

	return conf, scanner.Err()
}

func get(conf Config, key string, def string) string {
	if v, ok := conf[key]; ok && v != "" {
		return v
	}
	return def
}

func getInt(conf Config, key string, def int) int {
	v := get(conf, key, "")
	if v == "" {
		return def
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return i
}

func getBool(conf Config, key string, def bool) bool {
	v := strings.ToLower(get(conf, key, ""))
	if v == "" {
		return def
	}
	return v == "true" || v == "1" || v == "yes" || v == "on"
}

func logLine(appHome string, msg string) {
	logDir := filepath.Join(appHome, "logs")
	_ = os.MkdirAll(logDir, 0755)

	logFile := filepath.Join(logDir, "watchdog.log")
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	defer f.Close()

	line := fmt.Sprintf("%s %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)
	_, _ = f.WriteString(line)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func checkProcess(keyword string) bool {
	if keyword == "" {
		return false
	}

	cmd := exec.Command("pgrep", "-f", keyword)
	err := cmd.Run()
	return err == nil
}

func checkPort(host string, port string, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func checkHTTP(url string, timeout time.Duration) bool {
	client := http.Client{
		Timeout: timeout,
	}

	resp, err := client.Get(url)
	if err != nil {
		return false
	}
	defer resp.Body.Close()

	_, _ = io.Copy(io.Discard, resp.Body)

	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func cleanupLogs(appHome string, keepDays int) {
	logDir := filepath.Join(appHome, "logs")
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return
	}

	cutoff := time.Now().Add(-time.Duration(keepDays) * 24 * time.Hour)

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		name := entry.Name()

		if name == "watchdog.log" || name == "current.log" {
			continue
		}

		if !strings.HasSuffix(name, ".log") {
			continue
		}

		path := filepath.Join(logDir, name)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}

		if info.ModTime().Before(cutoff) {
			_ = os.Remove(path)
		}
	}
}

func cleanupDumps(appHome string, keepCount int) {
	dumpDir := filepath.Join(appHome, "dumps")

	files, err := filepath.Glob(filepath.Join(dumpDir, "*.hprof"))
	if err != nil {
		return
	}

	type dumpFile struct {
		path string
		mod  time.Time
	}

	var dumps []dumpFile

	for _, p := range files {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		dumps = append(dumps, dumpFile{path: p, mod: info.ModTime()})
	}

	for i := 0; i < len(dumps); i++ {
		for j := i + 1; j < len(dumps); j++ {
			if dumps[j].mod.After(dumps[i].mod) {
				dumps[i], dumps[j] = dumps[j], dumps[i]
			}
		}
	}

	if len(dumps) <= keepCount {
		return
	}

	for _, d := range dumps[keepCount:] {
		_ = os.Remove(d.path)
	}
}

func (w *Watchdog) checkHealth(conf Config) bool {
	mode := get(conf, "MODE", "legacy")

	processKeyword := get(conf, "PROCESS_KEYWORD", "")
	if !checkProcess(processKeyword) {
		return false
	}

	if getBool(conf, "PORT_ENABLED", false) {
		host := get(conf, "PORT_HOST", "127.0.0.1")
		port := get(conf, "PORT", "8080")

		if !checkPort(host, port, 3*time.Second) {
			return false
		}
	}

	if mode == "modern" && getBool(conf, "HTTP_ENABLED", false) {
		url := get(conf, "HTTP_URL", "")
		if url == "" {
			return false
		}

		if !checkHTTP(url, 3*time.Second) {
			return false
		}
	}

	return true
}

func (w *Watchdog) restartAllowed(conf Config) bool {
	appHome := get(conf, "APP_HOME", "/opt/apps/myapp")
	maxPerHour := getInt(conf, "MAX_RESTART_PER_HOUR", 5)
	cooldown := getInt(conf, "RESTART_COOLDOWN", 60)

	now := time.Now()
	cutoff := now.Add(-1 * time.Hour)

	var recent []time.Time
	for _, t := range w.restartTime {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	w.restartTime = recent

	if len(w.restartTime) >= maxPerHour {
		fatalFile := filepath.Join(appHome, "run", "fatal.flag")
		_ = os.WriteFile(fatalFile, []byte("restart storm detected\n"), 0644)
		logLine(appHome, "fatal: restart storm detected")
		return false
	}

	if len(w.restartTime) > 0 {
		last := w.restartTime[len(w.restartTime)-1]
		if now.Before(last.Add(time.Duration(cooldown) * time.Second)) {
			logLine(appHome, "restart skipped due to cooldown")
			return false
		}
	}

	return true
}

func (w *Watchdog) restart(conf Config) {
	appName := get(conf, "APP_NAME", "myapp")
	appHome := get(conf, "APP_HOME", "/opt/apps/myapp")

	if !w.restartAllowed(conf) {
		return
	}

	logLine(appHome, "restarting service: "+appName)

	cmd := exec.Command("systemctl", "restart", appName)
	err := cmd.Run()

	w.restartTime = append(w.restartTime, time.Now())

	if err != nil {
		logLine(appHome, "restart failed: "+err.Error())
	} else {
		logLine(appHome, "restart success")
	}
}

func (w *Watchdog) runOnce(conf Config) {
	appHome := get(conf, "APP_HOME", "/opt/apps/myapp")

	maintenanceFile := filepath.Join(appHome, "run", "maintenance.flag")
	fatalFile := filepath.Join(appHome, "run", "fatal.flag")

	if fileExists(maintenanceFile) {
		logLine(appHome, "maintenance mode, skip")
		return
	}

	if fileExists(fatalFile) {
		logLine(appHome, "fatal mode, skip")
		return
	}

	healthy := w.checkHealth(conf)

	if healthy {
		if w.failures > 0 {
			logLine(appHome, "service recovered")
		}
		w.failures = 0
		return
	}

	w.failures++
	logLine(appHome, fmt.Sprintf("health failed count=%d", w.failures))

	threshold := getInt(conf, "FAILURE_THRESHOLD", 3)

	if w.failures >= threshold {
		w.restart(conf)
		w.failures = 0
	}
}

func (w *Watchdog) runForever() {
	for {
		conf, err := loadConfig(confFile)
		if err != nil {
			fmt.Println("load config failed:", err)
			time.Sleep(15 * time.Second)
			continue
		}

		appHome := get(conf, "APP_HOME", "/opt/apps/myapp")

		w.runOnce(conf)

		cleanupLogs(appHome, getInt(conf, "LOG_KEEP_DAYS", 7))
		cleanupDumps(appHome, getInt(conf, "DUMP_KEEP_COUNT", 3))

		interval := getInt(conf, "CHECK_INTERVAL", 15)
		time.Sleep(time.Duration(interval) * time.Second)
	}
}

func main() {
	w := &Watchdog{}
	w.runForever()
}
```

---

# 3. 编译 Linux amd64

在有 Go 的机器上编译：

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o watchdog watchdog.go
```

检查：

```bash
file watchdog
```

应该类似：

```text
ELF 64-bit LSB executable, x86-64, statically linked
```

上传到服务器：

```bash
scp watchdog ec2-user@your-server:/tmp/watchdog
```

安装：

```bash
sudo mkdir -p /opt/apps/myapp/watchdog
sudo mv /tmp/watchdog /opt/apps/myapp/watchdog/watchdog
sudo chmod +x /opt/apps/myapp/watchdog/watchdog
```

---

# 4. watchdog systemd

`/etc/systemd/system/myapp-watchdog.service`

```ini
[Unit]
Description=MyApp Watchdog
After=network.target myapp.service

[Service]
Type=simple
User=root
WorkingDirectory=/opt/apps/myapp/watchdog

ExecStart=/opt/apps/myapp/watchdog/watchdog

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

# 5. 维护模式

进入维护：

```bash
touch /opt/apps/myapp/run/maintenance.flag
systemctl stop myapp
```

退出维护：

```bash
rm -f /opt/apps/myapp/run/maintenance.flag
rm -f /opt/apps/myapp/run/fatal.flag
systemctl start myapp
```

---

# 6. 查看日志

```bash
tail -f /opt/apps/myapp/logs/watchdog.log
```

---

# 7. 我建议的最终选择

老系统：

```bash
MODE=legacy
HTTP_ENABLED=false
PORT_ENABLED=true
```

新 Spring Boot 系统：

```bash
MODE=modern
HTTP_ENABLED=true
HTTP_URL=http://127.0.0.1:8080/actuator/health/liveness
```

这版 Go watchdog 可以替代之前的 Python watchdog。部署侧只需要放一个二进制文件。


不应该固定。

真正生产环境里：

```text id="6j2zz6"
一台 EC2 跑多个服务
```

非常常见。

所以正确设计应该是：

# watchdog 是“通用守护器”

而不是：

```text id="jjqjlwm"
“某个应用专用 watchdog”
```

这很关键。

---

# 正确设计

应该变成：

```text id="58chum"
watchdog <config-file>
```

例如：

```bash id="m8agmu"
/opt/watchdog/watchdog \
  /opt/apps/myapp/conf/watchdog.conf
```

这样：

* 一个二进制
* 多个配置
* 多个服务

即可。

---

# 一、推荐结构（真正生产）

# 统一 watchdog

```text id="jlwmqy"
/opt/watchdog/watchdog
```

---

# 每个应用自己的配置

```text id="tzfgzi"
/opt/apps/myapp/conf/watchdog.conf
/opt/apps/order/conf/watchdog.conf
/opt/apps/payment/conf/watchdog.conf
```

---

# systemd 各自实例化

```text id="9efh1j"
myapp-watchdog.service
order-watchdog.service
payment-watchdog.service
```

但：

```text id="bfrgwv"
都调用同一个 watchdog 二进制
```

---

# 二、修改 Go watchdog

# 原来：

```go id="is0z9s"
const confFile = "/opt/apps/myapp/conf/watchdog.conf"
```

---

# 改成：

```go id="y33j4x"
var confFile string
```

---

# main()

改成：

```go id="x0t70i"
func main() {

    if len(os.Args) < 2 {
        fmt.Println("usage: watchdog <config-file>")
        os.Exit(1)
    }

    confFile = os.Args[1]

    w := &Watchdog{}
    w.runForever()
}
```

---

# 三、启动方式

# myapp

```bash id="x64msf"
/opt/watchdog/watchdog \
  /opt/apps/myapp/conf/watchdog.conf
```

---

# payment

```bash id="8d7y5g"
/opt/watchdog/watchdog \
  /opt/apps/payment/conf/watchdog.conf
```

---

# 四、systemd 正确写法

# myapp-watchdog.service

```ini id="m8o5sl"
[Unit]
Description=MyApp Watchdog
After=network.target myapp.service

[Service]

Type=simple

ExecStart=/opt/watchdog/watchdog \
  /opt/apps/myapp/conf/watchdog.conf

Restart=always
RestartSec=15

[Install]
WantedBy=multi-user.target
```

---

# payment-watchdog.service

```ini id="7t3yc5"
[Unit]
Description=Payment Watchdog
After=network.target payment.service

[Service]

Type=simple

ExecStart=/opt/watchdog/watchdog \
  /opt/apps/payment/conf/watchdog.conf

Restart=always
RestartSec=15

[Install]
WantedBy=multi-user.target
```

---

# 五、这样设计的优势

# 一个 watchdog 二进制

```text id="n6f2rf"
统一升级
统一逻辑
统一 bugfix
```

---

# 每个服务独立配置

```text id="txq82u"
互不影响
```

---

# 六、真正推荐：再进一步

实际上：

# 最成熟做法

应该支持：

```bash id="0r1ffv"
watchdog --config xxx
```

而不是位置参数。

---

# 推荐：

```go id="svz6wv"
import "flag"

func main() {

    config := flag.String(
        "config",
        "",
        "config file",
    )

    flag.Parse()

    if *config == "" {
        fmt.Println("missing --config")
        os.Exit(1)
    }

    confFile = *config

    w := &Watchdog{}
    w.runForever()
}
```

---

# 启动：

```bash id="vv2wnk"
/opt/watchdog/watchdog \
  --config /opt/apps/myapp/conf/watchdog.conf
```

更标准。

---

# 七、进一步优化（很推荐）

# 不要每个 app 一个 watchdog.service

可以：

# 一个 watchdog 管多个服务

例如：

```text id="g5k19g"
/opt/watchdog/conf.d/
  myapp.conf
  payment.conf
  order.conf
```

watchdog：

```text id="wtjlwm"
自动扫描 conf.d
```

---

# 八、推荐模式选择

# 小规模（1~5服务）

推荐：

```text id="lzpbj7"
一个服务一个 watchdog instance
```

优点：

* 简单
* 易 debug
* systemd 清晰

这是我更推荐的。

---

# 大规模（20+ 服务）

推荐：

```text id="q3t2m0"
watchdog daemon
  ↓
加载 conf.d/*
```

否则：

```text id="72hhoj"
systemd service 太多
```

---

# 九、真正生产推荐结构

# 推荐最终结构

```text id="wqqe0s"
/opt/watchdog/
  watchdog

/opt/apps/
  myapp/
    conf/watchdog.conf

  payment/
    conf/watchdog.conf

  order/
    conf/watchdog.conf
```

---

# 十、进一步优化（企业级）

# 支持：

```text id="59trhi"
watchdog.d/
```

配置热加载。

例如：

```text id="1eg2ce"
SIGHUP
```

重新加载配置。

---

# 十一、真正推荐的配置结构

我建议你最终用：

# INI 风格

而不是：

* YAML
* JSON

因为：

| 格式      | 问题      |
| ------- | ------- |
| YAML    | 老运维容易写错 |
| JSON    | 不适合手改   |
| INI/env | 最稳      |

---

# 十二、真正推荐的最终演进

# 第一阶段（推荐）

```text id="8sj8s2"
单 watchdog binary
+
每服务单独 config
+
每服务单独 systemd
```

这是：

```text id="1xywvd"
最稳
最容易维护
```

---

# 十三、未来再升级

后面再：

```text id="rshw6z"
conf.d
多服务管理
热加载
web ui
metrics
```

---

# 十四、最终建议（很重要）

不要一开始就：

```text id="y4h4rz"
“我要一个超级 daemon”
```

现实里：

# “简单 + 可 debug”

远比：

```text id="g42v0t"
“高级”
```

重要。

---

# 我最推荐你的最终版本

# 当前阶段：

```text id="q98xjc"
一个 watchdog binary
+
一个 app 一个 conf
+
一个 app 一个 watchdog.service
```

这是：

```text id="70wskx"
生产最稳方案
```

而且：

* EC2 适合
* 老系统适合
* Spring Boot 适合
* ECS 迁移容易
* Docker 迁移容易

复杂度也可控。
