# GitHub Actions + GHCR + Docker Compose：西校区预览站

只更新 Compose 项目 `gzu-preview`，Nginx `:8081` 转发到 `127.0.0.1:18767`。容器固定运行 `--staging`，模拟数据、内存数据库、临时配置，管理端口 18768 只在容器内部监听。生产 Docker 容器及 `config/`、`data/` 不参与发布。不要在正式站目录执行 Compose 更新命令来发布预览。

不需要 Docker Hub 账号、个人访问令牌或长期的服务器 `docker login`。PR 只构建和测试。`main` 的 push 或手动运行会推送 `ghcr.io/owner/repo:sha-<完整提交 SHA>`，只有显式开启 `PREVIEW_ENABLED` 才部署。实际拉取使用 `ghcr.io/owner/repo@sha256:...`，不依赖 `latest`。镜像名按仓库全名自动转小写。

## 1. 首次推送

服务器上已初始化本地 main 并绑定 `git@github.com:YankongLi/gzu-charger.git`。首次推送前确认仓库可见性及待提交内容，确保没有任何凭据、数据库或运维导出文件。请使用你自己的 Git 身份及已获 GitHub 写入权限的连接，不使用预览发布密钥推送源码。

```bash
cd /home/lyk/my-project/gzu/gzu-charger-docker
git status --short
git diff --cached --stat
git config user.name '你的 GitHub 用户名'
git config user.email '你的 GitHub 提交邮箱'
git commit -m 'Initial import: GZU Charger and preview CI/CD'
git remote get-url origin
git push -u origin main
```

首次推送先不要配置 `PREVIEW_ENABLED`。到 Actions → Build and deploy GHCR preview，确认 `build`、`publish` 通过，`deploy` 跳过。`build` 执行 `go vet ./...`、`go test -race -count=1 ./...`，从 `./cmd/charger` 静态编译 Linux amd64 程序，再构建 Docker 镜像并用 Compose 验证页面和 API。Go 直接嵌入正式站原版单页，CI 核对首页响应与移除快捷指令占位符后的模板一致。镜像通过 `docker save` 临时传递给 `publish`（artifact 保留一天），后者用 `packages: write` 推送同一份已测镜像。镜像保存在 GitHub Packages，不受临时 artifact 到期影响。

在 GitHub 仓库的 Packages 中确认镜像可见、可见性符合要求，记录发布任务摘要里的 `sha256`。遇到 `permission_denied` 时检查组织的包创建策略；若同名包已存在，在 Package settings → Manage Actions access 给此仓库写权限。部署 job 仅申请 `packages: read`、`contents: read`，通过 SSH 标准输入提供本次任务的短期 `GITHUB_TOKEN`。服务器只在 `/run` 下临时登录 GHCR，拉取后删除认证文件。不要把令牌写进配置或镜像。

## 2. 服务器准备

本机已经安装并用本地验收镜像启动，无需重复执行。新 Ubuntu amd64 服务器需 Docker Engine、支持 `up --wait` 的 Docker Compose、bash、curl、sudo、openssh-server、util-linux，能访问 GHCR，且 18767 空闲。管理员从可信源码根目录运行：

```bash
sudo bash deploy/preview/install.sh
```

安装只更新 `/opt/gzu-preview/compose.yaml`、检查脚本和 `/usr/local/sbin/gzu-preview-release`，不会重启容器。新服务器完成授权后可直接从 Actions 首次发布。若需先用已验证的本地镜像启动，管理员给它添加唯一标签 `gzu-preview-local:bootstrap-版本号`（版本号用小写字母和数字），运行 `sudo /usr/local/sbin/gzu-preview-release local gzu-preview-local:bootstrap-版本号`。不要覆盖仍在使用的标签。更新发布脚本或 Compose 文件需管理员复核并重跑安装，Actions 只能发布镜像。

## 3. 绑定专用密钥

