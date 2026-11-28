# SignPlex 初版详细设计

## 1. 交付范围与使用方式

SignPlex 是个人或小团队自托管的签到工具。初版适配具备下文 HTTP 接口的 New API 实例，使用站点签发的控制台访问令牌执行每日签到，支持带权限范围的个人访问令牌（PAT）和旧版 access_token。一次安装可以管理多个站点，每个站点可以绑定多个账号。

操作时先建站点，填写服务地址、站点时区和默认计划。随后在该站点下添加账号，每个账号单独填写 PAT、设置启停状态，也可以覆盖默认计划。操作员可以运行到期任务、立即执行一个账号、执行某个站点的全部启用账号，以及查看每个账号的当日结果和历史尝试。

例如，“主站”下有“工作”和“个人”两个账号。一次站点运行可以返回“工作已领取 $0.24，个人令牌过期”。更新“个人”的 PAT 后可单独重跑该账号。“工作”的凭据、领取记录和下次执行时间保持独立。站点结果由账号结果汇总，允许部分完成。

Web 管理面板是首版的操作入口，与调度器一起常驻于同一 Go 进程。无人值守签到通过 HTTP 完成。实例要求浏览器登录或交互验证时，任务记录原因并结束本次自动执行。

## 2. 技术栈与运行结构

| 领域 | 初版选择 | 用法 |
| --- | --- | --- |
| Go 与 HTTP | Go 1.26.x，`net/http`、`context`、`encoding/json` | 复用连接池，按请求注入当前账号的 PAT，用有类型的结构体解析 New API 响应 |
| 数据 | `database/sql`、`modernc.org/sqlite` | 单实例 SQLite，WAL、外键、短事务、带版本号的 SQL 迁移 |
| 调度 | `github.com/robfig/cron/v3` | 解析五字段 cron，按 IANA 时区计算到期时间，执行状态保存在数据库 |
| 管理面板 | chi v5、React 19、TypeScript、Vite、pnpm | chi 提供管理 API。前端在构建阶段产出静态文件，经 `go:embed` 随 Go 程序发布 |
| 日志与测试 | `log/slog`、`testing`、`net/http/httptest` | 以站点、账号和任务 ID 关联日志。用本地 HTTP 测试服务和临时文件数据库验证执行行为 |

运行 `signplex` 即可启动常驻服务、内嵌页面和每分钟一次的到期扫描。手动与定时触发共用数据库认领逻辑。发布构建固定 Go 补丁版本。容器携带 CA 证书和时区数据，SQLite 数据目录使用持久卷。

```mermaid
flowchart LR
    Web["Web 管理面板"] --> API["chi 管理 API"]
    API --> Service["站点、账号与任务服务"]
    Clock["到期计划"] --> Service
    Service --> DB[("SQLite")]
    Service --> Runner["账号任务执行器"]
    Runner --> DB
    Runner --> Adapter["New API HTTP 客户端"]
    Adapter --> Remote["配置的站点"]
```

建议的代码边界如下。站点批量操作先选出账号，再逐个调用同一个账号执行入口。适配器负责解释远端响应，任务执行器负责事务、重试和状态转换。

| 路径 | 职责 |
| --- | --- |
| `cmd/signplex/` | 启动、帮助、版本、依赖装配与进程生命周期 |
| `internal/service/` | 管理站点与账号，校验归属和配置变更 |
| `internal/checkin/`、`internal/schedule/` | 建立每日任务、认领、执行、核对和到期计算 |
| `internal/newapi/` | 读取站点能力、读取账号签到状态、提交签到，返回有类型的结果 |
| `internal/store/`、`internal/secret/` | SQL、迁移、凭据加解密和按站点计算的凭据指纹 |
| `internal/api/`、`web/` | 管理 API、访问控制、React 页面及嵌入的静态资源 |

## 3. 站点、账号与每日任务

关系为 **站点 1 对多账号，账号 1 对多每日任务，每日任务 1 对多尝试**。

