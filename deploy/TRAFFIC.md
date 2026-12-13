# 流量后台

正式服务默认记录本实例的流量。本地验收后台仅统计验收实例。要打开正式服务的管理页面，可执行 `sudo systemctl edit gzu-charger` 并添加：

```ini
[Service]
Environment=CHARGER_ADMIN_PORT=18768
Environment=CHARGER_ADMIN_PASSWORD_FILE=/etc/gzu-charger/admin-password.txt
```

先在服务器运行以下命令设置至少 16 个字符的独立管理员密码。命令在终端隐藏输入，文件只允许 root 和服务组读取。

```bash
read -rs -p "Admin password: " pw; echo
sudo install -m 0640 -o root -g gzu-charger /dev/null /etc/gzu-charger/admin-password.txt
printf "%s" "$pw" | sudo tee /etc/gzu-charger/admin-password.txt >/dev/null
unset pw
```

账号为 admin。后台所有页面使用 HTTP Basic 验证，仅通过本机或 SSH 隧道访问。缺少密码文件时启用后台会导致服务启动报错。轮换密码后重启服务。

执行 `sudo systemctl restart gzu-charger`。管理端口仅监听回环地址。远程查看时，在自己电脑执行 `ssh -L 18768:127.0.0.1:18768 用户@服务器`，然后访问同一本机地址。不要通过公网反向代理暴露管理端口。

请求按小时和固定路由在内存聚合，每五秒批量写入现有 SQLite，保留近 30 天。异常退出可能丢失尚未写入的批次。首页 PV 包含重复打开，DAU 复用匿名访客按北京时间去重的结果。流量曲线从升级时开始。响应体字节数为应用层写出的字节，不含 HTTP 头或网络传输开销。

登录后选择“管理设备分组与平台 Cookie”。组名和设备编号之间用 | 分隔，同组编号用逗号分隔。Cookie 留空保留当前值，替换时仅存储 PHPSESSID。保存后只重新加载后台采集任务。查询和管理端口保持监听，未更换的会话保留平台已更新的 Cookie。运营覆盖文件 charger-settings.json 位于 SQLite 同目录，后续启动优先于原 YAML；应与数据库和配置一同受限备份。验收配置单独存放在用户配置目录 GZU-Charger/staging，使用模拟采集，不连接上游。

## 三组平台会话

Cookie 1、2、3 各自手动填写不同的有效 PHPSESSID，留空保留原值。服务不自动登录获取新凭据。YAML 沿用 cookie 和 backup_cookies 字段名，三个槽位均参与采集。每轮按设备分配任务，各会话并行、每个会话内部串行，并独立保存平台正常返回的会话更新。设备数少于会话数时逐轮轮换。确认登录失效时，其余会话接手该槽位尚未完成的设备；普通设备错误或限流不会触发当轮换会话重试。所有会话均失效才暂停。日志记录失效槽位编号，管理员可在后台手动替换后保存。

### 确认平台是否会更新会话

启用真实采集后，服务在已有后台定时任务的每次有效设备响应上检查 PHPSESSID，不增加查询频率。打开运营后台的“平台会话轮换观测”，对照正常样本、包含 Set-Cookie: PHPSESSID 的响应数、已确认换新数及北京时间。换新要求收到的值与查询前使用的值不同，且适用于同一设备查询地址；重发原值和仅适用于别的路径都不会算换新。故障、无效数据和登录失效响应不计入正常样本。SQLite 按槽位累计并保留首次、最近检查及最近换新时间，手动替换凭据不会计为平台换新，也不会清空槽位历史。观测表与日志不保存凭据值。验收实例不请求安充，因此不能从其数据判断平台行为。
