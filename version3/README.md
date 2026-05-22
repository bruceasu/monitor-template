如果是 Spring Boot，那你其实已经比“老程序”有了非常大的优势。

因为 Spring Boot 天然适合：

* 健康检查
* graceful shutdown
* metrics
* tracing
* readiness/liveness
* 配置外置
* 容器化

所以我会建议你：

# 不要再以“进程守护”为核心

而是升级为：

```text
应用可观测性 + 生命周期管理
```

这是关键思想变化。

---

# 我对 Spring Boot 的推荐架构（生产）

我建议：

```text
systemd
  ↓
Spring Boot
  ↓
Actuator
  ↓
Micrometer
  ↓
Prometheus/CloudWatch
```

watchdog：

```text
只做最后兜底
```

而不是主逻辑。

---

# 一、Spring Boot 推荐能力矩阵

我建议你至少做到：

| 能力                   | 必须  |
| -------------------- | --- |
| Actuator             | YES |
| graceful shutdown    | YES |
| readiness/liveness   | YES |
| metrics              | YES |
| structured logging   | YES |
| thread dump endpoint | YES |
| heap dump            | 可选  |
| startup probe        | 推荐  |
| DB health            | YES |
| Redis health         | 推荐  |
| MQ health            | 推荐  |

---

# 二、最重要：Actuator

# pom.xml

```xml
<dependency>
    <groupId>org.springframework.boot</groupId>
    <artifactId>spring-boot-starter-actuator</artifactId>
</dependency>
```

---

# 三、真正推荐的 application.yml

这是重点。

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
        include: health,info,metrics,prometheus,threaddump

  endpoint:
    health:
      probes:
        enabled: true
      show-details: always

  health:
    livenessstate:
      enabled: true
    readinessstate:
      enabled: true

  metrics:
    tags:
      application: myapp
```

---

# 四、你真正应该使用的 health endpoint

Spring Boot 3 已经非常成熟。

推荐：

| Endpoint                     | 用途      |
| ---------------------------- | ------- |
| `/actuator/health`           | 综合健康    |
| `/actuator/health/liveness`  | 是否活着    |
| `/actuator/health/readiness` | 是否可接流量  |
| `/actuator/prometheus`       | metrics |

---

# 五、EC2 下的最佳实践

# 不推荐：

```text
watchdog -> kill -9
```

# 推荐：

```text
watchdog -> actuator health
          -> systemctl restart
```

---

# 六、真正推荐的 systemd 配置（Spring Boot 专版）

```ini
[Unit]
Description=My Spring Boot App
After=network.target

[Service]

Type=simple

User=ec2-user

WorkingDirectory=/opt/myapp

ExecStart=/usr/bin/java \
  -Xms512m \
  -Xmx1024m \
  -XX:+HeapDumpOnOutOfMemoryError \
  -XX:HeapDumpPath=/opt/myapp/dumps \
  -jar app.jar

SuccessExitStatus=143

Restart=always
RestartSec=10

TimeoutStopSec=40

KillSignal=SIGTERM

StandardOutput=journal
StandardError=journal

LimitNOFILE=65535

Environment=SPRING_PROFILES_ACTIVE=prod

[Install]
WantedBy=multi-user.target
```

---

# 七、为什么 SuccessExitStatus=143 很重要

因为：

```text
SIGTERM = 143
```

Spring Boot graceful shutdown 时：

```text
退出码 143
```

如果不加：

```ini
SuccessExitStatus=143
```

systemd 可能误判：

```text
服务异常退出
```

然后疯狂 restart。

这是很多人踩坑点。

---

# 八、最重要：graceful shutdown

Spring Boot 最大优势之一。

# 开启：

```yaml
server:
  shutdown: graceful
```

然后：

```text
SIGTERM
  ↓
停止接新请求
  ↓
等待请求完成
  ↓
关闭线程池
  ↓
关闭 datasource
  ↓
