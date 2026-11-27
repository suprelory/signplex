# SignPlex 初版详细设计

## 1. 交付范围与使用方式

SignPlex 是个人或小团队自托管的签到工具。初版适配具备下文 HTTP 接口的 new-api 实例，通过站点签发的控制台个人访问令牌（PAT）执行每日签到。一次安装可以管理多个站点，每个站点可以绑定多个账号。

操作时先建站点，填写服务地址、站点时区和默认计划。随后在该站点下添加账号，每个账号单独填写 PAT、设置启停状态，也可以覆盖默认计划。操作员可以运行到期任务、立即执行一个账号、执行某个站点的全部启用账号，以及查看每个账号的当日结果和历史尝试。

例如，“主站”下有“工作”和“个人”两个账号。一次站点运行可以返回“工作已领取 1200 quota，个人令牌过期”。更新“个人”的 PAT 后可单独重跑该账号。“工作”的凭据、领取记录和下次执行时间保持独立。站点结果由账号结果汇总，允许部分完成。

首版核心以 CLI 交付。管理面板采用同一套服务接口，可作为第二交付步骤。无人值守执行完全通过 HTTP 完成。实例要求浏览器登录或交互验证时，任务记录原因并结束本次自动执行。

## 2. 技术栈与运行结构

| 领域 | 初版选择 | 用法 |
| --- | --- | --- |
| Go 与 HTTP | Go 1.26.x，`net/http`、`context`、`encoding/json` | 复用连接池，按请求注入当前账号的 PAT，用有类型的结构体解析 new-api 响应 |
| 数据 | `database/sql`、`modernc.org/sqlite` | 单实例 SQLite，WAL、外键、短事务、带版本号的 SQL 迁移 |
| 调度 | `github.com/robfig/cron/v3` | 解析五字段 cron，按 IANA 时区计算到期时间，执行状态保存在数据库 |
| 管理面板 | chi v5、React 19、TypeScript、Vite、pnpm | chi 提供管理 API。前端在构建阶段产出静态文件，经 `go:embed` 随 Go 程序发布 |
| 日志与测试 | `log/slog`、`testing`、`net/http/httptest` | 以站点、账号和任务 ID 关联日志。用本地 HTTP 测试服务和临时文件数据库验证执行行为 |

`signplex run --due` 适合系统定时器定期唤醒，完成到期任务后退出。`signplex serve` 适合需要管理面板的常驻部署，由同一进程调度任务。一套部署选择一个常规定时入口，手动与定时触发共用数据库认领逻辑。发布构建固定 Go 补丁版本，可从 1.26.10 起步。容器携带 CA 证书和时区数据，SQLite 数据目录使用持久卷。

```mermaid
flowchart LR
    CLI["CLI"] --> Service["站点、账号与任务服务"]
    Web["可选管理面板"] --> API["chi 管理 API"]
    API --> Service
    Clock["到期计划"] --> Service
    Service --> DB[("SQLite")]
    Service --> Runner["账号任务执行器"]
    Runner --> DB
    Runner --> Adapter["new-api HTTP 客户端"]
    Adapter --> Remote["配置的站点"]
```

建议的代码边界如下。站点批量操作先选出账号，再逐个调用同一个账号执行入口。适配器负责解释远端响应，任务执行器负责事务、重试和状态转换。

| 路径 | 职责 |
| --- | --- |
| `cmd/signplex/` | 参数、依赖装配、进程生命周期和 CLI 输出 |
| `internal/service/` | 管理站点与账号，校验归属和配置变更，提供 CLI 与管理 API 共享的操作 |
| `internal/checkin/`、`internal/schedule/` | 建立每日任务、认领、执行、核对和到期计算 |
| `internal/newapi/` | 读取站点能力、读取账号签到状态、提交签到，返回有类型的结果 |
| `internal/store/`、`internal/secret/` | SQL、迁移、凭据加解密和按站点计算的凭据指纹 |
| `internal/api/`、`web/` | 可选管理 API、前端和静态资源 |

## 3. 站点、账号与每日任务

