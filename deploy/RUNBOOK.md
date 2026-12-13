# Linux 长期运行

适用于带 systemd 的 Linux x86-64 主机。解压到 /opt/gzu-charger，以独立系统用户运行，配置与数据库独立于发布包。

在解压目录执行以下命令，将 /原项目/config.yaml 换为当前配置路径。

```sh
getent passwd gzu-charger >/dev/null || sudo useradd --system --no-create-home --shell /usr/sbin/nologin gzu-charger
sudo install -d -m 0750 -o root -g gzu-charger /etc/gzu-charger
sudo install -m 0640 -o root -g gzu-charger /原项目/config.yaml /etc/gzu-charger/config.yaml
sudo install -m 0644 deploy/gzu-charger.service /etc/systemd/system/gzu-charger.service
sudo systemctl daemon-reload
```

停止原服务后再启用新服务，避免重复采集。已有 visits.sqlite 时先通过 SQLite .backup 做一致备份，创建 /var/lib/gzu-charger 并将备份安装为 visits.sqlite，目录与文件属主均为 gzu-charger。首次上线会自动建库。

```sh
sudo systemctl enable --now gzu-charger
systemctl status gzu-charger
journalctl -u gzu-charger -n 50
curl -i http://127.0.0.1:8767/healthz
```

首页响应只说明网页可用。/healthz 至少一台设备有效时返回 200，并列出未知数；没有新鲜数据返回 503。可用外部监控每分钟检查一次，连续三次失败通知管理员。首次启动等待首轮采集也可能返回 503。auth 为 expired 时在 /etc/gzu-charger/config.yaml 更新 Cookie，再执行 sudo systemctl restart gzu-charger。上游断网时后台继续按采集周期尝试。Linux 重启会自动启动，进程异常退出后间隔十秒重新拉起。

公网使用定位应配置 HTTPS 域名，可使用 Caddy 反向代理到 127.0.0.1:8767，并调整配置使应用仅监听回环。按来源限流应同时考虑校园网共用出口。日志用 journalctl -u gzu-charger -f 检查。定期备份 SQLite 和配置并检查磁盘；站点小时记录仅保留最近 168 小时。升级前保留旧可执行文件，回退时停服务、换回程序并重启。

查看日活：sudo -u gzu-charger env CHARGER_STATS_DB=/var/lib/gzu-charger/visits.sqlite /opt/gzu-charger/bin/charger-linux-amd64 --stats。

资料：[systemd.service](https://www.freedesktop.org/software/systemd/man/latest/systemd.service.html) · [SQLite 备份](https://sqlite.org/backup.html)。

## 采集限流和故障历史

上游返回 `429` 后，同一实例不再开始新请求，不切换 Cookie 绕过限流；已经发出的请求可结束。下一轮不会早于常规间隔和 `Retry-After` 两者中较晚的时间。没有有效等待值时，使用带抖动的退避，最高 15 分钟。`CHARGER_ROUND_TIMEOUT_SECONDS` 默认 30 秒，允许 1–3600；时间用完时保留已完成结果，尚未尝试的设备记为 `deferred`，不会增加失败次数。

设备状态变化保存在同一个 SQLite 数据库，最多保留 30 天内的 10,000 条事件。真实管理后台 `/events` 需要登录，最多返回最近 100 条。首笔有效观测建立基线；重复采样、未尝试的设备和旧批次不会重复生成事件。升级前按既有流程备份数据库和配置，旧版本可继续读取原表。

## 独立采集告警

将 `deploy/watch.py`、`gzu-watch.service`、`gzu-watch.timer` 放在另一台可访问站点的 Linux 主机上。探针优先检查 `/readyz`，旧服务没有此接口时才回退 `/healthz`。覆盖率低于阈值、没有有效数据以及站点不可达是不同故障。普通故障连续三次触发告警，会话明确失效可立即告警；连续两次健康才通知恢复。同一故障不会重复告警。

状态和待发送通知保存在 `/var/lib/gzu-watch/alarm.json`（路径由 `StateDirectory` 提供）。发送失败会在下次运行重试；已经发送但未写入确认时进程崩溃，可能收到重复通知。发布探针不会发出测试消息。离线验证命令：`cd deploy && python3 -B -m unittest test_watch`。

从解压目录执行：

```sh
sudo install -D -m 0644 deploy/watch.py /opt/gzu-watch/watch.py
sudo install -m 0644 deploy/gzu-watch.service deploy/gzu-watch.timer /etc/systemd/system/
sudo install -m 0600 /dev/null /etc/gzu-watch.env  # 仅首次创建
sudoedit /etc/gzu-watch.env
```

填写两行，将值换成实际健康检查地址和群机器人的完整地址。保管好 webhook，避免放入仓库、URL 日志或公开页面。

```ini
HEALTH_URL=https://你的充电站域名/readyz
WECOM_WEBHOOK=https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=你的机器人密钥
```

```sh
sudo systemctl daemon-reload
sudo systemctl enable --now gzu-watch.timer
systemctl list-timers gzu-watch.timer
journalctl -u gzu-watch.service -n 30
```

## Redis 状态缓存

正式服务和本地验收支持通过 CHARGER_REDIS_URL 启用 Redis。已有 Redis 可直接使用；没有 Redis 的 Linux 服务器可先用 Docker Compose 单独启动一个。下面命令在发布包目录执行，密码使用随机十六进制字符以便嵌入连接串。

```sh
umask 077
openssl rand -hex 32 | sed 's/^/REDIS_PASSWORD=/' > redis.env
docker compose --env-file redis.env -f deploy/redis-compose.yaml up -d
sed 's|^REDIS_PASSWORD=\(.*\)$|CHARGER_REDIS_URL=redis://:\1@127.0.0.1:6379/0|' redis.env | sudo tee /etc/gzu-charger/redis.env >/dev/null
sudo chmod 600 /etc/gzu-charger/redis.env
```

保管好 redis.env，首次生成后重复启动应复用原文件。将以下配置加入 `sudo systemctl edit gzu-charger`，再执行 `sudo systemctl restart gzu-charger`。连接远程 Redis 时可使用 rediss:// 加密连接。

```ini
[Service]
EnvironmentFile=/etc/gzu-charger/redis.env
```

连续执行两次 `curl -sD - -o /dev/null -H 'X-Local-Query: 1' http://127.0.0.1:8767/api/status`。在空缓存和同一状态版本下，`X-Status-Cache` 首次可能是 `miss`，随后应为 `local-hit`；`hit` 表示 Redis 命中，`memory` 表示从本机状态编码。禁用时移除环境变量并重启。Redis 故障后短暂回退，约五秒后随下一次请求重试。Redis 中只保存公开的状态响应；键按运行实例隔离，有效期不超过 30 秒及设备剩余新鲜时间。SQLite 继续保存持久化快照、日活与历史。本版本仍按单采集实例部署。