只在自己的电脑生成**新的独立部署密钥**。以下以 Bash 为例，替换服务器管理员账号。不要复用 root、个人登录或 GitHub 仓库密钥。不要把私钥发到聊天、仓库或服务器。

```bash
ssh-keygen -t ed25519 -N '' -f ~/.ssh/gzu-preview-actions
scp ~/.ssh/gzu-preview-actions.pub ADMIN@serverlyk.xyz:~/gzu-preview-actions.pub
```

在服务器项目目录，以可信管理员身份核对公钥指纹，授权它，并取得服务器主机公钥：

```bash
ssh-keygen -lf ~/gzu-preview-actions.pub
sudo bash deploy/preview/authorize.sh ~/gzu-preview-actions.pub OWNER/REPO
awk '{print "serverlyk.xyz",$1,$2}' /etc/ssh/ssh_host_ed25519_key.pub
```

把 `OWNER/REPO` 换成真实 GitHub 仓库全名，不带 `.git`。授权脚本固定允许的 GHCR 仓库，给 `gzu-publish` 设置强制命令公钥，重复执行会替换该用户的旧授权。无需加入 docker 组，这把钥匙不允许交互式 shell、端口转发或指定任意 sudo 命令。只允许可信维护者修改 main 和工作流。服务器必须允许 GitHub 托管 runner 连接 SSH 22，不能通过关闭主机校验绕过连接错误。

## 4. GitHub 开关

在仓库 Settings → Environments 新建 `preview`，部署分支限制为 `main`。在这个 Environment 下设置两个 Secrets：

| 名称 | 值 |
| --- | --- |
| `PREVIEW_SSH_KEY` | 电脑上的 `~/.ssh/gzu-preview-actions` 完整私钥，包含首尾行 |
| `PREVIEW_KNOWN_HOSTS` | 上述 awk 输出的整行主机公钥，不是部署公钥 |

在 Settings → Secrets and variables → Actions → Variables 新建两个 **Repository variables**，不能只放在 Environment 中：

| 名称 | 值 |
| --- | --- |
| `PREVIEW_HOST` | `serverlyk.xyz`，不要带协议或端口 |
| `PREVIEW_ENABLED` | `true`，最后设置；设为 `false` 暂停后续自动部署 |

若当前 GitHub 套餐不支持私有仓库的 Environments，先只运行构建，配置好合适的受保护环境后再开启部署。不向 PR 开放密钥。

Actions → Build and deploy GHCR preview → Run workflow，选择 `main`。启用后每次推送 main 自动部署，若部署前提交已不是 main 最新提交则跳过部署。容器重建时可能短暂返回 502。

## 5. 验证和回滚

```bash
curl -fsS http://serverlyk.xyz:8081/livez
sudo /opt/gzu-preview/check
sudo docker ps --filter label=com.docker.compose.project=gzu-preview
sudo docker inspect -f '{{.Config.Image}} {{.State.Health.Status}}' gzu-preview-preview-1
sudo docker logs --tail 30 gzu-preview-preview-1
sudo cat /opt/gzu-preview/images
```

对照 Actions 的发布摘要确认容器镜像一致、状态为 `healthy`。`images` 一行依次记录当前和上一版镜像引用。发布器加锁，先按摘要执行 `docker compose pull`，失败不会停止旧容器。切换后等待容器健康并检查 `/livez`、首页和状态 API；演示设备有离线样例，`/readyz` 返回 503 不触发回滚。检查未通过则用本地上一版自动恢复，Actions 仍报失败。需要手动退版时先将 `PREVIEW_ENABLED` 设为 `false`，等当前部署结束，然后在服务器执行：

```bash
sudo /usr/local/sbin/gzu-preview-release rollback
sudo /opt/gzu-preview/check
```

手动退版交换两个镜像引用，全过程不需要访问 GHCR。首次成功更新前没有上一版。不要用 `docker image prune -a` 清掉回滚依赖的本地镜像；定期检查 `docker system df`，清理旧版本时保留 `images` 中的两版。修复 main 后再重新启用发布。
