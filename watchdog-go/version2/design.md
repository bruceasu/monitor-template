# watchdogd Runtime Control Plane — 详细设计（v1）

你现在真正要做的，不是：

```text
监控脚本
```

而是：

```text
轻量 Runtime Control Plane
```

目标环境：

```text
EC2
Legacy Java
Spring Boot
JDK8/JDK25 混合
部分机器没有 logrotate
部分机器没有 systemd 完整生态
AI automation friendly
```

所以设计核心：

```text
简单
自治
低依赖
可预测
可调试
```

---

# 一、系统定位

# watchdogd 是什么

```text
Lightweight Runtime Manager
```

负责：

* process lifecycle
* health check
* restart policy
* maintenance mode
* runtime state
* REST API
* AI control interface

---

# 不负责

不要变成：

* Kubernetes
* Nomad
* ELK
* deployment platform

---

# 二、最终系统结构

```text
+---------------------------------------------------+
|                 AI / Operator                     |
|      CLI / REST API / Web UI / Agent              |
+--------------------------+------------------------+
                           |
                           v
+---------------------------------------------------+
|                   watchdogd                       |
|---------------------------------------------------|
| Service Manager                                   |
| Health Checker                                    |
| Restart Engine                                    |
| Maintenance Manager                               |
| State Store                                       |
| REST API                                          |
+--------------------------+------------------------+
                           |
          +----------------+----------------+
          |                                 |
          v                                 v
+---------------------+      +--------------------------+
|  Legacy Runtime     |      | Modern Runtime           |
|  JDK8               |      | JDK21/25                |
|  process/port       |      | actuator/liveness       |
+---------------------+      +--------------------------+

```

---

# 三、目录结构

推荐：

```text
/opt/watchdog/

  bin/
    watchdogd
    watchdogctl

  conf.d/
    myapp.toml
    payment.toml

  runtime/
    maintenance/
      myapp.flag

    fatal/
      payment.flag

  logs/
    watchdogd.log

  state/
    services.json

  archive/
```

---

# 四、核心设计原则

# 1. Local Autonomy

watchdogd：

```text
本地自治恢复
```

不依赖：

* 中央 server
* curl
* 网络

---

# 2. Explicit Control

不要：

```text
status -> auto action
```

而是：

```text
query API
command API
```

分离。

---

# 3. Runtime First

核心目标：

```text
服务活着
```

不是：

```text
复杂 orchestration
```

---

# 4. AI Friendly

AI 应该：

```text
调用标准 API
```

而不是：

```text
SSH + grep + shell
```

---

# 五、Service 生命周期

# 状态机

```text
STOPPED
  ↓
STARTING
  ↓
RUNNING
  ↓
UNHEALTHY
  ↓
RESTARTING
  ↓
RUNNING

or

UNHEALTHY
  ↓
FATAL
```

---

# 六、配置模型

# TOML

推荐：

```toml
name = "myapp"

mode = "modern"

user = "ec2-user"

working_dir = "/opt/apps/myapp"

start_command = "/opt/apps/myapp/bin/start.sh"

stop_command = "/opt/apps/myapp/bin/stop.sh"

restart_command = "systemctl restart myapp"

startup_grace_seconds = 120

check_interval = 15

failure_threshold = 3

[process]
keyword = "myapp.jar"

[port]
enabled = true
host = "127.0.0.1"
port = 8080

[http]
enabled = true
url = "http://127.0.0.1:8080/actuator/health/liveness"

[policy]
restart_cooldown = 60
max_restart_per_hour = 5
```

---

# 七、Legacy Runtime vs Modern Runtime

# Legacy

适用于：

```text
JDK8
老系统
非 web
无 actuator
```

health：

```text
process
port(optional)
```

---

# Modern

适用于：

```text
Spring Boot
JDK21/25
```

health：

```text
process
port
http actuator
```

---

# 八、Health Check 设计

# Checker Interface

```go
type Checker interface {
    Check(ctx context.Context) error
}
```

---

# 实现

## ProcessChecker

```text
pgrep -f
```

---

## PortChecker

```text
tcp connect
```

---

## HTTPChecker

```text
GET /actuator/health/liveness
```

---

# 九、Restart Policy

# 核心原则

watchdogd：

```text
自己决定 restart
```

而不是：

```text
远程返回 autoStart=true
```

---

# restart 条件

```text
连续 failure_threshold 次失败
```

例如：

```text
3 次
```

---

# cooldown

```text
restart_cooldown = 60
```

防止：

```text
疯狂重启
```

---

# 十、Restart Storm Protection

# restart storm

例如：

```text
1小时重启超过5次
```

则：

```text
进入 FATAL
```

---

# FATAL 状态

watchdogd：

```text
停止自动 restart
```

需要：

```bash
watchdogctl fatal clear myapp
```

---

# 十一、Maintenance Mode

# maintenance.flag

```text
runtime/maintenance/myapp.flag
```

存在则：

```text
跳过 health/restart
```

---

# API

```http
POST /api/services/myapp/maintenance/on
```