退出
```

这对：

* ECS
* Kubernetes
* blue-green

极其重要。

---

# 九、我真正推荐的 health 设计

# 错误设计

很多人：

```text
DB 一抖动
health DOWN
pod restart
```

结果：

```text
雪崩
```

---

# 正确设计

## liveness

只判断：

```text
JVM 是否死锁
主线程是否挂
```

不要依赖：

* DB
* Redis
* MQ

否则：

```text
依赖挂 → 无限重启
```

---

# readiness

才检查：

* DB
* Redis
* downstream API

因为：

```text
不可接流量 != 需要重启
```

这是非常关键的生产思想。

---

# 十、watchdog 对 Spring Boot 的正确用法

# 推荐：

只监控：

```text
/actuator/health/liveness
```

不要监控：

```text
/health
```

否则：

```text
DB 抖一下
→ restart
→ 雪崩
```

---

# 十一、真正推荐的 JVM 参数

## 基础推荐

```bash
-XX:+UseG1GC
-XX:MaxGCPauseMillis=200

-XX:+HeapDumpOnOutOfMemoryError
-XX:HeapDumpPath=/opt/myapp/dumps

-XX:+ExitOnOutOfMemoryError
```

---

# 十二、为什么 ExitOnOutOfMemoryError 很重要

默认：

```text
OOM 后 JVM 可能半死不活
```

线程池可能：

* 卡死
* 拒绝请求
* 不退出

所以：

```bash
-XX:+ExitOnOutOfMemoryError
```

让 JVM：

```text
OOM -> 直接退出
```

systemd 自动拉起。

这是生产必须项。

---

# 十三、真正推荐的日志方案

# 不推荐

```text
logback 写复杂 rolling file
```

# 推荐

Spring Boot：

```text
stdout/stderr
```

systemd：

```text
journalctl
```

EC2：

```text
CloudWatch Agent
```

这样未来迁移：

* Docker
* ECS
* K8s

完全兼容。

---

# 十四、Spring Boot 监控体系（推荐）

# 最小版

```text
Actuator
+
CloudWatch
```

---

# 推荐版

```text
Micrometer
+
Prometheus
+
Grafana
```

---

# 十五、真正应该监控什么

比 restart 更重要。

---

# JVM

监控：

```text
heap
gc pause
thread count
cpu
```

---

# Tomcat

监控：

```text
busy threads
request latency
error rate
```

---

# 业务

监控：

```text
订单积压
消费延迟
失败率
```

---

# 十六、一个非常重要的建议

# 不要把“自动重启”当核心稳定性方案

真正成熟体系：

```text
发现问题
→ 降级
→ 熔断
→ 限流
→ 隔离
→ 最后才 restart
```

restart：

```text
只是最后兜底
```

---

# 十七、我对 Spring Boot 的最终建议

# 当前 EC2 阶段

推荐：

```text
systemd
+
Spring Boot Actuator
+
graceful shutdown
+
watchdog(liveness only)
+
CloudWatch
```

---

# 将来 Docker/ECS

你几乎不用改：

| 现在               | 未来                  |
| ---------------- | ------------------- |
| systemd restart  | ECS restart         |
| watchdog         | health check        |
| journalctl       | CloudWatch logs     |
| maintenance file | drain/readiness off |

---

# 十八、我最推荐你立即做的事

优先级：

# P0

```text
Actuator
graceful shutdown
ExitOnOutOfMemoryError
```

---

# P1

```text
liveness/readiness
```

---

# P2

```text
metrics
```

---

# P3

```text
Prometheus/Grafana
```

---

# 十九、如果你愿意

下一步我还能直接给你：

# 真正生产级 Spring Boot 运维模板

包括：

1. 完整 application-prod.yml
2. logback-spring.xml
3. JVM tuning
4. EC2 deploy script
5. blue-green 部署
6. 零停机发布
7. graceful draining
8. Redis/DB health 最佳实践
9. ECS migration 方案
10. Dockerfile
11. CloudWatch dashboard
12. Prometheus alert rules
13. Grafana dashboard
14. thread dump 自动采集
15. OOM 自动归档
16. restart storm 检测
17. deployment rollback
18. startup probe 最佳实践

这些组合起来，基本就是完整的 Spring Boot 生产体系。




有，而且：

```text id="0udclw"
JDK8 和 JDK25
```

差异其实很大。

尤其：

* GC
* container awareness
* unified logging
* metaspace
* CDS
* ZGC
* log handling

所以我非常建议：

# 不要一套 JVM opts 打天下

正确方式：

```text id="spjxq9"
Legacy JVM Profile（JDK8）
Modern JVM Profile（JDK17/21/25）
```

日志也一样：

```text id="p87zbq"
logrotate 可用
vs
无 logrotate
```

应该分策略。

这是成熟做法。

---

# 一、我建议的最终 runtime matrix

# Legacy Runtime

适用于：

```text id="t6d1n0"
JDK8
老 EC2
老 Spring Boot
无 container
无 logrotate
```

目标：

```text id="x91owg"
稳定
兼容
低风险
```

---

# Modern Runtime

适用于：

```text id="5g22n2"
JDK17/21/25
Spring Boot 3
container-ready
```

目标：

```text id="ggm2l0"
性能
可观测
容器兼容
```

---

# 二、JDK8 推荐 JVM 参数（Legacy）

# 推荐（生产稳妥版）

```bash id="5u9e9j"
-server