关系为 **站点 1 对多账号，账号 1 对多每日任务，每日任务 1 对多尝试**。

| 实体 | 归属和规则 |
| --- | --- |
| 站点 | 共享规范化后的 base URL、IANA 时区、默认 cron 和启停开关。同一站点地址只建一次，可保留部署子路径 |
| 账号 | 必须属于一个站点。名称在站内唯一，跨站可以重名。每个账号拥有独立密文、启停开关、计划覆盖和下次到期时间 |
| 每日任务 | 由账号 ID 和站点业务日期唯一确定。手动、批量、定时和重试都引用同一条记录。任务通过账号关联站点 |
| 尝试 | 记录某次查状态、提交或核对的起止时间、HTTP 状态和脱敏结果。界面可以解释一次任务为何经过多次请求 |

账号 ID 是本地稳定标识。令牌轮换不会改变它。站内凭据指纹可以发现把同一 PAT 重复录入两个账号的情况。签到接口不返回远端用户 ID，因此仅凭签到权限无法识别“两个不同 PAT 属于同一个远端用户”。录入和轮换时由操作员确认账号归属，站点仍按其远端用户和日期执行唯一约束。

### SQLite 初始结构

以下 DDL 给出核心列、归属关系和约束。时间戳统一为 UTC Unix 秒，`target_day`、`remote_day` 使用 `YYYY-MM-DD`。名称、时区、URL 和 cron 在写库前校验。数据库连接统一启用外键和 busy timeout，文件库初始化时启用 WAL。

```sql
CREATE TABLE sites (
    id            TEXT PRIMARY KEY NOT NULL,
    name          TEXT NOT NULL,
    kind          TEXT NOT NULL DEFAULT 'new-api' CHECK (kind = 'new-api'),
    base_url      TEXT NOT NULL UNIQUE,
    timezone      TEXT NOT NULL,
    default_cron  TEXT NOT NULL,
    enabled       INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1))
);

CREATE TABLE accounts (
    id                 TEXT PRIMARY KEY NOT NULL,
    site_id            TEXT NOT NULL REFERENCES sites(id) ON DELETE RESTRICT,
    name               TEXT NOT NULL,
    token_box          BLOB NOT NULL,
    token_fingerprint  BLOB NOT NULL,
    credential_version INTEGER NOT NULL DEFAULT 1,
    cron_override      TEXT,
    enabled            INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    next_due_at        INTEGER,
    UNIQUE (site_id, name),
    UNIQUE (site_id, token_fingerprint)
);

CREATE TABLE runs (
    id             INTEGER PRIMARY KEY,
    account_id     TEXT NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
    target_day     TEXT NOT NULL,
    timezone       TEXT NOT NULL,
    first_trigger  TEXT NOT NULL CHECK (first_trigger IN ('scheduled', 'manual')),
    state          TEXT NOT NULL CHECK (state IN (
        'pending', 'checking', 'submitting', 'verifying', 'signed',
        'already_signed', 'confirmed', 'needs_action', 'failed', 'unknown', 'expired'
    )),
    reason         TEXT,
    remote_day     TEXT,
    reward_quota   INTEGER,
    next_try_at    INTEGER,
    lease_id       TEXT,
    lease_until    INTEGER,
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    CHECK ((lease_id IS NULL) = (lease_until IS NULL)),
    UNIQUE (account_id, target_day)
);

CREATE TABLE attempts (
    id                 INTEGER PRIMARY KEY,
    run_id             INTEGER NOT NULL REFERENCES runs(id) ON DELETE RESTRICT,
    step               TEXT NOT NULL CHECK (step IN ('status', 'submit', 'verify')),
    credential_version INTEGER NOT NULL,
    started_at         INTEGER NOT NULL,
    finished_at        INTEGER,
    http_status        INTEGER,
    result_code        TEXT
);

CREATE INDEX accounts_due ON accounts(next_due_at) WHERE enabled = 1;
CREATE INDEX runs_due ON runs(state, next_try_at);
CREATE INDEX attempts_by_run ON attempts(run_id, id);
```