| 实体 | 归属和规则 |
| --- | --- |
| 站点 | 共享规范化后的 base URL、IANA 时区、默认 cron、随机延迟窗口和启停开关。同一站点地址只建一次，可保留部署子路径 |
| 账号 | 必须属于一个站点。名称在站内唯一，跨站可以重名。每个账号拥有独立密文、启停开关、计划覆盖和下次到期时间 |
| 每日任务 | 由账号 ID 和站点业务日期唯一确定。手动、批量、定时和重试都引用同一条记录。任务通过账号关联站点 |
| 尝试 | 记录某次查状态、提交或核对的起止时间、HTTP 状态和脱敏结果。界面可以解释一次任务为何经过多次请求 |

账号 ID 是本地稳定标识。令牌轮换不会改变它。站内凭据指纹可以发现把同一 PAT 重复录入两个账号的情况。签到接口不返回远端用户 ID，因此仅凭签到权限无法识别“两个不同 PAT 属于同一个远端用户”。录入和轮换时由操作员确认账号归属，站点仍按其远端用户和日期执行唯一约束。

### SQLite 初始结构

以下 DDL 给出核心列、归属关系和约束。时间戳统一为 UTC Unix 秒，`target_day`、`remote_day` 使用 `YYYY-MM-DD`。名称、时区、URL 和 cron 在写库前校验。数据库连接统一启用外键和 busy timeout，文件库初始化时启用 WAL。

