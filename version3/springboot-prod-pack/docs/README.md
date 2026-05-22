# Spring Boot Production Pack

This pack complements watchdogd for Spring Boot services on EC2 or legacy Linux hosts.

## Included goals

1. `application-prod.yml`
2. `logback-spring.xml`
3. JVM tuning baseline
4. EC2 deploy script
5. Blue-green deployment notes
6. Zero-downtime release pattern
7. Graceful draining
15. OOM automatic archive
16. Restart storm detection: handled by watchdogd `MAX_RESTART_PER_HOUR` / `fatal.flag`
17. Deployment rollback
18. Startup probe best practice

## Recommended release layout

```text
/opt/apps/myapp/
  app/
  bin/
  conf/
  current -> releases/<version>
  releases/<version>/app.jar
  logs/
  run/
  dumps/
  archive/
```

## Startup probe best practice

For Spring Boot, startup should be separate from liveness/readiness:

- startup: port open + `/actuator/health/liveness` becomes UP within max startup window
- liveness: JVM/application event loop is alive; do not include DB/Redis/MQ
- readiness: dependencies needed to receive traffic; may include DB/Redis/MQ

In EC2/watchdogd, emulate startup probe by setting a higher initial grace period in watchdogd or by keeping watchdog disabled until deploy smoke test passes.

## Zero-downtime guidance

Best EC2 option is load balancer based:

1. Register blue and green instances/ports separately.
2. Deploy to inactive color.
3. Wait for startup probe/liveness.
4. Wait for readiness.
5. Shift traffic.
6. Drain old color.
7. Stop old color.

Single-instance zero downtime is only possible if you run two local ports and switch a local proxy such as nginx/HAProxy. Without a proxy or load balancer, true zero downtime is not possible.

## Graceful draining

Implement readiness so it returns OUT_OF_SERVICE during drain. For example, make a HealthIndicator check `/opt/apps/myapp/run/drain.flag`. Before stopping or switching traffic:

```bash
/opt/apps/myapp/bin/drain.sh
systemctl stop myapp
```

## Rollback

```bash
/opt/apps/myapp/bin/rollback.sh
# or target an explicit version
/opt/apps/myapp/bin/rollback.sh 20260522-001
```