应用生成站点和账号 ID。基础地址按协议、主机、有效端口和路径前缀规范化，拒绝内嵌凭据、查询串和片段。拼接 API 路径时保留前缀，例如 `https://example.org/gateway` 对应 `/gateway/api/status`。账号建档后固定归属。已有账号的站点迁往新地址时建立新站点记录，逐账号重新绑定凭据。旧记录继续关联原站点，已有 PAT 只会发往原目的地。

站点停用会暂停其全部账号。账号停用只影响该账号。日常移除使用停用，以便继续查询历史。凭据版本在轮换时递增。提交前重新检查站点和账号仍启用、版本仍一致。正在途中的请求以核对后的远端结果结算。

## 4. new-api HTTP 契约

基线为本地 `D:\Projects\new-api` 的提交 `50a9767024d11560558c1958ba6491e2c138eabd`。账号凭据使用控制台 PAT。查询需要 `wallet:read`，提交需要 `wallet:write`，通过 `Authorization: Bearer <PAT>` 传递。创建或测试账号只执行只读请求，写权限以实际提交时的站点鉴权结果为准。[认证实现][auth] · [路由权限][scopes]

| 顺序 | 调用 | 解析与决策 |
| --- | --- | --- |
| 1 | `GET /api/status`，不带账号凭据 | 验证 `success` 并读取 `data.checkin_enabled`、`data.turnstile_check`。同一站点在一次批次内共享这两个公开开关。签到关闭记为 `needs_action / feature_disabled` |
| 2 | `GET /api/user/checkin?month=YYYY-MM`，带当前账号 PAT | 月份取目标日所在月。读取 `data.stats.checked_in_today` 和 `data.stats.records[]`。按 `checkin_date` 查找目标日记录，有记录即完成。未签且开启 Turnstile 时记为 `needs_action / interaction_required` |
| 3 | `POST /api/user/checkin`，带同一账号 PAT，无请求体 | 在仍为目标日、查询明确未签且无需交互时发送。校验 `success=true`、`data.checkin_date` 及整数 `data.quota_awarded`，按原始 quota 单位入库 |

站点自身使用服务器当地日期定义“今天”，远端唯一键是 `(user_id, checkin_date)`。SignPlex 需要显式配置站点时区，调度机时区仅影响日志展示。若查询显示今天已签而目标日记录缺失，或回执日期与目标日不同，保存实际日期和 `date_mismatch` 原因，转入核对。已过去日期只查询对应月份的记录。[站点开关][flags] · [签到路由][routes] · [响应结构][controller] · [日期和记录][model]

HTTP 200 也可能携带 `success=false`。先检查 HTTP 状态和 JSON 类型，再检查业务字段，布尔字段缺失不能按 `false` 处理。识别重复签到优先使用精确的 `message_key = "Already checked in today"`，兼容同值的 `message`，再对照目标日记录。余额差额、页面文本片段、重定向到登录页均不足以确认签到。奖励值 0 是有效值，未知奖励保存为 NULL。[错误响应][errors] · [交互验证][turnstile]

## 5. 调度、认领与崩溃恢复

### 到期与手动触发

1. 账号有效计划取 `cron_override`，为空时继承站点 `default_cron`。cron 接受“分 时 日 月 星期”五字段，时区来自站点配置。每个账号单独持久化 `next_due_at`。新建、启用或改计划时从当前时刻计算下次到期，可用“立即执行”处理今天。
2. 定时器扫描启用站点下的到期账号。按站点时区确定今天，检查今天是否已有计划时点到达。在同一短事务内插入或取得 `(account_id, target_day)` 对应任务，并将下次到期推进到当前时刻之后。停机多天只补今天已到期的计划。修改站点时区或默认计划时，同一事务内重算受影响账号的到期时间，历史任务保留原时区快照。
3. 手动运行一个账号时，复用上述建任务操作，保留原计划。站点批量运行按启用账号逐个建任务。已完成任务直接返回已有结果，当天出现多个 cron 时点也只产生一条每日任务。
4. 调度入口还会处理到时重试和待核对任务，所以单次 CLI 部署建议系统定时器每分钟唤醒一次。常驻模式重启时执行同样的到期扫描。默认每个执行进程同站串行，不同站点最多同时处理 4 个。一个账号失败后继续处理同站其他账号。

