# SignPlex

SignPlex 是自托管的 new-api 签到面板。一个站点可以管理多个账号，每个账号分别保存个人访问令牌（PAT）、签到计划和执行记录。Go 服务通过 HTTP 执行签到，关闭管理页面后调度器仍会运行。

## 开始使用

解压对应平台的发布包，运行 `signplex`（Windows 为 `signplex.exe`），在浏览器打开 http://127.0.0.1:8080。首次启动会创建数据库和主密钥。[下载发行包](https://github.com/suprelory/SignPlex/releases)

1. 在「签到总览」选择「添加站点」，填写 new-api 地址、站点时区和默认签到时间。日常计划可以直接选择时间，也可以填写五字段 Cron。
2. 进入站点详情，选择「添加账号」，输入名称和该账号的控制台 PAT。查询需要 `wallet:read`，提交需要 `wallet:write`。同一站点可重复此步骤添加其他账号。
3. 使用「测试连接」检查账号，或选择「立即签到」。站点级「站点签到」会运行该站点的全部启用账号，并列出逐账号结果。
4. 在「签到计划」调整继承关系与执行时间，在「执行记录」按站点、账号、业务日期筛选。展开任务可以查看请求尝试、奖励以及异常原因，对未确认的结果进行只读核对。

服务启动时及运行期间每分钟扫描到期任务。任务按站点当地日期和账号去重。账号可以暂停或更换凭据，站点也可以整体暂停。目标站点要求浏览器登录或交互验证时，面板会记录原因。

## 部署配置

| 环境变量 | 用途 | 默认值 |
| --- | --- | --- |
| `SIGNPLEX_LISTEN` | Web 监听地址 | `127.0.0.1:8080` |
| `SIGNPLEX_ADMIN_TOKEN` | 独立的面板管理令牌。非回环监听、反向代理访问时设置 | 本机直连可免登录 |
| `SIGNPLEX_DATA_DIR` | 数据目录 | 系统用户配置目录下的 `SignPlex` |
| `SIGNPLEX_KEY_FILE` | 主密钥位置 | 数据目录中的 `master.key` |
| `SIGNPLEX_LOG_LEVEL` | 结构化日志级别 | `WARN` |

远程部署时设置管理令牌并通过 HTTPS 反向代理访问面板，代理保留原始 Host。登录后浏览器使用 HttpOnly 会话 Cookie。站点 PAT 仅在录入或轮换时写入，使用 AES-GCM 加密保存在本机 SQLite。自托管目标使用 `http://` 时，在站点表单中显式允许明文传输。

从 CLI 版升级时，停止原有系统定时任务，使用原系统账号、数据目录和主密钥启动新版。旧的站点、账号、下次执行时间和历史会自动载入。备份时先停止服务，再保存数据目录和对应密钥。启动说明和版本分别可用 `signplex help` 和 `signplex version` 查看。

### Docker Compose

在仓库根目录执行以下步骤。使用发布镜像时，也可以将 Compose 文件和环境变量模板一起保存到部署目录，在该目录执行命令。[compose.yml](compose.yml) · [.env.example](.env.example)

首次部署时，用 `cp .env.example .env` 复制模板（PowerShell 可用 `Copy-Item .env.example .env`）。在 `.env` 中填写 `SIGNPLEX_ADMIN_TOKEN` 作为面板登录令牌，可用 `openssl rand -hex 32` 生成。也可通过宿主机环境传入同名变量。

- **使用发布镜像**时，默认拉取 `ghcr.io/suprelory/signplex:latest`。要固定版本，将 `.env` 中的 `SIGNPLEX_IMAGE` 设为带已发布 Git 标签的完整镜像名，例如 `ghcr.io/suprelory/signplex:v0.1.0`。
- **从源码部署**时，在项目根目录执行 `docker build -t signplex:local .`，然后在 `.env` 中设置 `SIGNPLEX_IMAGE=signplex:local`。首次发布前也可以用此方式启动。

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

首次发布正式版后，可使用下面的命令从 GHCR 拉取并运行 `latest` 镜像。先在宿主机环境中设置 `SIGNPLEX_ADMIN_TOKEN`，容器会从环境读取该值。容器默认监听 `0.0.0.0:8080`，命名卷保存 SQLite 和密钥。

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

GitHub Release 发布成功后，工作流会将 `linux/amd64` 和 `linux/arm64` 镜像推送到 `ghcr.io/suprelory/signplex`。每个版本使用对应的 Git 标签，例如 `v0.1.0` 或 `v0.1.0-rc.1`。当前被 GitHub 标为最新正式版的镜像同时使用 `latest` 标签。

[初版详细设计](docs/design-v1.md)
