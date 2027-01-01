# SignPlex

SignPlex 是自托管的 HTTP 自动签到面板。单实例可管理多个站点与账号，各自独立保存凭据、签到计划和执行记录；Go 服务常驻后台按计划执行，关闭浏览器后仍正常运行。

## 快速开始

- **发行包运行**：从 [GitHub Releases](https://github.com/suprelory/SignPlex/releases) 下载对应平台压缩包，解压后运行 `./signplex`（Windows PowerShell 使用 `.\signplex.exe`），浏览器打开 <http://127.0.0.1:8080>。
- **Docker Compose**：在部署目录准备 [compose.yml](compose.yml) 和 [.env.example](.env.example)，配置管理令牌后启动容器，详见下方 [Docker Compose 部署](#docker-compose)。

### 第一次签到

1. 在「签到总览 → 添加站点」选择站点类型，填写地址、时区和默认签到时间（支持每天定时、五字段 Cron 与随机延迟）。
2. 进入站点详情，点击「添加账号」，按下表填写凭据。
3. 点击「测试连接」检查配置，再点「立即签到」（AgentRouter 为「测试会话」和「登录并签到」）；也可通过「站点签到」批量运行。
4. 在「执行记录」查看目标日期、回执、奖励与请求明细；待确认任务可发起「只读核对」。

| 站点类型 | 账号凭据 | 配置说明 |
| --- | --- | --- |
| New API | 控制台访问令牌（PAT 需 `wallet:read`、`wallet:write`，读余额另需 `profile:read`）；旧版 `access_token` 若要求 `New-Api-User` 需填数字用户 ID | [账号与权限](docs/usage.md#new-api-账号) |
| Sub2API 二开 | `auth_token`；自动续期需同次登录的 `refresh_token`，可选毫秒时间戳 `token_expires_at` | [配置示例](docs/sub2api-design.md) |
| AnyRouter | 个人设置中的 Access Token 和数字用户 ID（固定使用 `/api/user/checkin`） | [账号配置](docs/anyrouter-design.md) |
| AgentRouter | 用户名或邮箱、密码（登录可能直接发放当日额度） | [登录与结果核对](docs/agentrouter-design.md) |
| Custom | 按站点模板填写静态凭据（Cookie、Bearer Token、API Key、CSRF Token 等） | [请求模板与示例](docs/custom-http.md) |

### 主要功能与文档

- **计划、删除与清理**：支持账号级计划覆盖、后台异步手动签到、删除站点/账号，以及自动/手动批量清理历史记录。[使用指南](docs/usage.md)
- **全局设置**支持网络设置（UA 与代理）、记录清理、自定义验证平台和消息通知。[全局设置](docs/usage.md#全局设置) · [代理配置](docs/proxy-management-design.md) · [验证平台](docs/verification-platforms-design.md)
- **多渠道通知**：支持 Webhook、Telegram、飞书、钉钉与企业微信，推送批次汇总、异常与恢复提醒。[通知配置](docs/notifications.md)
- **界面预览与完整索引**：[桌面与移动端预览](docs/assets/web-preview/README.md) · [全部文档](docs/README.md)

## 部署配置

> **升级提示**　数据库升级至版本 28 时会清空原验证平台配置、密钥、测试记录和配额快照。已有签到记录和验证任务历史保留。升级后请前往「全局设置 → 验证平台」重新添加平台。

| 环境变量 | 用途 | 默认值 |
| --- | --- | --- |
| `SIGNPLEX_LISTEN` | Web 监听地址 | `127.0.0.1:8080` |
| `SIGNPLEX_ADMIN_TOKEN` | 面板管理令牌（非回环监听或反向代理访问时必填） | 本机直连免登录 |
| `SIGNPLEX_TRUSTED_PROXIES` | 可信直连反代的 IP 或 CIDR，逗号分隔。仅对这些来源读取重写的 `X-Forwarded-For` 和 `X-Forwarded-Proto` | 空，不信任转发头 |
| `SIGNPLEX_SECURE_COOKIE` | 设为 `true` 强制管理会话 Cookie 使用 `Secure`，适合仅通过 HTTPS 访问的面板 | `false`，自动判断 |
| `SIGNPLEX_DATA_DIR` | SQLite 数据库与主密钥目录 | 系统用户配置目录下的 `SignPlex` |
| `SIGNPLEX_KEY_FILE` | 独立主密钥路径 | 数据目录中的 `master.key` |
| `SIGNPLEX_LOG_LEVEL` | 结构化日志级别（`WARN` / `INFO` / `DEBUG`） | `WARN` |
| `SIGNPLEX_ACCESS_LOG` | 独立输出 HTTP 访问日志，记录请求 ID、方法、路由模板、状态码与耗时 | `false` |
| `SIGNPLEX_UPDATE_CHECK` | 是否自动向 GitHub 检查新版本（设为 `false` 可关闭自动检查，仍支持手动检查） | `true` |
| `HTTPS_PROXY` / `NO_PROXY` | 版本检查等默认 HTTPS 请求使用的代理地址与直连列表，详见[更新检查与代理](docs/usage.md#更新检查与代理) | 继承进程环境 |

远程部署请配置 `SIGNPLEX_ADMIN_TOKEN` 并通过 HTTPS 反向代理访问，保留原始 `Host`。仅通过 HTTPS 访问时建议设置 `SIGNPLEX_SECURE_COOKIE=true`。如需按真实客户端 IP 限制登录失败次数，请先按[反向代理说明](docs/usage.md#反向代理与管理会话)配置代理覆盖转发头，再设置可信来源。

站点凭据与派生会话均以 AES-GCM 加密保存在本地 SQLite。面板会话、日志排错与备份升级说明见 [运维与安全](docs/usage.md#会话日志与运维)。使用 `signplex help` 查看帮助，`signplex version` 查看版本。

用 `GET /healthz` 检查进程存活，用 `GET /readyz` 或 `signplex healthcheck` 检查服务能否读取 SQLite。两条探针均无需登录，详见[健康检查](docs/usage.md#健康检查)。

### Docker Compose

在同一目录准备 [compose.yml](compose.yml) 和 [.env.example](.env.example)，复制模板并设置管理令牌（可用 `openssl rand -hex 32` 生成）：

```sh
cp .env.example .env
```

- **发布镜像**：默认拉取 `ghcr.io/suprelory/signplex:latest`；如需固定版本，在 `.env` 中设置 `SIGNPLEX_IMAGE=ghcr.io/suprelory/signplex:<tag>`。
- **源码镜像**：项目根目录运行 `docker build -t signplex:local .`，在 `.env` 中设置 `SIGNPLEX_IMAGE=signplex:local`。

容器以 `10001:10001` 运行，将同级 `./data` 挂载到 `/data`。Linux 首次启动前创建目录并授权（Windows PowerShell 可用 `New-Item -ItemType Directory -Force .\data`）：

```sh
sudo install -d -m 0700 -o 10001 -g 10001 ./data
docker compose up -d
```

打开 <http://127.0.0.1:8080> 登录（端口冲突可在 `.env` 中调整 `SIGNPLEX_HOST_PORT`）。需要代理时，在 `.env` 设置 `SIGNPLEX_HTTPS_PROXY` 和 `SIGNPLEX_NO_PROXY`，再运行 `docker compose up -d`。

用 `docker compose ps` 查看镜像内置的健康检查状态，用 `docker compose logs -f signplex` 查看日志。升级镜像时执行以下命令。

```sh
docker compose pull signplex
docker compose up -d
```

<details>
<summary>从旧命名卷 signplex-data 迁移到 ./data</summary>

停止旧容器，准备好 `.env` 和空 `./data` 后执行：

```sh
docker compose run --rm --no-deps -v signplex-data:/old-data:ro --entrypoint sh signplex -ec '
  test -s /old-data/signplex.db
  test -s /old-data/master.key
  test -z "$(ls -A /data)"
  umask 077
  cp -R /old-data/. /data/
'
```

随后运行 `docker compose up -d` 核对数据。
</details>

### Docker 单容器

运行前，先在宿主机当前终端用 `export SIGNPLEX_ADMIN_TOKEN=...` 设置并导出非空管理令牌（将 `...` 换成自己的令牌）。下方的 `-e SIGNPLEX_ADMIN_TOKEN` 从当前环境传值，`docker run` 不会自动读取 Compose 的 `.env` 文件。容器内默认监听 `0.0.0.0:8080`，缺少令牌时服务会拒绝启动。

```sh
docker pull ghcr.io/suprelory/signplex:latest
docker run -d --name signplex --restart unless-stopped -p 127.0.0.1:8080:8080 -e SIGNPLEX_ADMIN_TOKEN -v signplex-data:/data ghcr.io/suprelory/signplex:latest
```

## 从源码构建

依赖 Go（见 `.go-version`）、Node.js 24 与 pnpm（见 `web/package.json`）。前端静态资源构建后通过 `go:embed` 打入单个可执行文件：

```sh
pnpm --dir web install --frozen-lockfile
pnpm --dir web run build
go test ./...
go vet ./...
CGO_ENABLED=0 go build -o signplex ./cmd/signplex
```

Windows 下可执行 `go build -o signplex.exe ./cmd/signplex`。前端本地开发时先启动 Go 服务，再另开终端运行 `pnpm --dir web run dev`。