### 任务认领和写入边界

- 建任务用 `INSERT ... ON CONFLICT(account_id, target_day) DO NOTHING` 后读取任务 ID。工作进程用带原状态、到期时间条件的 `UPDATE` 领取任务并写入随机 `lease_id` 和到期秒数。仅影响一行时才开始执行。阶段推进和结果写回都校验同一租约。建议单次 HTTP 请求超时 15 秒，租约 90 秒，每步开始前续租。
- 读取远端状态前将任务改为 `checking`。准备 POST 时，在一个事务中复核账号启用状态、凭据版本和目标日期，把任务改为 `submitting` 并创建 `submit` 尝试，再提交事务、发送请求。网络等待期间释放 SQLite 事务。收到回执后用同一事务完成尝试和任务结果写入。
- 租约过期后，`checking` 可以重新做只读检查。`submitting` 统一进入 `verifying`。这包含“已写入提交标记、进程尚未发送就退出”和“站点已入账、回执尚未落库”两种情况。新进程无法区分时只查目标日期记录。旧进程失去租约后停止推进任务。
- 事务约束解决本地多个入口重复建任务的问题。SQLite 与远端站点之间没有共同事务，最终完成依据是站点回执或对应日期记录。若一直无法取得证据，当天可能漏签，记录为待确认并保留所有尝试。

### 结果状态

| 状态 | 含义及下一步 |
| --- | --- |
| `pending`、`checking` | 等待执行或正在读取。只读步骤的临时故障可延后重试 |
| `submitting`、`verifying` | 已持久化提交意图或正在核对结果。进入核对后只读目标月份的记录 |
| `signed` | 收到本次提交成功回执，远端日期与目标日一致，保存回执 quota |
| `already_signed` | 提交前已查到目标日记录，或站点明确回复重复签到并经记录核实。若记录含奖励可展示其原始额度 |
| `confirmed` | 提交结果一度不确定，后来读到目标日记录。该日已完成，无法判断由哪次操作领取 |
| `needs_action` | 凭据失效、权限不足、功能关闭、交互验证或账号停用。修复后可在同一天手动恢复。恢复先执行只读检查 |
| `failed` | 提交前出现确定的协议错误或读操作重试耗尽。修复后允许同日重新检查 |
| `unknown` | 有潜在写入、日期冲突或回执不足，核对仍不能确定。保留人工触发的只读核对入口 |
| `expired` | 仍未进入提交阶段，目标日已过去。迟到的核对仍可读取历史月份，历史任务不会补发 POST |

按日汇总时，每个任务只计一次，完成数为 `signed`、`already_signed` 和 `confirmed` 三种状态的任务数之和。CLI 当前批次另行区分“本次领取”“复用已完成任务”“核对已签”和异常账号。“本次领取额度”只累计本次执行实际推进到 `signed` 的回执。再次运行同一批账号时，之前的成功记录仍可见，本次新增额度为 0。

手动重跑的入口按现有状态分派。完成态直接返回，运行中的任务返回同一 ID。可确认尚未产生远端写入的 `failed` 或 `needs_action` 才能恢复到 `pending`。结果不确定时，手动操作进入只读核对。任务所属日期已过去后，所有入口只允许核对。

### 错误与重试

