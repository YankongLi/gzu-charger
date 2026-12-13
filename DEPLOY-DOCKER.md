# 贵大充电 · Docker 迁移

Dockerfile 复制预编译的 Linux `charger`。服务器需要 Docker Engine 和 Compose V2 或更新版本。从 Git 源码手动构建时，在仓库根目录执行 `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o charger ./cmd/charger`，Go 会直接嵌入原版首页。容器使用 UID/GID `10001:10001`，不会以 root 运行。下文用于正式站；[Actions + GHCR 预览发布](deploy/preview/README.md) 通过独立的 Compose 项目直接拉取镜像，不使用正式站的配置、数据或容器。

## 首次部署

把 `.tar.gz` 上传到服务器，在私有目录中解压（例如 `tar -xzf gzu-charger-docker-v6.tar.gz`），进入解出的 `gzu-charger-docker` 目录。以下命令针对普通 Linux Docker Engine（未配置 rootless/userns 重映射）。如果使用用户命名空间，需要按实际 UID 映射调整挂载权限。

```sh
umask 077
mkdir -p config data
cp -n deploy/config.yaml.example config/config.yaml
```

在服务器上编辑 `config/config.yaml`，填入你自己的有效 `cookie` 和实际设备分组；不用把 Cookie 发给任何人。不要设置 `listen_addr`，两个 Compose 文件会按各自模式设定。保存后让容器用户能够读取配置和写入数据库：

```sh
sudo chown 10001:10001 config/config.yaml data
sudo chmod 600 config/config.yaml
sudo chmod 700 data
docker compose config --quiet
docker compose up -d --build
docker compose ps
curl -fsS http://127.0.0.1:8767/livez
curl -i http://127.0.0.1:8767/readyz
```

默认只在服务器上发布 `127.0.0.1:8767`。如果已有宿主机上的 Nginx 或 Caddy，将网站域名的 HTTPS 反向代理继续指向这个地址即可。如果反代本身也在 Docker 中，容器里的 `127.0.0.1` 不是服务器地址：把反代与 `charger` 接入同一个 Docker 网络，代理到该网络中的 `charger:8767`，不要为了连通而直接公网开放 `8767`。

`/livez` 验证进程，Compose 只用它检查容器；`/readyz` 验证设备数据覆盖率，默认要求至少 80% 的设备有新鲜状态。刚启动未采到第一轮、设备离线过多或会话失效时，`/readyz` 可能返回 `503`，这不等于容器没起来。用 `docker compose logs --tail=80 charger` 查看启动信息。

## 已有服务迁移：保留点击量、历史和配置

可以在旧服务运行时，先在新目录中执行 `docker compose build`，缩短停机时间。正式切换时先停止旧的采集进程或容器（暂时不要删），不要让两个实例同时使用同一个会话采集或写同一个 SQLite。确认旧服务实际使用的 `CHARGER_STATS_DB`、`CHARGER_CONFIG` 路径；以下文件来自旧服务的实际运行目录或挂载卷，不是早期发布包里的备份。

用 SQLite 的 `.backup` 对旧 `visits.sqlite` 做一致性备份，保存在权限受限的目录，不要将活动数据库文件单独复制来代替快照。例如，在有 `sqlite3` 的机器上执行：

```sh
umask 077
sqlite3 -readonly /旧数据目录/visits.sqlite '.backup visits-migration.sqlite'
sqlite3 -readonly visits-migration.sqlite 'PRAGMA quick_check;'
```

数据库校验返回 `ok` 后，用 SSH/SCP 等私有方式迁入服务器。首次启动新容器之前，把这个备份放到新项目的 `data/visits.sqlite`，不要覆盖已有的新实例数据库。如旧服务曾通过管理后台保存过配置，把其 `charger-settings.json` 也复制到同一个 `data/`；它可能含 Cookie，且其中保存的主会话会覆盖 YAML。把旧启动 YAML 放到 `config/config.yaml`，从中移除 `listen_addr:`；若只想保留访问统计而不继续用旧后台配置，可以不迁移 `charger-settings.json`。在新目录应用权限后按首次部署命令启动：

```sh
sudo chown 10001:10001 data/visits.sqlite
sudo chmod 600 data/visits.sqlite
if sudo test -f data/charger-settings.json; then
  sudo chown 10001:10001 data/charger-settings.json
  sudo chmod 600 data/charger-settings.json
fi
```

验收时除了检查首页、`/livez` 和 `/readyz`，还应核对累计首页浏览量及最近历史是否延续。不要只备份源码。若出现问题，停止新容器，保留新数据用于排查；将反代指回旧服务，使用旧服务和迁移前的原数据库或备份恢复，不要把新库直接覆盖旧库。

## 可选：开启只在服务器回环监听的管理后台（Linux）

默认 Compose 不启用后台。要通过 SSH 隧道使用管理后台，改用独立的 `compose.host.yaml`（不是叠加文件）；`8767` 与 `8768` 都仅监听服务器回环。切换前先停用默认 Compose 实例，不能同时启动这两个配置。按上面步骤准备配置文件，尤其不要保留 `listen_addr: "0.0.0.0:8767"`；程序会优先读取 YAML 中的监听设置。

```sh
umask 077
test -e config/admin-password.txt || openssl rand -hex 24 > config/admin-password.txt
sudo chown 10001:10001 config/admin-password.txt
sudo chmod 600 config/admin-password.txt
docker compose -f compose.host.yaml config --quiet
docker compose -f compose.host.yaml up -d --build
```

在你自己的电脑执行 `ssh -N -L 8768:127.0.0.1:8768 用户名@服务器`，再访问 `http://127.0.0.1:8768/`。用户名 `admin`，密码是服务器 `config/admin-password.txt` 内的随机值。不要把后台端口加入公网反代或开放防火墙。选此模式后，`ps`、`logs`、`stop` 等同样要加上 `-f compose.host.yaml`。

## 可选：iPhone 快捷指令与监测

已有真实 Apple 共享链接时，将 `.env.example` 复制为 `.env`，设置 `CHARGER_ICLOUD_SHORTCUT_URL` 后重新执行所选 Compose 的 `up -d`。未设置则不会显示安装入口。本包未包含 Apple 签名；不要把 `ios/` 中的旧未签名模板直接发给访客。Redis 不是运行本服务的前提。本次也不会自动启动独立告警探针；需要时参考 `deploy/RUNBOOK.md` 的独立告警章节。
