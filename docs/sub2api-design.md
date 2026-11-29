# Sub2API 二开站点签到接入方案

本功能已实现，设计基线为 SignPlex v0.0.2，站点类型由数据库 v9 引入。一个站点保存一份签到接口配置，每个账号保存自己的面板会话。手动、定时和站点批量签到共用账号执行入口，沿用站点时区、随机延迟、代理继承和每日任务去重。[v9 迁移](../internal/store/migrations/009_sub2api.sql)

## 1. 官方认证协议与二开接口的边界

核对的 Sub2API 官方源码版本为 `cd3a9984`。该版本提供面板会话、令牌刷新和用户资料接口，签到由二开站点自行实现。签到查询路径、提交路径以及判定“今天是否已签”的字段，需要以目标站点为准。[Sub2API 官方源码](https://github.com/Wei-Shaw/sub2api/tree/cd3a998434e104d250c7339536f781c662137517)

| 数据或操作 | 上游约定 |
| --- | --- |
| 访问令牌 | 浏览器保存为 `auth_token`，登录和刷新响应中叫 `access_token`。访问账号接口发送 `Authorization: Bearer <auth_token>` |
| 刷新令牌 | 浏览器保存为 `refresh_token`。向 `POST /api/v1/auth/refresh` 发送 JSON 请求体 `{"refresh_token":"<当前刷新令牌>"}`，这个请求无需访问令牌 |
| 刷新响应 | 成功响应为 HTTP 200、数值 `code = 0`，`data` 含 `access_token`、`refresh_token`、`expires_in` 和 `token_type: "Bearer"`。上游会消费旧刷新令牌 |
| 过期时间 | `expires_in` 是访问令牌的有效秒数。浏览器的 `token_expires_at` 是 Unix **毫秒**时间戳，按 `当前时间毫秒 + expires_in × 1000` 计算 |

两枚令牌属于同一次登录会话。如果浏览器和 SignPlex 同时使用复制出来的刷新令牌，其中一方先刷新后，另一方持有的旧值就可能失效。上游还支持绑定会话的 IP 和 User-Agent，若返回 `SESSION_BINDING_MISMATCH`，面板应提示用户重新授权。[浏览器凭据字段](https://github.com/Wei-Shaw/sub2api/blob/cd3a998434e104d250c7339536f781c662137517/frontend/src/api/auth.ts#L72) · [刷新请求与返回结构](https://github.com/Wei-Shaw/sub2api/blob/cd3a998434e104d250c7339536f781c662137517/backend/internal/handler/auth_handler.go#L670) · [令牌轮换和会话绑定](https://github.com/Wei-Shaw/sub2api/blob/cd3a998434e104d250c7339536f781c662137517/backend/internal/service/auth_service.go#L1805)

## 2. Web 配置与管理 API

在「添加站点」选择 Sub2API 后，显示必填的「签到状态查询路径」和「执行签到路径」。前者使用 GET，后者使用 POST，默认空请求体。两者允许使用同一路径，输入框初始留空。已有账号的站点固定类型和基础地址，仍可修改二开接口配置。客户端创建站点时省略 `kind`，默认创建 New API 站点，其 `kind` 值为 `new-api`。

以下是 `POST /api/v1/sites` 的完整请求体。请将示例地址、两个接口路径和响应字段替换为本站实际值。编辑已有站点时，可向 `PATCH /api/v1/sites/{siteID}` 提交修改后的完整 `sub2api` 对象。

```json
{
  "name": "示例 Sub2API 站点",
  "base_url": "https://example.com/panel",
  "timezone": "Asia/Shanghai",
  "default_cron": "20 8 * * *",
  "kind": "sub2api",
  "sub2api": {
    "status_path": "/extensions/attendance/today",
    "submit_path": "/extensions/attendance",
    "status_rule": {
      "field": "data.checked",
      "signed_value": true,
      "unsigned_value": false
    },
    "reward_field": "data.reward",
    "status_reward_field": "data.today.amount"
  }
}
```

- **响应判定。** 默认按 HTTP 2xx、数值型业务字段 `code` 等于 0、布尔字段 `data.checked_in_today` 读取状态。所有响应字段都使用点分路径，例如 `data.checked` 或数组中的 `data.items.0.checked`。上方配置可将 `{"code":0,"data":{"checked":false}}` 判为未签。状态值按 JSON 类型比较，支持布尔、数字和字符串，已签值与未签值必须不同。`date_field` 可配置响应中的业务日期字段。
- **提交与核对。** `status_success`、`submit_success` 和 `duplicate_rule` 使用 `{"field":"code","value":0}` 形式的条件。前两者默认匹配数值 `code = 0`，指定 `{"field":""}` 可跳过该条件。省略重复条件时仍可通过后续状态查询核实。`empty_json` 为 true 时，签到 POST 发送 `{}`。
- **签到奖励。** `reward_field` 用于提交回执，`status_reward_field` 用于已签状态响应。以首次取得的提交奖励为准，已有签到或缺少提交奖励时从状态响应补录。接受数字和短文本，保留数值精度和零值，缺字段、空值及结构化值显示「—」。仅在签到状态核实后对外返回 `reward_value` 字符串。每个站点可独立选择奖励字段，执行记录和批量结果逐账号展示原值。
- **路径解析。** 两条路径均相对于站点部署目录。举例来说，基础地址含 `/panel`，配置 `/extensions/attendance` 后，请求路径为 `/panel/extensions/attendance`。允许固定业务查询参数，状态 GET 的查询参数值可选用 `{date}` 传入目标日（`YYYY-MM-DD`）。校验解析后的协议、主机、端口和部署前缀，拒绝完整 URL、网络路径引用、片段和可逃逸前缀的路径段，包括编码形式。认证请求沿用现有 HTTPS/显式允许 HTTP 策略、超时与响应体上限，遇重定向停止。令牌只进认证头或专用刷新请求体。
- **测试连接。** 对选中账号执行状态 GET，显示 HTTP 状态、规则预设的匹配值、业务日期及判定结果。响应不匹配时显示对应的点分字段，如 `data.checked`。测试只读签到状态，必要时会刷新会话。

在账号创建和更换凭据接口中，由所属站点类型决定字段。Sub2API 使用 `auth_token`（必填）、`refresh_token`（启用自动刷新时填写）、`token_expires_at`（可选）。表单支持直接粘贴上游毫秒值并显示可读日期。管理 API 接受毫秒整数或相应的十进制字符串，秒级输入给出单位提示。只提供访问令牌也可签到，到期后提示更换。已提供刷新令牌但过期时间未知时，第一次遇到可恢复的 401 会自动刷新并建立后续刷新时间。

`POST /api/v1/sites/{siteID}/accounts` 接受名称和初始凭据。之后通过 `PUT /api/v1/sites/{siteID}/accounts/{accountID}/credential` 整组替换凭据，表单明确提示省略刷新令牌会改为手工续期。修改账号名称、代理或计划通过普通 PATCH 完成。令牌字段只写，账号详情可返回到期时间、是否配置刷新和最近刷新结果。New API 账号继续使用 `token`、`remote_user_id` 和原管理接口。

## 3. 单个账号的签到流程

| 步骤 | 请求和任务状态 |
| --- | --- |
| 领取当日任务 | 按账号 ID 和站点业务日期获取同一条任务，已完成则直接返回。选取账号生效的代理和站点配置版本，准备有效访问令牌 |
| 查询状态 | 每个账号用自己的 Bearer 请求用户填写的 GET 路径，即使同站同代理也分别查询。先验证 HTTP、业务成功条件和响应结构，再判断状态。明确已签则记 `already_signed`。只有明确未签才进入提交步骤 |
| 签到提交 | 重新检查启停、业务日期、站点配置版本和账号凭据版本。若接口配置在查询后发生变化，使用新配置重新查询。通过检查后，先持久化 `submitting` 及提交凭据版本，再向用户填写的路径发出一次 POST |
| 结果核对 | 使用同一账号、同一代理和该次提交对应的状态规则再次 GET。明确成功回执且查到目标日已签，记 `signed`。回执丢失但查到已签，记 `confirmed`。明确重复回执且已查实，记 `already_signed` |

**状态未知时停止提交。** 查询超时、HTML 登录页、错误业务码、缺字段、类型不符、日期冲突，均按未知处理。遇到临时网络错误或 429，读请求复用现有退避及 `Retry-After`。遇到 404、响应映射错误或交互验证要求，面板展示对应原因。

**提交后的结果核对。** 提交超时、5xx、401、响应不完整，或服务在提交后重启，均从持久化记录进入只读核对。核对仍显示未签时，按现有次数和间隔重查，耗尽后标记 `unknown`，保留手动核对入口。刷新令牌后也沿用同一提交记录。[Sub2API 提交与恢复实现](../internal/checkin/sub2api.go)

**仅返回“今天”的站点。** 站点时区应与其签到日切换时区一致。没有远端日期字段时，只有查询开始和结束时的站点当地日期均等于任务目标日，才采信“今天已签/未签”。跨午夜后，今日布尔值无法证明昨日任务结果，昨日任务保留待核实或未知。奖励缺失时保存为空，余额差额不作为签到凭据。

## 4. 自动刷新与并发处理

1. **触发。** 服务启动及每分钟扫描已启用且配置了刷新令牌的账号，临近到期即刷新。初次导入的提前量为 120 秒，与上游面板一致。拿到上游有效期后，按 `min(120 秒, expires_in / 5)` 计算提前量，持久化下一次刷新时间，避免短时令牌刚刷新就再次触发。签到、测试、余额和核对开始前也检查过期时间，覆盖停机后恢复、手动立即执行等场景。后台刷新按站点限并发、遵守远端限流，暂停账号或站点会停止其后台刷新。[上游面板刷新时机](https://github.com/Wei-Shaw/sub2api/blob/cd3a998434e104d250c7339536f781c662137517/frontend/src/stores/auth.ts#L172)
2. **同一账号只兑换一次。** 进程内合并同账号的在途刷新。在 SQLite 短事务中读取当前凭据和会话版本、领取有截止时间的刷新租约，然后在事务外请求上游。等候方重新读取最新会话。遇到旧令牌发出的迟到 401，若其他请求已经刷新，直接使用新版本。不同账号独立执行。
3. **换发与保存。** 通过账号生效代理和全局 User-Agent 向官方刷新路径提交当前 `refresh_token`。验证 HTTP、数值 `code = 0`、Bearer 类型、两个非空令牌和有效正整数 `expires_in`。使用有界整数运算得到新的毫秒到期时间。在同一事务中校验账号、手工凭据版本、会话版本和租约所有者，写入两枚新令牌的密文、指纹、到期时间和下一次刷新时间，再清除租约。浏览器关闭管理页后，已发出的刷新仍有独立的有界时间完成落库。
4. **401 处理。** 只读业务请求遇到令牌过期或可恢复的 401，先尝试采用其他请求已保存的新令牌，否则刷新一次，原 GET 最多重试一次。刷新接口本身不参与这套拦截。区分中间件的字符串 `code` 和业务错误的 `reason`。账号停用、会话绑定不匹配、明确撤销或刷新令牌明确失效时，停止自动兑换并提示更新账号凭据。[上游 JWT 错误](https://github.com/Wei-Shaw/sub2api/blob/cd3a998434e104d250c7339536f781c662137517/backend/internal/server/middleware/jwt_auth.go#L60) · [上游业务响应](https://github.com/Wei-Shaw/sub2api/blob/cd3a998434e104d250c7339536f781c662137517/backend/internal/pkg/response/response.go#L16)
5. **刷新结果不明。** 限流或确定请求尚未发出时记录下次重试时间。若请求发出后超时、响应损坏或发生 5xx，保留原数据并先检查有无更新的会话版本，再做有界退避恢复。若已收到新令牌但数据库暂时繁忙，优先重试保存同一份响应。上游消费旧令牌与本地 SQLite 提交是两次独立操作。如果进程恰好在两者之间退出、新令牌已经遗失且旧令牌被拒绝，向用户提示重新录入会话。迟到的成功或失败均须校验版本，防止覆盖手工替换或其他刷新已保存的凭据。

## 5. SignPlex 内部改动

| 位置 | 实现安排 |
| --- | --- |
| 站点适配 | 将 `Runner.Client` 对 New API 客户端的直接依赖改为按 `Site.Kind` 选择适配器。状态查询返回已签、未签或未知，携带可选远端日期和奖励。提交返回成功回执、重复回执或待核对，错误保留 HTTP 状态、原因和重试时间。执行器继续处理日期、租约、重试、去重和落库。New API 适配器执行原有能力探测、Turnstile 判定和 quota 换算，Sub2API 适配器直接查询配置的接口 |
| SQLite v9 | v8 的 `sites.kind` 有只允许 `new-api` 的列约束。因所有既存行均为该类型，可在同一事务内删除该列，按 `TEXT NOT NULL DEFAULT 'new-api' CHECK(kind IN ('new-api','sub2api'))` 重加。增加以站点 ID 为主键的 `sub2api_checkin_configs`，保存两条路径、响应规则、提交体模式和修订号。在提交边界保存该任务的只读查询配置快照，确保之后编辑站点也能按原规则核对 |
| 账号会话 | 复用账号现有的访问令牌密文和站内指纹，增加以账号 ID 为主键的 `sub2api_sessions`，保存可空的刷新令牌密文、毫秒到期时间、会话版本、刷新租约、下次刷新时间及脱敏结果。访问令牌和刷新令牌分别加密，关联数据区分站点、账号和凭据用途。对非空刷新令牌使用带密钥的站内唯一指纹，避免两个本地账号同时消费同一份令牌 |
| 版本与记录 | `credential_version` 代表操作者更换凭据，自动续期递增会话表的 `revision`。后台刷新结果记录在账号会话上，签到的最近运行时间由签到尝试产生 |
| 账号总览与图标 | 本次签到成功后从官方 `GET /api/v1/auth/me` 读取 `data.balance`，按上游美元余额读为十进制数，复用 `balance_usd` 字符串，`quota` 留空。余额获取失败仅影响余额列。图标走站点代理，匿名读取 `GET /api/v1/settings/public` 的 `data.site_logo`，再沿用首页图标和 favicon 回退。站点详情、账号表单和执行历史按类型显示文字，Sub2API 未提供奖励时显示“—” |

v9 迁移随服务启动在 SQLite 事务中执行。从 v8 升级会保留已有 New API 站点、账号密文、计划和签到记录。迁移失败时原约束与版本号同时回滚。[v0.0.2 站点表约束](https://github.com/suprelory/signplex/blob/v0.0.2/internal/store/schema.sql#L1)

余额和图标的官方依据分别为用户资料 DTO、余额单位提示和公开设置路由。[用户资料和余额字段](https://github.com/Wei-Shaw/sub2api/blob/cd3a998434e104d250c7339536f781c662137517/backend/internal/handler/dto/types.go#L14) · [余额单位](https://github.com/Wei-Shaw/sub2api/blob/cd3a998434e104d250c7339536f781c662137517/frontend/src/i18n/locales/en/admin/resources.ts#L350) · [公开设置与当前用户路由](https://github.com/Wei-Shaw/sub2api/blob/cd3a998434e104d250c7339536f781c662137517/backend/internal/server/routes/auth.go#L241)

同一账号的两枚令牌应来自同一会话。若已通过官方 `/api/v1/auth/me` 核实远端 `data.id`，会话表可保存此 ID，在手工换证和导入后的首次刷新时复核归属。先持久化已换发的凭据，再校验身份。发现远端账号与原绑定不一致时，标记“需更新凭据”，保护原账号的签到和历史记录。

## 6. 验收场景

1. **类型和兼容性。** 完成 v9 迁移、管理 API 和适配器分派。用现有 New API 测试确认旧请求、余额换算、随机计划、代理及中断恢复行为。验证升级前后的站点/账号 ID、令牌可解密性、已有任务和下次运行时间。
2. **认证和刷新。** 用模拟站点记录收到的请求。覆盖毫秒导入、提前刷新、未知过期时间、仅访问令牌、401 后只重试一次 GET、两枚令牌同时轮换、站点限流、明确撤销。并发启动同账号的余额、签到和测试，断言上游只收到一次刷新请求。另测手工换证竞争、重启、租约到期、刷新响应丢失及两账号隔离。
3. **签到闭环。** 用两套不同路径及 JSON 结构验收。已签和未知状态的提交次数均为 0，明确未签且成功的提交次数为 1。模拟上游已记账但 POST 响应超时、程序在 `submitting` 时重启、二开接口返回重复、延迟可见、跨日以及查询与提交之间修改配置，核对次数可增加，签到 POST 不重复。
4. **Web 联调。** 在表单录入两个账号，验证继承站点代理和自定义代理、状态映射预览、自动刷新提示、账号总览及历史。检查请求确实走指定代理，管理 API、日志、测试结果和历史不回显两枚令牌。首个实际二开站点用脱敏的“未签”和“已签”查询响应以及一次提交回执校准模板。目前已核实官方认证协议，实际二开站点的响应字段仍待样例验证。