-Xms512m
-Xmx1024m

-XX:+UseG1GC
-XX:MaxGCPauseMillis=200

-XX:+HeapDumpOnOutOfMemoryError
-XX:HeapDumpPath=/opt/apps/myapp/dumps

-XX:+CrashOnOutOfMemoryError

-XX:+DisableExplicitGC

-Djava.security.egd=file:/dev/urandom
```

---

# 为什么推荐 G1GC（JDK8）

JDK8：

```text id="l5sfe6"
CMS 已经逐渐过时
```

G1 在：

* 8u191+
* 8u202+

后稳定性已经足够生产。

---

# 不推荐（JDK8）

## 不推荐 CMS

```bash id="krrprh"
-XX:+UseConcMarkSweepGC
```

因为：

* deprecated
* tuning 麻烦
* fragmentation 问题

---

# 不推荐各种神秘 tuning

例如：

```bash id="k6yk2s"
NewRatio
SurvivorRatio
CMSInitiatingOccupancyFraction
```

现实里：

```text id="fxod1t"
90% 团队调不好
```

---

# 三、JDK25 推荐 JVM 参数（Modern）

# 推荐（JDK21/25）

```bash id="22mw8f"
-Xms512m
-Xmx1024m

-XX:+UseZGC

-XX:+HeapDumpOnOutOfMemoryError
-XX:HeapDumpPath=/opt/apps/myapp/dumps

-XX:+ExitOnOutOfMemoryError

-XX:+DisableExplicitGC
```

---

# 为什么推荐 ZGC

JDK21/25：

```text id="rhy3qq"
ZGC 已经成熟
```

优点：

* pause 极低
* 不需要复杂 tuning
* latency 稳定

特别适合：

* Spring Boot
* API 服务

---

# 四、JDK8 vs JDK25 的核心差异

| 项               | JDK8       | JDK25     |
| --------------- | ---------- | --------- |
| 推荐 GC           | G1         | ZGC       |
| OOM 参数          | CrashOnOOM | ExitOnOOM |
| unified logging | NO         | YES       |
| container aware | 弱          | 强         |
| metaspace       | 初代         | 成熟        |
| CDS             | 弱          | 强         |
| virtual thread  | NO         | YES       |

---

# 五、日志策略（非常关键）

你这里：

```text id="6hjjlz"
logrotate 有的有
有的没有
```

所以：

# 不能强依赖 logrotate

---

# 六、我真正推荐的日志策略

# Legacy Runtime

## 不依赖 logrotate

推荐：

```text id="jlwm5w"
启动生成新日志
```

例如：

```text id="n65z7w"
app-20260522-120001.log
```

watchdog：

```text id="afdgiv"
自动清理旧日志
```

---

# 为什么这样最稳

因为：

* 所有 Linux 都能用
* 不依赖 daemon
* 不依赖 signal reopen
* 不依赖 logback rolling

---

# 七、Legacy Logging 推荐

# start.sh

```bash id="ef9bjs"
DATE=$(date +%Y%m%d-%H%M%S)

LOG_FILE=/opt/apps/myapp/logs/app-$DATE.log

