# 贵大充电

贵州大学充电站点状态查询服务。线上部署和更新见[运行维护指南](deploy/RUNBOOK.md)，访问统计见[运营后台说明](deploy/TRAFFIC.md)。

## 项目结构

项目使用一个 Go Module，生成一个 `charger` 可执行文件。测试与实现放在同一个包的 `*_test.go` 文件中。

```text
cmd/charger/        程序入口，传递命令行参数并处理退出码
internal/
  app/              启动装配、优雅关闭、演示模式和统计命令
  config/           YAML、环境变量、分组及会话校验
  monitor/          上游采集、调度退避、内存快照与 Redis 响应缓存
  status/           设备、分组、快照、就绪状态和故障类型
  store/            SQLite 历史、最新批次、设备事件与访问统计
  api/              公开查询、健康检查、快捷指令与限流
  admin/            管理后台、认证、设置保存与热更新
  testutil/         跨包测试共用的离线数据与临时配置
web/                原版单页和后台资源，使用 go:embed 嵌入
deploy/             配置示例、运维脚本和预览发布
docs/               压测脚本、方法和历史测量结果
```

`app` 负责组装服务。`api` 通过只读接口 `Source` 获取快照，访问 `/api/status` 不触发采集或 SQLite 查询。`monitor` 发布快照后再交给 `store` 持久化。`admin` 通过回调应用已保存的设置，采集器不依赖 HTTP 路由。详见[数据流与配置更新](DESIGN.md)。

## 运行方式

管理员在 `config.yaml` 中填写成功 getInfo 请求的 Cookie，网页访问者不需要输入登录信息。

```yaml
cookie: "PHPSESSID=替换成当前有效值"
listen_addr: "127.0.0.1:8767"
refresh_min_seconds: 60
refresh_max_seconds: 120

groups:
  - name: "烟草学院"
    device_ids:
      - "1489017519"
  - name: "其他充电点"
    device_ids:
      - "1122416766"
```

同一设备可以出现在多个组中，后台对其只查询一次。支持最多20组、100个不同设备，分组名不能重复。第二台设备的具体位置尚未确认。

Mac双击 `start.command`；Linux执行 `sh start.sh`。已有对应二进制时无需Go环境。浏览器访问 http://127.0.0.1:8767/ 。脚本自动切换到项目目录。

直接运行：`./bin/charger --config /你的路径/config.yaml`。
Windows：双击 `start-windows.cmd` 启动真实采集，并开启仅本机可访问的管理后台（默认 http://127.0.0.1:8768/）。默认用户名和密码都是 `admin`，仅适用于本机启动模式。若设置了 `CHARGER_ADMIN_PASSWORD_FILE`，则继续使用文件中的密码。请勿将使用默认密码的后台端口转发出去。

后台保存后会显示首轮采集结果；“配置已写入”不等于平台接受了 Cookie。`--demo` 使用独立配置，后台默认端口 `18768`，不保存或验证真实的 Cookie。
手工编辑启动 YAML 后重启服务；在运营后台保存设备或 Cookie 会立即更新采集任务。

## 设备状态与探针

设备明确离线时返回 `failure_reason: equipment_offline`；查询失败时记录最后一次成功时间与连续失败次数，但不使用旧端口数据计算空闲。

`/livez` 只检查服务是否在响应；`/readyz` 按不重复的有效设备比例判断数据就绪，默认阈值 80%，可通过 `CHARGER_READY_MIN_PERCENT`（1–100）覆盖；`/healthz` 保留原规则（至少一台有效）。探针只读缓存，不触发上游请求。

`/api/status` 先查进程内版本化 JSON 缓存（`X-Status-Cache: local-hit`）；冷读合并填充。Redis（如启用）只在本机缓存未命中时使用，故障时回退本机；写入绝对到期时间需要 Redis 6.2+。缓存最多保留 30 秒，并会在最早的设备过期点失效。

基准复现：`go test -run "^$" -bench "^BenchmarkStatusResponse$" -benchmem -benchtime=300ms -count=3 ./internal/monitor`。查看[原始测量记录](docs/status-cache-benchmark.txt)；这是内部读路径基准，不是线上 HTTP 延迟。

HTTP 压测脚本、复现步骤与实测结果见[状态接口压测](docs/status-load-testing.md)。

## 查询与缓存严格分离