```sql
CREATE TABLE proxies (
    id TEXT PRIMARY KEY NOT NULL,
    name TEXT NOT NULL UNIQUE,
    revision INTEGER NOT NULL DEFAULT 1,
    address TEXT NOT NULL,
    authenticated INTEGER NOT NULL CHECK (authenticated IN (0, 1)),
    endpoint_box BLOB NOT NULL
);

CREATE TABLE sites (
    id            TEXT PRIMARY KEY NOT NULL,
    name          TEXT NOT NULL,
    kind          TEXT NOT NULL DEFAULT 'new-api' CHECK (kind = 'new-api'),
    base_url      TEXT NOT NULL UNIQUE,
    timezone      TEXT NOT NULL,
    default_cron  TEXT NOT NULL,
    random_delay_minutes INTEGER NOT NULL DEFAULT 0 CHECK (random_delay_minutes >= 0),
    proxy_id      TEXT REFERENCES proxies(id) ON DELETE RESTRICT,
    enabled       INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1))
);

CREATE TABLE accounts (
    id                 TEXT PRIMARY KEY NOT NULL,
    site_id            TEXT NOT NULL REFERENCES sites(id) ON DELETE RESTRICT,
    name               TEXT NOT NULL,
    token_box          BLOB NOT NULL,
    token_fingerprint  BLOB NOT NULL,
    remote_user_id     INTEGER CHECK (remote_user_id > 0),
    proxy_id           TEXT REFERENCES proxies(id) ON DELETE RESTRICT,
    credential_version INTEGER NOT NULL DEFAULT 1,
    cron_override      TEXT,
    enabled            INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    next_scheduled_at  INTEGER,
    next_due_at        INTEGER,
    last_run_at        INTEGER,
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

站点停用会暂停其全部账号。账号停用只影响该账号。日常移除使用停用，以便继续查询历史。轮换令牌或更改站点用户 ID 时递增凭据版本。提交前重新检查站点和账号仍启用、版本仍一致。正在途中的请求以核对后的远端结果结算。

## 4. New API HTTP 契约

官方月度接口以 New API 提交 `50a9767024d11560558c1958ba6491e2c138eabd` 为准。适配器同时支持部分二开站点使用的当日签到协议。[New API 官方源码](https://github.com/QuantumNous/new-api)

账号凭据使用控制台 PAT，通过 `Authorization: Bearer <PAT>` 传递。查询签到记录需要 `wallet:read`，提交签到需要 `wallet:write`，查看账号余额另需 `profile:read`。创建或测试账号只执行只读请求，写权限以实际提交时的站点鉴权结果为准。[认证实现][auth] · [路由权限][scopes]

旧版控制台的 `access_token` 同样通过 Bearer 传递。对要求核对用户 ID 的站点（如 v0.13.2），在账号上填写目标站点的数字用户 ID。连接测试、查询余额、签到及结果核对都会为该账号附加 `New-Api-User` 请求头。用户 ID 留空时只使用 Bearer。[旧版鉴权](https://github.com/QuantumNous/new-api/blob/v0.13.2/middleware/auth.go#L95-L122)

| 顺序 | 调用 | 解析与决策 |
| --- | --- | --- |
| 1 | `GET /api/status`，不带账号凭据 | 验证 `success` 并读取 `data.checkin_enabled`、`data.turnstile_check`。同一站点在一次批次内共享这两个公开开关。签到关闭记为 `needs_action / feature_disabled` |
| 2 | `GET /api/user/checkin?month=YYYY-MM`，带当前账号凭据 | 月份取目标日所在月。官方结构按 `data.stats.records[].checkin_date` 匹配目标日，并读取 `data.stats.checked_in_today`。二开结构读取布尔值 `data.checked_in`。两种结构并存时校验当日状态一致 |
| 3 | 可选的 `GET /api/user/checkin` | 当日月度请求返回业务成功，但缺少两种已知状态字段时尝试一次。已识别字段残缺、类型错误、状态冲突、非 JSON、鉴权及限流错误直接结束本次查询 |
| 4 | `POST /api/user/checkin`，带同一账号凭据，无请求体 | 当天明确未签且无需交互时发送。带有效 `data.checkin_date` 和整数 `data.quota_awarded` 的成功回执按目标日结算。只有 `data.quota` 的成功回执先持久化，再通过 GET 核实。使用当日协议时允许省略奖励 |

当日协议要求查询开始和结束都处于任务目标日，以任务保存的站点时区为准。无日期的提交回执也需满足这一条件，才能把奖励归到该日。跨日只按月查询并采信带目标日期的记录。官方结构声称已签却缺少目标日记录，或提交回执日期与目标日不同，都会记录日期异常并转入核对。[站点开关][flags] · [签到路由][routes] · [响应结构][controller] · [日期和记录][model]

无日期回执的受理标记与可选整数奖励在同一事务保存。核实成功前，执行记录和批次统计只显示已确认的奖励。重启后继续只读核对。初查已签与明确重复签到记为 `already_signed`，有效成功回执经核实记为 `signed`，回执丢失后查到已签记为 `confirmed`。状态 GET 中的 `data.quota` 不用于计算奖励或账号余额。执行详情及测试连接仅使用固定接口路径、HTTP 状态、预定义字段名和 JSON 类型描述异常。

HTTP 200 也可能携带 `success=false`。先检查 HTTP 状态和 JSON 类型，再检查业务字段，布尔字段缺失不能按 `false` 处理。识别重复签到优先使用精确的 `message_key = "Already checked in today"`，兼容同值的 `message`，再对照目标日记录。余额差额、页面文本片段、重定向到登录页均不足以确认签到。奖励值 0 是有效值，未知奖励保存为 NULL。[错误响应][errors] · [交互验证][turnstile]

## 5. 调度、认领与崩溃恢复

### 到期与手动触发

1. 账号有效计划取 `cron_override`，为空时继承站点 `default_cron`。cron 接受“分 时 日 月 星期”五字段，时区来自站点配置。每次排期按账号独立、均匀抽取 `0..random_delay_minutes` 的整分钟延迟，含两端。基础时点 `next_scheduled_at` 和实际到期时间 `next_due_at` 一起持久化。窗口默认为 0。仅改变窗口时以原基础时点重新抽取，修改站点时区或生效的 cron 时从当前时刻重排。
2. 定时器扫描启用站点下实际到期的账号。在同一短事务内插入或取得 `(account_id, target_day)` 对应任务，并从当前时刻之后的下一个 cron 时点排期。跨午夜的延迟按实际到期的站点当地日期签到。若已错过之前日期的任务，则从今天的首个计划时点恢复，抽取后的时间尚未到达时保存该时间，已到则补当日任务。
3. 手动运行一个账号时，复用上述建任务操作，保留原计划。站点批量运行按启用账号逐个建任务。已完成任务直接返回已有结果，当天出现多个 cron 时点也只产生一条每日任务。
4. 服务启动后立即扫描到期、待重试和待核对任务，之后每分钟扫描一次。同一调度器串行处理扫描批次。每批次内同站串行，不同站点最多同时处理 4 个。一个账号失败后继续处理同站其他账号。

### 任务认领和写入边界

- 建任务用 `INSERT ... ON CONFLICT(account_id, target_day) DO NOTHING` 后读取任务 ID。工作进程用带原状态、到期时间条件的 `UPDATE` 领取任务并写入随机 `lease_id` 和到期秒数。仅影响一行时才开始执行。阶段推进和结果写回都校验同一租约。建议单次 HTTP 请求超时 15 秒，租约 90 秒，每步开始前续租。
- 读取远端状态前将任务改为 `checking`。准备 POST 时，在一个事务中复核账号启用状态、凭据版本和目标日期，把任务改为 `submitting` 并创建 `submit` 尝试，再提交事务、发送请求。网络等待期间释放 SQLite 事务。收到回执后用同一事务完成尝试和任务结果写入。
- 租约过期后，`checking` 可以重新做只读检查。`submitting` 统一进入 `verifying`。这包含“已写入提交标记、进程尚未发送就退出”和“站点已入账、回执尚未落库”两种情况。新进程无法区分时只查目标日期记录。旧进程失去租约后停止推进任务。
- 事务约束解决本地多个入口重复建任务的问题。SQLite 与远端站点之间没有共同事务，最终完成依据是站点回执或对应日期记录。若一直无法取得证据，当天可能漏签，记录为待确认并保留所有尝试。

### 结果状态

| 状态 | 含义及下一步 |
| --- | --- |
| `pending`、`checking` | 等待执行或正在读取。只读步骤的临时故障可延后重试 |
| `submitting`、`verifying` | 已持久化提交意图或正在核对结果。进入核对后只读目标日状态 |
| `signed` | 本次成功回执含匹配的业务日期，或无日期成功回执已由目标日签到状态核实。保存可用的奖励 |
| `already_signed` | 提交前已查到目标日记录，或站点明确回复重复签到并经记录核实。若记录含奖励，按站点比例展示当日美元金额 |
| `confirmed` | 提交结果一度不确定，后来读到目标日记录。该日已完成，无法判断由哪次操作领取 |
| `needs_action` | 凭据失效、权限不足、功能关闭、交互验证或账号停用。修复后可在同一天手动恢复。恢复先执行只读检查 |
| `failed` | 提交前出现确定的协议错误或读操作重试耗尽。修复后允许同日重新检查 |
| `unknown` | 有潜在写入、日期冲突或回执不足，核对仍不能确定。保留人工触发的只读核对入口 |
| `expired` | 仍未进入提交阶段，目标日已过去。迟到的核对仍可读取历史月份，历史任务不会补发 POST |

按日汇总时，每个任务只计一次，完成数为 `signed`、`already_signed` 和 `confirmed` 三种状态的任务数之和。面板的“本次新领”只累计本批次实际推进到 `signed` 的回执。再次运行同一批账号时，之前的成功记录仍可见，本次新增额度为 0。

手动重跑的入口按现有状态分派。完成态直接返回，运行中的任务返回同一 ID。可确认尚未产生远端写入的 `failed` 或 `needs_action` 才能恢复到 `pending`。结果不确定时，手动操作进入只读核对。任务所属日期已过去后，所有入口只允许核对。

### 错误与重试

| 情况 | 处理 |
| --- | --- |
| 查询超时、网络失败、5xx 或 429 | 读请求默认最多尝试 3 次，可在 1 分钟、5 分钟后重试。429 带有效 `Retry-After` 时至少等待该时长。将下次时间写入数据库，跨进程重启仍有效 |
| 明确的 401、应用层权限拒绝 | 对旧版明确报告的用户 ID 缺失、格式错误或身份不匹配分别提示填写或核对站点用户 ID。其他 401 记为 `auth_invalid`。站点返回 `ACCESS_TOKEN_SCOPE_DENIED` 时提示检查所需权限 |
| 提交前发现 Turnstile，或提交被已知 Turnstile 校验明确拒绝 | 已启用平台时按[验证平台方案](verification-platforms-design.md)求解并提交；没有可用平台或无法处理时记需处理，可以在用户自行完成后只读核对 |
| POST 后连接断开、5xx、未识别的响应、缺少关键成功字段 | 转 `verifying`，先查询目标月记录。核对最多尝试 3 次，找不到确定证据则转 `unknown`。传输层关闭自动重放和重定向 |
| 核对期间认证失败或凭据已轮换 | 保留原提交的凭据版本和写入不确定性。转 `unknown`，操作员确认仍为同一远端账号后可显式用当前凭据核对 |
| 跨午夜 | 未发送 POST 的旧日任务转 `expired`。有提交意图的任务继续按旧日查询，只有记录日期匹配才确认。新业务日单独建任务 |

失败或中断的尝试记录起止时间与原因。恢复时将失去租约的未结束尝试记为 `interrupted`。只读步骤与核对步骤分别按持久化的尝试记录计算重试次数。手动触发的操作仍记入同一任务的历史。

## 6. 配置与操作入口

### Web 工作区

默认运行 `signplex` 启动 HTTP 服务与调度器，首次启动自动初始化。命令行保留 `help` 与 `version`。

| 页面 | 操作与数据 |
| --- | --- |
| 签到总览 | 显示接入站点、启用账号及今日已签数。七日活动图按各站点当地日期统计每日任务，右侧按到期时间列出最近三个账号。首次使用可直接创建站点 |
| 站点与账号 | 从站点列表进入详情，管理站点默认计划、时区和启停。在站内添加账号、替换 PAT、测试连接，或按单个账号、整个站点执行签到 |
| 账号总览 | 跨站点查看账号的今日状态、美元余额及按站点时区显示的最近和下次运行时间，可直接签到。下次运行时间下方显示生效的计划及来源，点击可编辑每天定时、五字段 Cron 或恢复继承。暂停的账号仍可编辑计划，站点默认计划从站点详情编辑 |
| 执行记录 | 按站点、账号及业务日期筛选、分页。任务详情显示各次查询、提交与核对的结果，提供手动只读核对入口 |
| 全局设置 | 设置全局 User-Agent，管理代理配置。每条配置保存一个 HTTP、HTTPS、SOCKS5 或 SOCKS5H 节点，可单独改名或替换完整地址 |

桌面使用侧栏导航，手机使用底部导航。各页面共享同源管理会话。页面加载、操作失败、空列表和批量部分成功均展示对应状态。页面打开时定期刷新，手动操作完成后重新获取数据。

### 管理 API

| 操作 | 管理 API |
| --- | --- |
| 查询管理会话、登录、退出 | `GET/POST/DELETE /api/v1/session` |
| 获取工作区总览 | `GET /api/v1/overview`，含站点、站内账号、当天状态、七日统计及代理列表 `proxies` |
| 读取、保存全局设置 | `GET/PUT /api/v1/settings`，字段为 `user_agent`，返回当前生效值 |
| 管理代理配置 | `GET/POST /api/v1/proxies`、`PUT/DELETE /api/v1/proxies/{proxyID}`。创建时提交 `name` 和一个完整的 `url`。编辑时提交名称，省略 `url` 保留原地址及凭据，可附上 `revision` 防止覆盖并发修改。版本冲突、重名或删除仍在使用的代理返回 409 |
| 测试代理、刷新出口位置 | `POST /api/v1/proxies/test` 支持草稿地址或已保存节点，可指定 HTTP/HTTPS 测试目标。`POST /api/v1/proxies/{proxyID}/location/refresh` 按修订版本更新位置快照 |
| 创建、列出、编辑、停启站点 | `POST /api/v1/sites`、`GET /api/v1/sites`、`PATCH /api/v1/sites/{siteID}` |
| 获取站点图标 | `GET /api/v1/sites/{siteID}/icon`，返回缓存的图像，暂无图标时返回 204。后端使用全局 User-Agent 匿名读取站点图标 |
| 创建、列出、编辑站内账号 | `POST/GET /api/v1/sites/{siteID}/accounts`、`PATCH /api/v1/sites/{siteID}/accounts/{accountID}`。可选字段 `remote_user_id` 接受正整数或十进制数字字符串，响应以字符串返回已设置的 ID。PATCH 省略该字段保留原值，传 `null` 可清空 |
| 轮换 PAT、测试账号连接 | 在账号资源下使用 `PUT .../credential`、`POST .../test` |
| 查询账号余额 | `GET /api/v1/sites/{siteID}/accounts/{accountID}/balance` 返回当前凭据的本地快照。New API 签到成功后用具备 `profile:read` 的账号 PAT 从 `GET /api/user/self` 读取 `quota`，按站点公布的 `quota_per_unit` 换算美元。原始额度 `quota` 和美元金额 `balance_usd` 均为十进制字符串。首次读取前两者均为 null |
| 总览余额快照 | `GET /api/v1/overview` 的 `balances` 按账号 ID 返回同一批本地快照。`balance_at` 是最近一次成功读取美元余额的 Unix 秒。手动、批量、定时任务首次落库为 `signed` 或提交后核实为 `confirmed` 时更新。签前发现已签、重复执行、签到失败和待核实均保留原余额。签后余额读取失败时返回 `reason`，有上次可信金额时返回原金额、时间和 `stale: true` |
| 触发站点或账号签到 | `POST /api/v1/sites/{siteID}/runs`、`POST /api/v1/sites/{siteID}/accounts/{accountID}/runs` |
| 历史、单次尝试、结果核对 | `GET /api/v1/runs?site_id=...&account_id=...&day=...`、`GET /api/v1/runs/{runID}`、`POST /api/v1/runs/{runID}/verify` |

所有嵌套账号操作都按 `site_id + account_id` 查找，归属不符返回 404。首次创建站点或账号返回 201。手动触发同步返回 200、逐账号任务 ID、当前状态及本次新增奖励。已存在的当日任务复用原 ID。配置冲突返回 409，参数无效返回 400。业务错误写入对应账号的任务。历史列表按 `offset` 和 `limit` 分页。接口默认每页 30 条，`limit` 可设为 1 至 100。响应包含本页的 `items`、筛选后的总条数 `total` 和是否还有下一页 `has_more`。

New API 保留原始 `reward_quota`。已确认记录的 `reward_value` 为十进制字符串，`reward_source` 为 `quota_usd` 时表示确认时的美元金额，`current_rate_usd` 表示按当前比例换算的金额，`quota` 表示缺少可靠比例时的原始额度。批量结果的 `new_reward_usd` 汇总本次新签的 New API 美元奖励，任一笔新领奖励无法换算时返回 `null`。

站点列表显示启用账号数及当日完成数。分母采用站点下当前启用的账号数，分子也限定在这些账号内。站点详情按账号列出计划、上次结果、下一次执行时间与操作入口。任务详情展示按时间排序的尝试。管理 API 可返回站点用户 ID 与凭据版本。访问令牌仅在录入和轮换时写入。

## 7. 凭据、部署与运维

站点与账号创建、编辑接口均接受 `proxy_id`。PATCH 省略该字段保留当前选择，传空字符串或 null 可清除引用。站点未选代理时沿用默认网络，账号未选代理时继承站点。查询、提交及紧接着的只读核对固定使用同一节点。独立发起的操作读取最新配置，连接失败按代理错误处理。能力探测和余额换算缓存按代理 ID 和修订版本区分。站点图标使用站点配置，外域图标通过选定节点连接已校验的公网 IP。

完整代理 URL 使用主密钥加密，并与代理配置 ID 绑定。API 返回 `proxy_id`、`name`、`revision`、脱敏的 `address`、`authenticated` 及可空的出口位置 `location`。SQLite 外键约束维护站点和账号对代理的引用。代理配置页面按账号实际生效的节点展示引用来源。[代理配置设计](proxy-management-design.md)

从数据库版本 7 升级时，同一事务内将每个旧节点转为一条配置并重新加密。每个池按节点写入顺序取第一条，沿用池 ID、名称和显式引用。其余节点的名称从 `原名 (2)` 起顺延并跳过重名。原先继承的账号继续继承，原先使用默认网络的站点继续使用默认网络。

- 每次请求从当前账号加载凭据，使用局部请求头。连接池可以共享，账号身份和认证头按请求隔离。公开站点状态和图标均匿名获取。带凭据的请求固定到该站点的规范化地址，对重定向返回协议错误，并限制响应体大小。
- PAT 采用 AES-256-GCM，加密时使用新随机 nonce，将站点 ID 和账号 ID 编入附加认证数据。密文封装包含格式版本和 nonce。由主密钥派生独立密钥计算站内 HMAC 指纹。凭据轮换在同一事务内更新密文、指纹和版本。
- 服务首次启动时初始化数据库和主密钥，密钥保存到所有者可读的独立文件，也支持挂载已有密钥。数据库已有密文而密钥丢失或不匹配时终止启动并提示恢复备份。备份使用 SQLite 在线备份机制或停机一致性快照，并单独保存密钥。
- 部署参数保持在进程配置中，包括数据目录、密钥文件、日志级别和管理监听地址。站点及账号计划保存在 SQLite。默认以 HTTPS 连接远端，内网自托管使用明文 HTTP 时由操作员显式配置。
- 面板默认监听回环地址，本机直连可免登录。非回环监听或反向代理部署时通过 `SIGNPLEX_ADMIN_TOKEN` 配置独立的管理令牌。登录会话采用 HttpOnly、SameSite=Strict 的 Cookie，12 小时过期，进程重启即失效。对外访问通过 TLS 入口。管理请求接受同源浏览器操作。结构化日志保留站点、账号、任务、步骤和耗时，PAT 和密文不会进入响应。

## 8. 验收与交付顺序

| 验收场景 | 可观察结果 |
| --- | --- |
| 一站两账号、两站同名账号 | 每个测试站只收到属于它的凭据。同站两个账号各自生成当日任务。站内重复名称或相同 PAT 被拒绝，跨站重名可保存 |
| 一个账号成功、另一个 PAT 失效 | 一个 `signed`、一个 `needs_action`，批量结果逐项可见。修复失败账号只重跑该账号 |
| 手动、定时与两个进程同时触发同一账号 | 同一个业务日只有一个任务 ID。模拟正常站点只收到一笔 POST。其他账号能独立领取 |
| 已签、未签、奖励为 0 与 HTTP 200 业务失败 | 已签有记录时只查询，未签才提交。0 原样保存，错误回包不会计入成功 |
| 站点关闭签到或开启 Turnstile | 关闭时返回明确原因。开启验证时已签账号仍可确认；未签账号通过已启用的平台取得验证结果后提交，没有可用平台时不提交 |
| POST 已入账但响应丢失，或提交标记后进程退出 | 重启只做核对。查到目标日记录转 `confirmed`，持续查不到转 `unknown`。数据库事务不会跨越网络等待 |
| 月末跨日、站点时区不同、停机多日 | 查询正确目标月，未提交的历史日期过期，只补今天已到期的计划。日期冲突显示实际回执日期和核对原因 |
| 计划继承、停启与换密钥 | 改站点默认计划只改变继承时间规则的账号。账号停用后其他账号继续执行。轮换 PAT 保留既有任务和尝试 |
| 恢复备份与查看日志 | 使用数据库一致性备份和对应密钥可恢复账号。列表、历史、HTTP 日志和管理 API 响应中均无可用 PAT |

交付物为内嵌 Web 面板的 Go 可执行文件，并支持通过 Docker 部署。开发期以本地 HTTP 测试服务与临时 SQLite 文件复现上述场景，通过浏览器验收从创建站点到核对记录的完整操作。

[auth]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/middleware/auth.go#L205
[scopes]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/middleware/access_token_routes.go#L103
[flags]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/controller/misc.go#L72
[routes]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/router/api-router.go#L145
[controller]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/controller/checkin.go#L14
[model]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/model/checkin.go#L41
[errors]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/common/gin.go#L279
[turnstile]: https://github.com/QuantumNous/new-api/blob/50a9767024d11560558c1958ba6491e2c138eabd/middleware/turnstile-check.go#L15

