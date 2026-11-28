# SignPlex

SignPlex 是自托管的 HTTP 签到面板，支持 New API、提供签到接口的 Sub2API 二开站点、AnyRouter、AgentRouter 和自定义 HTTP 站点。一个站点可以管理多个账号，每个账号分别保存凭据、签到计划和执行记录。关闭管理页面后，Go 服务仍会按计划运行。[New API 官方源码](https://github.com/QuantumNous/new-api) · [Sub2API 官方源码](https://github.com/Wei-Shaw/sub2api)

## 开始使用

解压对应平台的发布包，运行 `signplex`（Windows 为 `signplex.exe`），在浏览器打开 http://127.0.0.1:8080。首次启动会创建数据库和主密钥。[下载发行包](https://github.com/suprelory/SignPlex/releases)

1. 在「签到总览」选择「添加站点」，选择类型并填写地址、站点时区和默认签到时间。日常计划可以直接选择时间，也可以填写五字段 Cron。「随机延迟窗口（分钟）」默认为 0。
2. 进入站点详情，选择「添加账号」，填写名称和账号凭据。New API 使用控制台访问令牌，新版 PAT 需要 `wallet:read` 和 `wallet:write`，查看余额另需 `profile:read`。使用旧版 `access_token` 的站点如要求 `New-Api-User`，请同时填写「站点用户 ID」。Sub2API 填写 `auth_token`，AnyRouter 填写 `session=xxx` Cookie 和站点用户 ID，AgentRouter 填写用户名或邮箱及密码。
3. 使用「测试连接」检查账号，或选择「立即签到」。站点级「站点签到」会运行该站点的全部启用账号，并列出逐账号结果。
4. 在「账号总览」点击「下次运行时间」下方的计划，可切换为继承站点、每天定时或自定义 Cron。要调整站点默认计划，点击站点名称进入详情，选择「编辑站点」。
5. 在「执行记录」按站点、账号、业务日期筛选。展开任务可以查看请求尝试、奖励以及异常原因，对未确认的结果进行只读核对。

「站点与账号」的列表显示每个站点的类型。「账号总览」支持按账号名、站点名或站点地址搜索。站点列表、站内账号、账号总览和执行记录均可翻页和调整每页条数。

「站点用户 ID」是目标站点给该账号分配的数字。新版站点通常留空。同一站点的多个账号分别填写各自的 ID。已有账号可在「站点与账号 → 站点详情 → 编辑」中补填、修改或清空，再点「测试连接」验证。[旧版 New API 鉴权源码](https://github.com/QuantumNous/new-api/blob/v0.13.2/middleware/auth.go#L95-L122)

New API 会先查询签到状态，自动识别官方的月度记录和部分二开站点的当日布尔字段 `data.checked_in`。当日查询成功但缺少这两种状态时，会再试一次不带 `month` 的 GET。只有明确未签才会提交。若站点只返回奖励 `data.quota`，服务会再查询一次，确认已签后按站点比例显示美元奖励。站点没有返回奖励时显示「—」。当日布尔值按站点时区判断，跨日核对需要带目标日期的记录。

「测试连接」可只读检查当前账号，看到实际匹配的字段，例如 `data.checked_in = false`。测试结果和「执行记录」的任务详情会显示请求方法、接口路径、HTTP 状态，以及格式异常的具体原因，例如「data.checked_in 应为布尔值，收到字符串」。

「账号总览」按账号列出所属站点、今日状态、美元余额、最近运行时间和下次运行时间，可在行内直接签到。最近运行时间取最后一次签到尝试的开始时间，下次运行时间显示计入随机延迟后的实际计划时间，两者都按站点时区显示。暂停站点或账号后，下次运行时间显示「已暂停」。

在「编辑站点」中可设置随机延迟窗口。例如，每天 08:20 配置 20 分钟，站内每个账号会独立抽取 0 至 20 的整分钟延迟，排在 08:20 至 08:40。账号自定义计划也使用本站窗口。排定的时间会保存，服务重启后继续使用。延迟跨午夜时，按实际到期的站点当地日期签到。手动签到可立即执行。

服务端仅在本次签到成功后更新该账号的余额，手动、批量和定时签到都生效。提交后经核实成功也会更新。站点提示当天已签、签到失败或结果待确认时保留原读数。账号总览和「刷新数据」只读取 SQLite 中保存的余额及读取时间。签后余额查询失败时显示原因，保留上次成功读取的金额和时间，等下次签到成功再更新。新账号和更换凭据的账号显示「待签到成功后更新」。

New API 的美元余额按站点公布的比例换算，即 `quota ÷ quota_per_unit`。例如，站点配置每美元 500,000 quota 时，750,000 quota 显示为 $1.50。余额和签到奖励共用本次能力查询取得的换算比例。Sub2API 直接使用账号资料中的美元余额。

New API 的签到奖励也按这个比例显示为 USD。执行记录和任务详情优先显示确认签到时保存的美元金额。只有原始 quota 的旧记录按站点当前比例换算，并标注「按当前比例」。比例不可用时显示原始 quota 和原因，零奖励显示为 `$0.00`。批量结果的「本次新领」只合计本次成功领取的奖励，重复运行同一账号当天的任务不会重复计入。

在「全局设置」中可以修改发送给目标站点的 `User-Agent`。新安装和从 v0.0.1 升级的实例默认使用 Windows 桌面版 Chrome 的 UA。保存后，所有站点和账号的下一次请求都会使用新值。清空后保存可恢复默认值。

面板首次显示站点时会自动获取图标。AnyRouter 和 AgentRouter 优先读取网站根目录的 `/logo.png`。例如，站点地址为 `https://router.example/panel` 时，先请求 `https://router.example/logo.png`。文件缺失或无效时，再依次查找站点接口公布的 Logo、首页声明的图标和常用图标路径。New API 和 Sub2API 从各自的公开接口开始查找。成功获取的图标在本地 SQLite 中缓存 24 小时。获取失败时，面板显示上一次的图标或站点名称首字，15 分钟后再次访问会重试。

服务启动时及运行期间每分钟扫描到期任务。任务按站点当地日期和账号去重。账号可以暂停或更换凭据，站点也可以整体暂停。目标站点要求浏览器登录或交互验证时，面板会记录原因。

在「全局设置 → 验证平台」可分别配置 PigeonW 和 SolverQ。首次安装和升级时两家都关闭。填写对应的 API Key、勾选启用并保存后，点击「测试连接并查询额度」可读取 PigeonW 的剩余额度与限额，或 SolverQ 的剩余积分。打开页面只读取本地快照。停用会保留加密密钥，清除密钥会同时停用该平台并移除额度记录。[平台 API 参考](docs/verification-platforms-api.md)

启用并保存平台密钥后，签到遇到支持的 Turnstile 校验会自动创建任务、查询结果并提交验证 token。两家同时启用时先调用 PigeonW，失败后尝试 SolverQ。New API 自动读取 Site Key；AnyRouter、AgentRouter 在接口明确拒绝时携带验证结果重试一次；Sub2API 二开需在站点的「签到接口 → Turnstile 验证」填写 Site Key 和 token 字段。已签到、测试连接及只读核对不会创建验证任务。「执行记录 → 详情」可查看平台、耗时和结果。[Turnstile 任务调用说明](docs/verification-platforms-design.md)

验证平台仅用于应用接口的 Turnstile，不接入 reCAPTCHA 或需要 clearance Cookie 的整页访问验证。AnyRouter 的已知 `acw_sc__v2` 防护由 Go 客户端在签到前本地计算，无需验证平台。无法自动处理时保留原站入口和只读核对。原站请求沿用账号生效代理；平台通过服务端默认出站线路访问。SolverQ 返回 UA 时，仅使用其 token 的请求采用该 UA。反向代理需允许等待任务完成，Nginx 可配置 `proxy_read_timeout 300s;`，批量任务较多时应进一步延长。

### Sub2API 二开站点

选择「Sub2API」后，填入该站点实际提供的「签到状态查询路径（GET）」和「执行签到路径（POST）」。两条路径都以 `/` 开头，相对于站点的部署目录。官方 Sub2API 提供账号认证和刷新协议，签到路径与响应格式由二开站点决定。

| 站点响应示例 | 在站点表单中填写 |
| --- | --- |
| 查询返回 `{"code":0,"data":{"checked":false}}` | 响应状态字段填 `data.checked`，已签值填 `true`，未签值填 `false` |
| 提交返回 `{"code":0,"data":{"reward":0.25}}` | 签到奖励字段填 `data.reward`，执行记录显示 `0.25` |
| 已签状态返回 `{"code":0,"data":{"checked":true,"points":0}}` | 展开「响应匹配与可选字段」，查询响应奖励字段填 `data.points`，已有签到或缺少提交奖励时显示 `0` |

响应字段统一使用点分路径，数组成员可以写成 `data.items.0.amount`。已签和未签值按 JSON 类型匹配，数字 `1`、布尔值 `true` 和字符串 `"1"` 各自独立。默认以数值 `code = 0` 判断业务成功，可在高级设置里更换或清空这个条件。奖励支持数字或短文本，优先采用提交回执中的值，缺少可用值时显示「—」。

每个账号填写自己的 `auth_token`。自动续期还需要同次登录的 `refresh_token`，可粘贴浏览器保存的 `token_expires_at`（Unix 毫秒）。填写到期时间后服务会提前刷新，未知到期时间时会在可恢复的 401 后刷新并重试查询。上游会轮换两枚令牌，若另一客户端先消费同一枚刷新令牌，可能需要在「更换凭据」中重新录入。[Sub2API 会话实现](https://github.com/Wei-Shaw/sub2api/blob/cd3a998434e104d250c7339536f781c662137517/frontend/src/api/auth.ts)

在账号卡片点「测试连接」可预览 HTTP 状态、匹配字段、结果和业务日期。执行签到时，只有查到明确未签才会提交一次，然后再查状态。提交回执丢失或应用重启后，服务只读核对结果。[Sub2API 接入设计](docs/sub2api-design.md)

### 自定义 HTTP 站点

选择「自定义 HTTP」，在站点中定义请求模板，在账号中填写各自的 Cookie、Bearer Token、API Key 或其他静态凭据。提供 Cookie、Bearer、API Key、Cookie + CSRF 四种常用模板，也可自行组合字段。凭据加密保存；过期时手动更换，不登录站点或刷新令牌。

可配置 GET 状态查询、GET/POST 签到、查询参数、请求头，以及 JSON 或表单请求体。状态、成功条件、日期和奖励字段均使用 `data.checked` 这样的点分路径；必须配置明确的签到成功条件。奖励支持原值、USD 和 quota 换算。余额查询可选，仅在本次签到成功或核实成功后执行，页面只读取缓存。

默认先查状态，未签才提交。关闭状态查询时，按提交回执判断，结果不明需到原站核实。测试连接只查询状态；未配置状态接口时只检查配置，不发送签到请求。配置了 Turnstile 时，提交前使用全局验证平台获取 token，可注入查询参数、JSON 或表单。站点图标从公开首页和常用图标路径获取。[完整配置示例与执行规则](docs/custom-http.md)

### AnyRouter 类站点

在「添加账号」或「更换凭据」中填写本人账号的以下信息：

| 配置 | 填写方式 | 用途 |
| --- | --- | --- |
| Cookie | `session=xxx`（也接受 `Cookie: session=xxx`） | 账号登录会话，只填写 session 这一项 |
| 站点用户 ID | 正整数，可从本站请求的 `New-Api-User` 请求头中获取 | 必填，必须与 Cookie 所属账号一致 |

每次签到先通过账号生效代理匿名访问站点的 `/login`，获取 `acw_tc`、`cdn_sec_tc` 等防护 Cookie，并计算支持的 `acw_sc__v2` 挑战。随后将防护 Cookie 与账号 session 合并，携带 `New-Api-User` 校验 `GET /api/user/self`，再向 `POST /api/user/sign_in` 提交 `{}`。仅当首选路由明确缺失或明确不接受 POST 时，才向 `/api/user/checkin` 提交一次空体 POST。

「测试连接」也会准备防护 Cookie，然后只读取资料和可选状态。防护 Cookie 按本次账号操作隔离，不持久保存或跨账号复用。未知的 ACW 算法及需要浏览器的防护仍会提示「需要交互验证」。执行详情显示失败路径、HTTP 状态及是否已经提交签到；提交后遇到验证页不会自动重发 POST。

升级后，原访问令牌账号需通过「更换凭据」填写 Cookie 和用户 ID。已有 Cookie 账号若未填写用户 ID，请在「编辑账号」中补齐；已核实的 ID 会预填供确认。已有记录和账号身份绑定保留。

如果站点提供每日状态 GET，在「编辑站点」开启「启用签到状态查询」，填写路径和点分状态字段，例如 `data.checked`。服务会在提交前查询、提交后核对。查询参数支持 `{date}`，跨日核对可填写返回业务日期的字段。默认从提交回执的 `data.reward` 读取奖励，也可改用站点自己的数字或文本字段。

Cookie 首选接口返回 `success=true`、消息为空且缺少奖励时，当日任务记为「已核实」，新增签到数为零。明确新签但缺少奖励值时，若同一次操作取得完整的前后余额与累计用量，执行记录会标注美元估算值。同期充值等入账也可能计入估算。账号余额优先按站点公布的比例换算，缺少比例时按 500,000 quota/USD，账号总览会注明换算来源。[AnyRouter 接入设计](docs/anyrouter-design.md) · [anyrouter-check-in](https://github.com/millylee/anyrouter-check-in) · [Octopus Plus](https://github.com/suprelory/octopus-plus)

### AgentRouter 类站点

选择「AgentRouter」，为每个账号填写本地显示名称、登录用户名或邮箱、密码。点击「登录并签到」或计划到期时，服务按账号和站点当地日期去重，登记本次提交后登录一次。登录本身可能发放当日额度。即使保有昨日会话，首次签到也直接登录。有可用会话时，登录后再核对本人当日日志。保存凭据、打开账号总览、点击「测试会话」和核对历史均只使用本地信息或已有会话。

执行记录显示确认来源。有效登录回执中的布尔值 `data.checked_in: true` 可确认当日已签。日志显示登录前已签时标为「已签到」。标志为 `false`、缺失或类型异常时，执行记录会说明原因，后续只读核对。日志或余额接口暂时不可用时保留有效的登录回执，签到奖励显示「—」。若站点明确拒绝密码，可在「更换凭据」中更新后手动重试。

余额按站点公布的比例换算为美元，缺少有效比例时使用每美元 500,000 quota。读取失败时，账号总览会标明上次可信余额、读取时间和失败原因。[AgentRouter 接入设计](docs/agentrouter-design.md) · [协议参考源码](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/agentrouter.go)

### 代理配置

在「全局设置 → 代理配置」点击「添加代理」，为一个节点填写名称和地址。支持 `http://`、`https://`、`socks5://` 和 `socks5h://`。例如，带认证的地址可写为 `socks5h://user:password@proxy.example.com:1080`。保存后，页面仅显示去除凭据的地址和认证状态。编辑时地址留空可保留原地址及凭据。

在添加或编辑弹框里点击「测试代理」，可验证节点能否访问自定义 HTTP/HTTPS 目标，查看响应状态和耗时。目标默认是 Cloudflare Trace，也可填入实际站点的公开接口。编辑时留空地址会测试已保存的节点，输入替换地址会测试草稿，点击保存后才会更新配置。

代理列表显示最近观测到的出口 IP 和地区。打开设置页时会通过节点向 IP.SB 查询，失败时尝试 Cloudflare Trace。成功结果缓存 24 小时，失败后 15 分钟再自动尝试，也可点击「刷新位置」。点击引用账号数可按站点查看「账号指定」与「继承站点」的账号，以及将该代理设为默认值的站点。

在站点设置中选择默认代理，或选择「默认网络」沿用服务的网络配置。账号默认继承站点，也可以在账号设置中指定另一条代理。签到、结果核对、连接测试、会话刷新和余额查询使用账号当前生效的节点，站点图标使用站点的节点。更换代理地址后，引用它的站点和账号从下一次操作起使用新地址。

SOCKS5 由 SignPlex 解析目标站点域名，SOCKS5H 将域名交给代理解析。对于站点声明的外域图标，服务会先解析并校验公网 IP，再通过选定代理连接该 IP。代理连接失败时，操作会报告错误。

从代理池版本升级时，每个节点自动转为一条代理配置。最早保存且仍在池中的节点沿用原名称，已有站点和账号引用指向它。其余节点按原名称加序号保存，可在设置中重新选择。

## 部署配置

| 环境变量 | 用途 | 默认值 |
| --- | --- | --- |
| `SIGNPLEX_LISTEN` | Web 监听地址 | `127.0.0.1:8080` |
| `SIGNPLEX_ADMIN_TOKEN` | 独立的面板管理令牌。非回环监听、反向代理访问时设置 | 本机直连可免登录 |
| `SIGNPLEX_DATA_DIR` | 数据目录 | 系统用户配置目录下的 `SignPlex` |
| `SIGNPLEX_KEY_FILE` | 主密钥位置 | 数据目录中的 `master.key` |
| `SIGNPLEX_LOG_LEVEL` | 结构化日志级别 | `WARN` |

远程部署时设置管理令牌并通过 HTTPS 反向代理访问面板，代理保留原始 Host。登录后浏览器使用 HttpOnly 会话 Cookie。远端站点的访问令牌、刷新令牌、账号密码和派生会话均使用 AES-GCM 加密保存在本机 SQLite，管理接口仅返回凭据状态。自托管目标使用 `http://` 时，在站点表单中显式允许明文传输。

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
