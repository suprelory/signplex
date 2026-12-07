# SignPlex

SignPlex 是自托管的 HTTP 签到面板。一个站点可以管理多个账号，每个账号分别保存凭据、计划和执行记录。Go 服务按计划运行，关闭浏览器后仍可签到。

## 开始使用

- **下载运行。** 解压对应平台的发行包，在解压目录运行 `./signplex`（Windows PowerShell 使用 `.\signplex.exe`）。首次启动会创建数据库和主密钥。打开 <http://127.0.0.1:8080> 进入面板。[下载发行包](https://github.com/suprelory/SignPlex/releases)
- **Docker Compose。** 在部署目录准备 `compose.yml` 和 `.env.example`，设置管理令牌并启动容器。[Docker Compose 部署步骤](#docker-compose)

### 第一次签到

1. 在「签到总览 → 添加站点」选择站点类型，填写地址、站点时区和默认签到时间。
2. 进入站点详情，选择「添加账号」，按下表填写该账号的凭据。
3. 点「测试连接」检查配置，再点「立即签到」。AgentRouter 的按钮是「测试会话」和「登录并签到」，首次签到后才有会话可测。一个站点下的全部启用账号可通过「站点签到」一起运行。
4. 在「执行记录」查看结果，展开任务可见目标日期、回执、奖励和各次请求。结果待确认时可从原任务发起「只读核对」。

站点详情支持「删除站点」，账号卡片和「账号总览」支持删除单个账号。删除会永久清理对应凭据及签到历史，操作前会要求确认。[删除范围与注意事项](docs/usage.md#删除站点和账号)

「全局设置 → 记录清理」可设置自动清理 30 天前等历史记录；「执行记录 → 批量清理」支持按站点、账号和截止日期预览后手动清理。默认不开启自动清理，账号配置和余额快照会保留。[清理规则](docs/usage.md#自动和手动清理签到记录)

| 站点类型 | 账号需要填写什么 | 配置说明 |
| --- | --- | --- |
| New API | 控制台访问令牌。PAT 需 `wallet:read`、`wallet:write`，读取余额另需 `profile:read`。使用旧版 `access_token` 的站点若要求 `New-Api-User`，还需填写该账号的数字用户 ID | [账号与权限](docs/usage.md#new-api-账号) |
| Sub2API 二开 | `auth_token`。自动续期需同次登录的 `refresh_token`，可补充毫秒时间戳 `token_expires_at`。站点需提供签到查询和提交接口 | [配置示例](docs/sub2api-design.md) |
| AnyRouter | 个人设置中的 Access Token 和数字站点用户 ID；固定使用 `/api/user/checkin` 查询及签到 | [账号配置与升级](docs/anyrouter-design.md) |
| AgentRouter | 用户名或邮箱、密码。登录可能直接发放当日额度 | [登录与结果核对](docs/agentrouter-design.md) |
| 自定义 HTTP | 填写站点模板声明的静态凭据，例如 Cookie、Bearer Token、API Key 或 Cookie 和 CSRF Token | [请求模板与完整示例](docs/custom-http.md) |

站点默认计划可使用每天定时或五字段 Cron。账号默认继承站点计划，也可在「账号总览」单独设置。PigeonW 和 SolverQ 验证平台首次配置时默认关闭，升级保留已有设置。[计划、余额与执行记录](docs/usage.md) · [验证平台配置](docs/verification-platforms-design.md) · [全部文档与设计状态](docs/README.md)

v0.3.0 起支持配置 Webhook、Telegram、飞书、钉钉和企业微信，接收签到汇总、异常与恢复提醒。当前入口为「全局设置 → 消息通知 → 添加渠道」，先保存并测试接收端，再启用通知。[通知配置与投递规则](docs/notifications.md)

v0.3.1 将全局设置整理为网络设置、记录清理、验证平台、消息通知四个分类，切换分类保留未保存的表单输入。[设置页使用说明](docs/usage.md#全局设置) · [桌面与移动端预览](docs/assets/web-preview/README.md)

v0.3.2 适配 AnyRouter 升级后的 Access Token 签到，固定使用 `/api/user/checkin`，并将签到奖励换算为 USD。升级前请备份并清理旧 AnyRouter 站点数据，升级后使用个人设置中的 Access Token 与用户 ID 重新添加。[AnyRouter 升级说明](docs/anyrouter-design.md#数据库升级)

v0.3.3 支持在后台运行手动签到，关闭结果弹窗后批次会继续。面板新增系统深色模式、按状态筛选的账号列表和移动端执行记录筛选。调用手动签到接口的脚本需从 HTTP `202` 响应中读取 `batch_id`，再查询批次结果。[手动签到与批次进度](docs/usage.md#手动签到与批次进度)

## 部署配置

| 环境变量 | 用途 | 默认值 |
| --- | --- | --- |
| `SIGNPLEX_LISTEN` | Web 监听地址 | `127.0.0.1:8080` |
| `SIGNPLEX_ADMIN_TOKEN` | 独立的面板管理令牌。非回环监听、反向代理访问时设置 | 本机直连可免登录 |
| `SIGNPLEX_DATA_DIR` | 数据目录 | 系统用户配置目录下的 `SignPlex` |
| `SIGNPLEX_KEY_FILE` | 主密钥位置 | 数据目录中的 `master.key` |
| `SIGNPLEX_LOG_LEVEL` | 结构化日志级别 | `WARN` |

远程部署时设置管理令牌并通过 HTTPS 反向代理访问面板，代理保留原始 Host。登录后浏览器使用 HttpOnly 会话 Cookie。远端站点的访问令牌、刷新令牌、账号密码和派生会话均使用 AES-GCM 加密保存在本机 SQLite，管理接口仅返回凭据状态。自托管目标使用 `http://` 时，在站点表单中显式允许明文传输。

管理面板会话连续空闲 12 小时后过期。前台页面中的点击控件、键盘操作、表单输入和手动滚动会续期，活跃上报最多每分钟一次；自动轮询、鼠标悬停、切回页面和恢复网络不会续期。单次登录最长有效 7 天，到期后需要重新输入管理令牌。多个标签页共享会话，任意前台标签页的有效操作均可续期，退出登录会同步到其他标签页。会话保存在服务进程内存中，服务或容器重启后需要重新登录。

从 CLI 版升级时，停止原有系统定时任务，使用原系统账号、数据目录和主密钥启动新版。旧的站点、账号、下次执行时间和历史会自动载入。备份时先停止服务，再保存数据目录和对应密钥。启动说明和版本分别可用 `signplex help` 和 `signplex version` 查看。

### Docker Compose

在同一目录准备以下两个文件。如果解压目录中已有这两个文件，可直接在该目录执行命令。升级已有部署时请保留原来的 `.env` 和 `data` 目录。[compose.yml](compose.yml) · [.env.example](.env.example)

首次部署时，用 `cp .env.example .env` 复制模板（PowerShell 可用 `Copy-Item .env.example .env`）。在 `.env` 中填写 `SIGNPLEX_ADMIN_TOKEN` 作为面板登录令牌，可用 `openssl rand -hex 32` 生成。也可通过宿主机环境传入同名变量。

- **使用发布镜像**时，默认拉取 `ghcr.io/suprelory/signplex:latest`。要固定版本，将 `.env` 中的 `SIGNPLEX_IMAGE` 设为带已发布 Git 标签的完整镜像名，例如 `ghcr.io/suprelory/signplex:v0.3.3`。
- **从源码部署**时，在项目根目录执行 `docker build -t signplex:local .`，然后在 `.env` 中设置 `SIGNPLEX_IMAGE=signplex:local`。

Compose 将 `compose.yml` 同级的 `./data` 目录挂载到容器内的 `/data`。容器以 UID/GID `10001:10001` 运行，需要能读写这个目录。在容器与宿主机 UID 一致的 Linux 部署中，可在首次启动前创建目录并设置所有者。

```sh
sudo install -d -m 0700 -o 10001 -g 10001 ./data
```

Windows Docker Desktop 用户可在 PowerShell 中执行 `New-Item -ItemType Directory -Force .\data`。如需沿用旧版命名卷中的数据，请在首次启动前完成迁移。[从旧命名卷迁移](#从旧命名卷迁移)

```sh
docker compose up -d
docker compose ps
```

打开 <http://127.0.0.1:8080>，使用管理令牌登录。若端口已被占用，可在 `.env` 中设置 `SIGNPLEX_HOST_PORT=8081`，再次执行 `docker compose up -d` 后通过 <http://127.0.0.1:8081> 访问。使用 `docker compose logs -f signplex` 查看服务日志。

默认的 `WARN` 会记录需处理的签到结果、回执日期冲突和验证平台异常。按 `run_id` 可关联同一次签到和平台任务，按 `account_id` 可对照账号的测试连接结果。要查看正常步骤，在 `.env` 设置 `SIGNPLEX_LOG_LEVEL=INFO` 后执行 `docker compose up -d`。排查重复核对和退避时间时使用 `DEBUG`。管理接口遇到内部错误时，面板提示中的请求 ID 对应日志的 `request_id`。

升级发布镜像时，按需在 `.env` 中修改镜像标签，然后执行以下命令。

```sh
docker compose pull signplex
docker compose up -d
```

`docker compose down` 会停止服务并移除容器。再次启动时会读取宿主机上的 `./data/signplex.db` 和 `./data/master.key`。

#### 从旧命名卷迁移

先停止所有使用旧 `signplex-data` 卷的 SignPlex 容器。在新部署目录准备好 `.env` 和可写的空 `./data` 后，执行以下命令。临时容器会从只读的旧卷复制数据库、主密钥和 SQLite 附属文件。

```sh
docker compose run --rm --no-deps -v signplex-data:/old-data:ro --entrypoint sh signplex -ec '
  test -s /old-data/signplex.db
  test -s /old-data/master.key
  test -z "$(ls -A /data)"
  umask 077
  cp -R /old-data/. /data/
'
```

复制成功后运行 `docker compose up -d`，登录面板核对原有站点和账号。

### Docker

先在宿主机环境中设置 `SIGNPLEX_ADMIN_TOKEN`，再从 GHCR 拉取并启动镜像。容器监听 `0.0.0.0:8080`，命名卷保存 SQLite 和密钥。

```sh
docker pull ghcr.io/suprelory/signplex:latest
docker run -d --name signplex --restart unless-stopped -p 127.0.0.1:8080:8080 -e SIGNPLEX_ADMIN_TOKEN -v signplex-data:/data ghcr.io/suprelory/signplex:latest
```

需要固定版本时，把 `latest` 换成对应的 Git 标签。从源码构建本地镜像可运行 `docker build -t signplex .`。

## 从源码构建

使用 Go（版本见 `.go-version`）、Node.js 24 和 pnpm（版本见 `web/package.json`）。先构建 React 页面，再编译 Go 程序。前端静态资源会嵌入可执行文件，运行发布包只需该文件。

```powershell
pnpm --dir web install --frozen-lockfile
pnpm --dir web run build
go test ./...
go vet ./...
go build -o signplex.exe ./cmd/signplex
.\signplex.exe
```

Linux 使用 `CGO_ENABLED=0 go build -o signplex ./cmd/signplex`。前端开发时保持 Go 服务运行，另开终端执行 `pnpm --dir web run dev`，Vite 将同源的 `/api` 请求转到本机 8080 端口。

## 持续集成与发布

分支推送和 Pull Request 会触发 CI，构建前端，在 Linux 和 Windows 上执行 Go 检查、竞态测试及二进制构建，并在 Linux 上验证容器面板与数据持久化。推送形如 `v0.1.0` 或 `v0.1.0-rc.1` 的标签会先执行 CI，再发布含内嵌面板的 Linux、Windows amd64/arm64 安装包与 SHA256SUMS。

标签构建会检查压缩包中的 README、Compose 文件和环境变量模板。包内的专题文档链接指向对应 Git 标签。GitHub Release 发布成功后，工作流会将 `linux/amd64` 和 `linux/arm64` 镜像推送到 `ghcr.io/suprelory/signplex`。每个版本使用对应的 Git 标签，当前被 GitHub 标为最新正式版的镜像同时使用 `latest` 标签。