```text
服务启动 → 后台首次采集 → 批次结果写入内存缓存
                      ↓
             随机等待60–120秒 → 再采集

网页打开 / 点击刷新 / 页面轮询 → GET /api/status → 仅读缓存
```

- `/api/status` 无论缓存为空、过期或失败，都不会向充电平台发请求。
- 上游请求只发生在服务端采集任务中；每轮完成后重新随机选择等待时间。
- 采集过程不持有缓存读取锁。网络慢时网页仍可立即读取上轮缓存。
- 采集完毕后整批发布缓存。首次采集未完成时展示“等待后台首次采集”。
- 网页按钮和每30秒轮询只更新显示；关闭所有网页不影响后台任务。
- 组默认折叠，点击组名展开；展开状态保存在当前浏览器。
- 组汇总只统计新鲜且有效的设备。缺失、失败、过期设备显示未知，部分成功时显示“已知空闲”，不会误认为全组已满。
- 数据超过最大采集间隔的两倍未更新时标记缓存过期，仍允许展开查看明确标注的历史状态。

## 会话与运行边界

Cookie只在服务启动时从本机配置读取，运行期间保存在内存CookieJar。程序会接收服务器正常下发的新Cookie，不跟随携带会话的HTTP跳转；只查询手动配置的设备，不操作充电或支付。

`INVALID_TOKEN`、HTTP401或会话被删除会使后台停止请求，缓存接口提示管理员更新配置并重启。定时请求不是重新登录，不能保证会话无限续期。普通网络失败会在下一随机周期重试。

运行中的新Cookie不写回配置；重启以配置为准。配置包含敏感登录值，已加入.gitignore；发布包只包含空白模板。接口不返回Cookie、手机号、订单号或上游公告HTML。

默认只监听127.0.0.1。这是本机服务，公开Sites入口列表不自动连接它。退出服务、电脑关机或休眠会停止或暂停采集；本程序不配置开机自启。上游使用原平台的HTTP地址，保留其传输不加密的限制。

## 配置兼容

- 文件路径：命令行 `--config` > `CHARGER_CONFIG` > 工作目录的 `config.yaml`。
- 文件明确填写的字段覆盖旧环境变量；未提供字段才使用旧环境变量或默认值。`cookie: ""` 会明确清空环境变量中的旧值。
- `groups` 优先于旧 `device_ids`；不提供groups时旧列表显示为“我的充电点”。
- 仍兼容旧 `refresh_interval_seconds` 和 `CHARGER_REFRESH_INTERVAL_SECONDS` 的固定间隔。新 `refresh_min_seconds` / `refresh_max_seconds` 会覆盖旧间隔；默认值为60 / 120。
- 最小、最大间隔必须满足 30 ≤ 最小 ≤ 最大 ≤ 3600 秒。
- 旧环境变量 `CHARGER_COOKIE`、`CHARGER_DEVICE_IDS`、`CHARGER_ADDR` 仍受支持。推荐直接使用YAML。

## 构建和测试

构建使用正式站原版单页 `web/index.html`，无需 Node.js。参见 [GitHub Actions 自动编译和预览发布](deploy/preview/README.md)。

源码构建需要 Go 1.25 或更新。Web 层使用 Echo v5 注册路由和中间件，上游采集使用 net/http 客户端，SQLite 和 YAML 依赖由 Go Modules 管理。HTML使用go:embed内置于二进制。

```sh
go test -race ./...
go vet ./...
go build -trimpath -o bin/charger ./cmd/charger
GOOS=windows GOARCH=amd64 go build -trimpath -o bin/charger-windows-amd64.exe ./cmd/charger
GOOS=linux GOARCH=amd64 go build -trimpath -o bin/charger-linux-amd64 ./cmd/charger
```

从仓库根目录执行 `go run ./cmd/charger --staging` 可在 `http://127.0.0.1:18767/` 查看模拟数据。运行已编译程序时，命令行参数和配置文件路径保持不变。

测试覆盖仅读缓存、空/过期缓存不会触发上游、采集中仍可读缓存、随机间隔边界、跨组去重、部分未知设备汇总、Cookie轮换和失效暂停。模拟接口测试不会验证实际平台会话是否仍有效。
## 收藏、空位筛选与日活

点击分组旁的星标可收藏并置顶。勾选“只看有空位”仅保留有有效空闲端口的分组；选择“空闲最多”可在收藏和普通分组内分别排序。分组内部分设备失联时，数字仅含有效设备。