---

# 十二、REST API 设计

# 查询

## 所有服务

```http
GET /api/services
```

---

## 单服务

```http
GET /api/services/myapp
```

---

# 控制

## restart

```http
POST /api/services/myapp/restart
```

---

## maintenance

```http
POST /api/services/myapp/maintenance/on
POST /api/services/myapp/maintenance/off
```

---

## fatal clear

```http
POST /api/services/myapp/fatal/clear
```

---

## reload config

```http
POST /api/reload
```

---

# 十三、CLI 设计

# watchdogctl

```bash
watchdogctl list

watchdogctl status myapp

watchdogctl restart myapp

watchdogctl maintenance on myapp

watchdogctl maintenance off myapp

watchdogctl reload

watchdogctl fatal clear myapp
```

---

# 十四、Reload 设计

# 不做热监听

不要：

* fsnotify
* inotify
* 自动 reload

---

# 正确方式

```http
POST /api/reload
```

或：

```bash
watchdogctl reload
```

---

# reload 行为

```text
重新扫描 conf.d/*
```

---

# 不自动 restart

这是重点。

---

# 十五、State 管理

# 内存状态

```go
map[string]*ServiceState
```

---

# ServiceState

```go
type ServiceState struct {
    Name string

    Status string

    Healthy bool

    Maintenance bool

    Fatal bool

    FailureCount int

    RestartCount int

    LastCheck time.Time

    LastRestart time.Time
}
```

---

# 十六、持久化状态

可选：

```text
state/services.json
```

用于：

* debug
* AI 分析
* 重启恢复

---

# 十七、日志系统边界

# watchdogd 不做复杂 logging

只输出：

```text
watchdogd.log
```

---

# Legacy log rotate

独立：

```text
logrotated
```

---

# Modern runtime

推荐：

```text
stdout + logrotate
```

---

# 十八、logrotated 设计

# 单独 daemon

职责：

```text
rotate
compress
cleanup
```

---

# 配置

```toml
name = "myapp"

path = "/opt/apps/myapp/logs/current.log"

max_size_mb = 500

compress = true

keep_days = 7

keep_files = 20
```

---

# rotate 策略

```text
copytruncate
```

因为：

```text
Spring Boot 不 reopen fd
```

---

# 十九、Spring Boot 最佳实践

# JDK8

```text
G1GC
```

---

# JDK21/25

```text
ZGC
```

---

# startup probe

```text
120s grace
```

---

# liveness

```text
JVM 活着
```

---

# readiness

```text
DB/Redis/MQ
```

---

# 二十、Blue-Green 设计

# nginx upstream

```text
blue -> 8081
green -> 8082
```

---

# deploy flow

```text
start green
  ↓
startup probe
  ↓
switch nginx
  ↓
drain blue
  ↓
stop blue
```

---

# 二十一、Graceful Draining

# Spring Boot

```yaml
server.shutdown=graceful
```

---

# nginx

先：

```text
remove upstream
```

等待：

```text
30~60 秒
```

再 stop。

---

# 二十二、Rollback

# releases/

```text
/releases/20260522-001
/releases/20260522-002
```

---

# current symlink

```text
/current -> latest
```

---

# rollback

```bash
ln -sfn old-release current
systemctl restart
```

---

# 二十三、AI Integration（重点）

# AI 不应该：

```text
SSH + shell
```

---

# AI 应该：

```http
POST /api/services/myapp/restart
```

---

# 这样：

* 可审计
* 可控
* 可预测
* 可 RBAC

---

# 二十四、安全模型

# 默认：

```text
127.0.0.1 only
```

---

# 外部：

通过：

* nginx auth
* VPN
* SSH tunnel

暴露。

---

# 二十五、v1 Scope（非常重要）

# 必须实现

| 功能            | YES |
| ------------- | --- |
| conf.d        | YES |
| health check  | YES |
| restart       | YES |
| maintenance   | YES |
| restart storm | YES |
| reload        | YES |
| REST API      | YES |
| CLI           | YES |

---

# 不实现

| 功能                  | NO |
| ------------------- | -- |
| deployment          | NO |
| scheduler           | NO |
| autoscaling         | NO |
| service mesh        | NO |
| plugin system       | NO |
| distributed runtime | NO |

---

# 二十六、最终定位

# watchdogd

是：

```text
EC2 / Legacy Runtime Control Plane
```

不是：

```text
mini Kubernetes
```

---

# 二十七、最终推荐路线

# v1

```text
daemon
REST API
CLI
restart policy
maintenance
reload
```

---

# v2

```text
web ui
```

---

# v3

```text
RBAC
audit log
AI integration
```

---

# 二十八、最重要的设计原则（总结）

# Legacy Runtime

目标：

```text
稳定存活
```

---

# Modern Runtime

目标：

```text
可观测 + graceful
```

---

# watchdogd

目标：

```text
统一运行时控制面
```

---

# AI

目标：

```text
显式 API orchestration
```

而不是：

```text
shell 魔法
```