| 情况 | 处理 |
| --- | --- |
| 查询超时、网络失败、5xx 或 429 | 读请求默认最多尝试 3 次，可在 1 分钟、5 分钟后重试。429 带有效 `Retry-After` 时至少等待该时长。将下次时间写入数据库，跨进程重启仍有效 |
| 明确的 401、应用层权限拒绝 | 区分 `auth_invalid` 与 `scope_denied`，记录在当前账号。站点返回 `ACCESS_TOKEN_SCOPE_DENIED` 时提示检查所需权限 |
| 提交前发现 Turnstile，或提交被已知 Turnstile 校验明确拒绝 | 记为 `needs_action / interaction_required`。可以在用户自行处理后执行只读核对 |
| POST 后连接断开、5xx、未识别的响应、缺少关键成功字段 | 转 `verifying`，先查询目标月记录。核对最多尝试 3 次，找不到确定证据则转 `unknown`。传输层关闭自动重放和重定向 |
| 核对期间认证失败或凭据已轮换 | 保留原提交的凭据版本和写入不确定性。转 `unknown`，操作员确认仍为同一远端账号后可显式用当前凭据核对 |
| 跨午夜 | 未发送 POST 的旧日任务转 `expired`。有提交意图的任务继续按旧日查询，只有记录日期匹配才确认。新业务日单独建任务 |

失败或中断的尝试记录起止时间与原因。恢复时将失去租约的未结束尝试记为 `interrupted`。只读步骤与核对步骤分别按持久化的尝试记录计算重试次数。手动触发的操作仍记入同一任务的历史。

## 6. 配置与操作入口

### CLI

以下为拟定命令。示例中的 `S1`、`A1` 和 `R1` 分别代表创建后返回的站点、账号和任务 ID。命令默认读取同一数据目录，交互式添加或替换 PAT 时使用隐藏输入，自动化可以通过 `--token-stdin` 提供。

```text
signplex init
signplex site add --name 主站 --url https://newapi.example.org --timezone Asia/Shanghai --cron "15 8 * * *"
signplex account add --site S1 --name 工作
signplex account add --site S1 --name 个人 --cron "45 9 * * *"
signplex account list --site S1
signplex account test A1
signplex run --due
signplex run --site S1
signplex run --account A1
signplex account token set A1
signplex history --site S1 --day 2026-11-27
signplex verify R1
```

站点与账号均提供 `edit`、`enable`、`disable` 操作。`account test` 限于公开能力和当前账号签到状态查询。`verify` 只读远端记录，日期来自任务。CLI 支持 `--json` 输出站点总计及逐账号的 `account_id`、`run_id`、状态、原因、奖励和下次尝试时间。退出码 0 表示全部完成或没有到期任务，1 表示有未完成账号，2 表示参数、配置或数据库导致命令无法执行。

### 可选管理 API 和面板

| 操作 | 管理 API |
| --- | --- |
| 创建、列出、编辑、停启站点 | `POST /api/v1/sites`、`GET /api/v1/sites`、`PATCH /api/v1/sites/{siteID}` |
| 创建、列出、编辑站内账号 | `POST/GET /api/v1/sites/{siteID}/accounts`、`PATCH /api/v1/sites/{siteID}/accounts/{accountID}` |
| 轮换 PAT、测试账号连接 | 在账号资源下使用 `PUT .../credential`、`POST .../test` |
| 触发站点或账号签到 | `POST /api/v1/sites/{siteID}/runs`、`POST /api/v1/sites/{siteID}/accounts/{accountID}/runs` |
| 历史、单次尝试、结果核对 | `GET /api/v1/runs?site_id=...&account_id=...&day=...`、`GET /api/v1/runs/{runID}`、`POST /api/v1/runs/{runID}/verify` |

所有嵌套账号操作都按 `site_id + account_id` 查找，归属不符返回 404。新任务入队或恢复执行返回 202 和任务 ID。若已有当日任务，按其当前状态复用同一 ID，已完成时返回 200。站点批量触发返回逐账号任务引用。配置冲突返回 409，参数无效返回 400。站点返回的业务错误写入任务结果，调用方可以区分“管理 API 已接收”和“远端已签到”。

站点列表显示启用账号数及当日完成数。分母采用站点下当前启用的账号数，分子也限定在这些账号内。站点详情按账号列出计划、上次结果、下一次执行时间与操作入口。任务详情展示按时间排序的尝试。凭据字段在输入和更新时只写，管理 API 只返回是否已配置及凭据版本。

