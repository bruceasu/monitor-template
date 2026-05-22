# systemd 行为

如果：
```sh
touch /tmp/maintenance
```
那么：

restart 时会失败
不会继续启动

# 启动
```sh
sudo systemctl daemon-reload
sudo systemctl enable app
sudo systemctl start app
```

# 查看日志
journalctl -u app -f

# 查看状态
systemctl status app

# 维护模式

## 停止自动恢复

### 方式1：
```sh
touch /tmp/maintenance
systemctl stop app
```

### 方式2：
```sh
systemctl mask app
```

### 恢复：
```sh
systemctl unmask app
systemctl start app
```