服务在启动目录创建 `visits.sqlite`。浏览器在页面可见并成功显示有效缓存时上报随机标识，服务按北京时间自然日去重。切换浏览器或清除站点存储会产生新的标识。后台轮询和全部过期的数据不会触发上报。

管理员在同一启动目录执行 `sh start.sh --stats`，Windows 执行 `.\bin\charger-windows-amd64.exe --stats`，可查看含今天在内的七天日活。可用环境变量 `CHARGER_STATS_DB` 指定数据库路径。备份和升级时保留数据库及原有 config.yaml。

日常运营使用上述配置文件启动。发布前可用 `--staging` 在本机 18767 端口验收功能；该模式使用测试数据，统计仅保存在内存中。

## iPhone 安装快捷指令

在 iPhone 的「快捷指令」中新建「贵大充电」。顺序添加「URL」→「获取 URL 内容」（GET）→「显示结果」，URL 填站点的公网 HTTPS 地址加 `/api/query`。先运行一次确认显示分组与空位，再通过系统分享菜单复制 iCloud 链接。快捷指令不需要 Cookie、管理员密码或自定义请求头。

将分享链接配置为服务的 `CHARGER_ICLOUD_SHORTCUT_URL`（格式：`https://www.icloud.com/shortcuts/<32位十六进制ID>`），部署新版后重启服务。首页才会显示「添加到快捷指令」，点击 `/ios/install` 后由 Apple 显示安装确认。未配置时不显示按钮。systemd 部署可用服务覆盖配置的 `Environment=`；用 Docker 时在容器环境变量中设置。预编译的新版 Linux 文件是 `bin/charger-linux-amd64-v6`，部署时替换服务实际执行的二进制，不需要改现有数据库。

`ios/贵大充电.shortcut` 是早期未签名模板，不要直接作为公开安装包。若在 macOS 上准备文件，可运行 `python3 ios/prepare_shortcut.py https://你的公开域名 贵大充电-待签名.shortcut`（参数填写真实 ASCII HTTPS 域名）。输出仍需通过 Apple 快捷指令签名或分享，不会生成真实的 iCloud 链接。

## 地图、分类、快捷指令与历史

首页切换 English 可看英文界面。点站点的地图搜索用“贵州大学 + 校区 + 分组名”查找候选地点；录入核实过的 WGS84 经纬度后显示精确导航，并可在 HTTPS 或 localhost 选择“距离最近”，授权定位后按直线距离排序。访客定位只在浏览器计算。可在 config.yaml 添加以下可选项，键要与 groups.name 完全一致。

```yaml
places:
  烟草学院:
    campus: 西校区
    provider: 安充
    # latitude: 已核实纬度（数值）
    # longitude: 已核实经度（数值）
```

不同校区或服务商达到两个时自动出现相应筛选。服务商标签是目录属性，采集协议仍是当前安充协议。没有坐标时使用地图搜索。近七天记录显示每小时最后一次完整站点采样，缺失小时留空。已有数据从升级后开始积累。点“快捷查询文本”可复制该站点 URL，在 iOS 快捷指令中依次添加“获取 URL 内容”和“显示结果”，再添加到主屏幕。省略 group 参数返回全部分组。

Linux 自启动、服务探活、备份与 Cookie 更新见 [长期运行指南](deploy/RUNBOOK.md)。直接连接的非回环客户端按来源 IP 每分钟最多请求 API 180 次；本机反向代理部署时应在代理层实施限流。

## 空位提醒与时段规律

当选中站点的所有设备都返回新鲜数据且空位为 0 时，可开启一次 30 分钟提醒。保持本标签页打开，页面在等待期间每 30 秒查询缓存。新采集确认有空位后在页面显示站点、空闲数及采集时间，并尝试播放短音及振动。标签页重新可见时先核对状态；到期、取消或成功提醒后停止等待。刷新同一标签页可恢复等待，关闭标签页结束。锁屏及后台系统通知不属于这一提醒模式。

七天时段规律按北京时间分为 24 个小时。“有空位占比”是该时段有空位的有效样本天数除以该时段的有效样本天数。“平均空位”只计算有效天，每天每个小时取最后一次全站设备数据完整的采样；没有采样的时段显示破折号。本地验收环境使用独立的测试历史。
`CHARGER_REDIS_URL` 可启用 Redis 状态响应缓存，服务端部署与命中验证见[运行维护指南](deploy/RUNBOOK.md#redis-状态缓存)。