## 7. 凭据、部署与运维

- 每次请求从当前账号加载凭据，使用局部请求头。连接池可以共享，账号身份和认证头按请求隔离。公开能力请求不携带 PAT。带凭据的请求固定到该站点的规范化地址，对重定向返回协议错误，并限制响应体大小。
- PAT 采用 AES-256-GCM，加密时使用新随机 nonce，将站点 ID 和账号 ID 编入附加认证数据。密文封装包含格式版本和 nonce。由主密钥派生独立密钥计算站内 HMAC 指纹。凭据轮换在同一事务内更新密文、指纹和版本。
- `init` 只在首次初始化时生成主密钥，密钥保存到所有者可读的独立文件，也支持挂载已有密钥。数据库已有密文而密钥丢失或不匹配时终止解密并提示恢复备份。备份使用 SQLite 在线备份机制或停机一致性快照，并单独保存密钥。
- 部署参数保持在进程配置中，包括数据目录、密钥文件、日志级别和管理监听地址。站点及账号计划保存在 SQLite。默认以 HTTPS 连接远端，内网自托管使用明文 HTTP 时由操作员显式配置。
- 可选面板默认监听回环地址，管理 API 校验独立的管理凭据。对外访问通过 TLS 入口。面板读取的账号 DTO 与日志都只包含脱敏字段。结构化日志保留 `site_id`、`account_id`、`run_id`、步骤、结果和耗时，省去 Authorization、完整请求头和原始响应体。

## 8. 验收与交付顺序

| 验收场景 | 可观察结果 |
| --- | --- |
| 一站两账号、两站同名账号 | 每个测试站只收到属于它的凭据。同站两个账号各自生成当日任务。站内重复名称或相同 PAT 被拒绝，跨站重名可保存 |
| 一个账号成功、另一个 PAT 失效 | 一个 `signed`、一个 `needs_action`，批量结果逐项可见。修复失败账号只重跑该账号 |
| 手动、定时与两个进程同时触发同一账号 | 同一个业务日只有一个任务 ID。模拟正常站点只收到一笔 POST。其他账号能独立领取 |
| 已签、未签、奖励为 0 与 HTTP 200 业务失败 | 已签有记录时只查询，未签才提交。0 原样保存，错误回包不会计入成功 |
| 站点关闭签到或开启 Turnstile | 关闭时返回明确原因。开启验证时已签账号仍可确认，未签账号标记需要交互，站点收不到签到 POST |
| POST 已入账但响应丢失，或提交标记后进程退出 | 重启只做核对。查到目标日记录转 `confirmed`，持续查不到转 `unknown`。数据库事务不会跨越网络等待 |
| 月末跨日、站点时区不同、停机多日 | 查询正确目标月，未提交的历史日期过期，只补今天已到期的计划。日期冲突显示实际回执日期和核对原因 |
| 计划继承、停启与换密钥 | 改站点默认计划只改变继承时间规则的账号。账号停用后其他账号继续执行。轮换 PAT 保留既有任务和尝试 |
| 恢复备份与查看日志 | 使用数据库一致性备份和对应密钥可恢复账号。列表、历史、HTTP 日志和 CLI JSON 中均无可用 PAT |

交付分三步。第一步实现 SQLite、凭据管理和 CLI 配置，验证一站多账号的约束与隔离。第二步完成 new-api 客户端、每日任务、定时扫描、核对与恢复，以单次 CLI 运行完成首版验收。第三步按部署需要接入常驻模式和管理面板，复用同一套服务方法。开发期以 `httptest.Server` 与临时 SQLite 文件复现上述场景，实站联调选择授权账号，记录接口兼容情况和脱敏结果。

[auth]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/middleware/auth.go#L205
[scopes]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/middleware/access_token_routes.go#L103
[flags]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/controller/misc.go#L72
[routes]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/router/api-router.go#L145
[controller]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/controller/checkin.go#L14
[model]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/model/checkin.go#L41
[errors]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/common/gin.go#L279
[turnstile]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/middleware/turnstile-check.go#L15

