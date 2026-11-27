# SignPlex

SignPlex 是面向 new-api 的纯 HTTP 每日签到 CLI。每个站点可以绑定多个账号，分别设置 PAT、启停状态与签到时间。站点批量运行会逐个报告账号结果。

## 开始使用

使用 Go 1.26 或更高版本。在 Windows PowerShell 中构建并初始化。

```powershell
go build -o signplex.exe ./cmd/signplex
.\signplex.exe init
.\signplex.exe site add --name 主站 --url https://newapi.example.org --timezone Asia/Shanghai --cron "15 8 * * *"
```

把下面的 `SITE_ID` 换成上一条命令输出的站点 ID。两个账号分别在终端提示时输入自己的 new-api 控制台 PAT。查询和提交分别使用 `wallet:read` 和 `wallet:write` 权限。

```powershell
.\signplex.exe account add --site SITE_ID --name 工作
.\signplex.exe account add --site SITE_ID --name 个人 --cron "45 9 * * *"
.\signplex.exe account list --site SITE_ID
.\signplex.exe account test ACCOUNT_ID
.\signplex.exe run --site SITE_ID
.\signplex.exe history --site SITE_ID
```

使用 `account token set ACCOUNT_ID` 轮换凭据，`run --account ACCOUNT_ID` 单独执行一个账号。非交互录入时通过标准输入提供 PAT 并加 `--token-stdin`。自托管站点使用 `http://` 时需在创建站点时显式传入 `--allow-http`。更多命令见 `signplex help`。

## 定时运行与结果核对

在 Windows 任务计划程序中每分钟启动一次 `signplex.exe`，参数使用 `run --due`。Linux 可通过系统 cron 每分钟执行 `/完整路径/signplex run --due`。调度器和手动命令应使用同一系统账号、数据目录和密钥。账号继承站点时区和默认计划，`account edit ACCOUNT_ID --cron EXPR` 可以覆盖，空表达式恢复继承。

- `run --due --json` 返回站点汇总、各账号状态和本次新增额度。退出码 0 表示全部完成或无到期任务，1 表示有账号尚未完成，2 表示命令、配置或本地存储错误。
- `history --run RUN_ID` 显示查询、提交和核对尝试。回执丢失时按目标月份读取远端记录，同一个账号当天的重复触发共用任务。如果记录仍不足以确认，使用 `verify RUN_ID` 只读核对。
- `needs_action` 的原因可见于历史或 JSON 输出，例如凭据失效、缺少权限、站点未启用签到或要求 Turnstile。修复凭据后可单独重跑该账号。

## 数据与构建

默认数据目录位于系统用户配置目录的 `SignPlex` 子目录。可设置 `SIGNPLEX_DATA_DIR` 或 `--data-dir`。其中 `signplex.db` 保存计划与记录，PAT 密文与账号绑定。`master.key` 保存 32 字节主密钥，也可通过 `SIGNPLEX_KEY_FILE` 或 `--key-file` 指定独立密钥文件。停止签到进程后可对数据目录做一致性备份，独立保管对应密钥。`SIGNPLEX_LOG_LEVEL=INFO` 时，脱敏步骤日志输出到标准错误。

Linux 构建可执行 `CGO_ENABLED=0 go build -o signplex ./cmd/signplex`。运行环境需要可信 CA 证书，IANA 时区数据已随程序嵌入。

使用 Docker 时可以复用同一个命名卷。后续创建站点、添加账号与执行签到均挂载该卷，交互输入 PAT 时加 `-it`。

```sh
docker build -t signplex .
docker run --rm -v signplex-data:/data signplex init
docker run --rm -v signplex-data:/data signplex run --due
```

```sh
go test ./...
go vet ./...
```

## 持续集成与发布

推送分支或发起 Pull Request 会运行 CI。Linux 和 Windows 使用 `.go-version` 指定的 Go 版本执行 `go vet`、竞态测试和 CLI 构建。Linux 还会检查格式、模块依赖，并用同一个数据卷验证 Docker 镜像的 `init` 和 `run --due`。

发布时，在待发布的提交上创建版本标签并推送。例如，发布 `v0.1.0` 可以执行以下命令。

```sh
git tag -a v0.1.0 -m v0.1.0
git push origin v0.1.0
```

Release 会先在该标签上运行 CI，通过后发布 Linux 和 Windows 的 amd64、arm64 安装包及 `SHA256SUMS`。带预发布后缀的标签（如 `v0.1.0-rc.1`）会标记为预发布版本。[GitHub Releases](https://github.com/suprelory/SignPlex/releases)

[初版详细设计](docs/design-v1.md)