exec java ... >> $LOG_FILE 2>&1
```

---

# watchdogd

负责：

```text id="c3h5sk"
删除 N 天前日志
```

---

# 八、Modern Runtime Logging

# 推荐：

```text id="02txh2"
stdout/stderr
```

如果：

* ECS
* Docker
* K8s

---

# EC2 仍可：

```text id="w3gf7f"
stdout -> file redirect
```

---

# 九、如果有 logrotate

# Modern Runtime 推荐

可以：

```text id="kjlwmu"
单文件 current.log
```

---

# logrotate

```conf id="1mv4a8"
/opt/apps/myapp/logs/current.log {
    daily
    rotate 14
    compress
    copytruncate
    missingok
    notifempty
}
```

---

# 为什么用 copytruncate

因为：

```text id="krk4do"
Spring Boot 不 reopen file descriptor
```

---

# 十、不推荐 logback rolling

很多人以为：

```text id="5pf4e4"
logback rolling 很高级
```

现实：

# 问题很多

* fd reopen
* container 不兼容
* async appender 问题
* OOM 时丢日志
* rotation bug
* multi-process 问题

---

# 十一、我真正推荐的 logging matrix

# Legacy

```text id="x77bj5"
startup timestamp log
+
watchdog cleanup
```

---

# Modern（EC2）

```text id="rq2hyx"
stdout
+
optional logrotate
```

---

# Modern（Container）

```text id="8x0wqy"
stdout only
```

---

# 十二、OOM dump 策略（很重要）

JDK8：

```bash id="6j57gk"
-XX:+HeapDumpOnOutOfMemoryError
-XX:HeapDumpPath=/opt/apps/myapp/dumps
```

---

# JDK25

同样：

```bash id="3gqk1g"
-XX:+HeapDumpOnOutOfMemoryError
```

---

# 但：

# dump cleanup 必须统一

否则：

```text id="x83g4c"
磁盘一定爆
```

---

# 推荐：

```text id="4mhjdu"
最多保留3个 dump
```

watchdogd 自动处理。

---

# 十三、真正推荐的 startup probe

# Legacy Runtime

只检查：

```text id="sjpqhj"
process alive
```

---

# Modern Runtime

推荐：

```text id="z31c5o"
/actuator/health/readiness
```

---

# 但：

# startup probe

不要太 aggressive。

---

# 推荐：

```text id="j3mjlwm"
startup grace = 120s
```

因为：

* JIT warmup
* Flyway
* Redis reconnect
* cache preload

都可能慢。

---

# 十四、真正推荐的 Spring Boot health

# liveness

只检查：

```text id="mt4l0w"
JVM 活着
```

---

# readiness

检查：

* DB
* Redis
* MQ

---

# startup

检查：

```text id="jv9v7d"
应用初始化完成
```

---

# 十五、真正推荐的 deployment 策略

# Legacy

```text id="gmy2eq"
stop
replace
start
```

简单可靠。

---

# Modern

推荐：

```text id="zhjlwm"
blue-green
```

---

# 十六、真正推荐的 blue-green

# 不要复杂 LB

EC2：

推荐：

```text id="7qjlwm"
nginx upstream switch
```

即可。

---

# 结构

```text id="jjlwmu"
8081 blue
8082 green
```

---

# switch

```nginx id="jlwm47"
proxy_pass http://green;
```

reload nginx。

---

# 十七、真正推荐的 graceful draining

# Spring Boot

```yaml id="jlwm1t"
server.shutdown=graceful
```

---

# nginx

先：

```text id="jlwmib"
remove upstream
```

等待：

```text id="jlwmq5"
30~60 秒
```

再 stop。

---

# 十八、真正推荐的 rollback

# 不要：

```text id="jlwm1z"
覆盖部署
```

---

# 推荐：

```text id="jlwm0n"
/releases/
```

例如：

```text id="jlwmva"
/releases/20260522-001
/releases/20260522-002
```

---

# current symlink

```text id="jlwm9p"
/current -> releases/20260522-002
```

---

# rollback

只需：

```bash id="jlwmxb"
ln -sfn old-release current
systemctl restart
```

---

# 十九、最终推荐 matrix（最重要）

# Legacy Runtime（JDK8）

| 项        | 推荐               |
| -------- | ---------------- |
| GC       | G1               |
| logs     | timestamp file   |
| rotate   | watchdog cleanup |
| health   | process/port     |
| deploy   | stop/start       |
| rollback | symlink          |
| OOM      | CrashOnOOM       |

---

# Modern Runtime（JDK21/25）

| 项        | 推荐                 |
| -------- | ------------------ |
| GC       | ZGC                |
| logs     | stdout             |
| rotate   | optional logrotate |
| health   | actuator           |
| deploy   | blue-green         |
| rollback | symlink            |
| OOM      | ExitOnOOM          |

---

# 二十、最重要的一句话

不要追求：

```text id="jlwmg0"
“一套配置统一所有 JVM”
```

真正成熟做法：

# Legacy Runtime

稳定优先。

---

# Modern Runtime

可观测优先。

---

# watchdogd

统一控制面。
