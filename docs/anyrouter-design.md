# AnyRouter 站点接入设计

AnyRouter 站点的每个账号可使用本人的 **Access Token 或登录 Cookie**。站点共用接口规则，每个账号独立保存凭据、签到计划和执行记录。手动、批量和定时签到使用同一个执行入口。

## 1. 参考协议与默认行为

Octopus Plus 的 AnyRouter 适配器在同一个 Access Token 输入框中接受访问令牌和 Cookie。SignPlex 参考其 `a20d4a50` 版本的两条签到路径，并在提交前核实远端账号身份。[平台说明](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/CHECKIN.md#L248) · [Bearer 与 Cookie 签到实现](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_checkin.go#L79) · [协议测试](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_checkin_flow_test.go#L21)

| 用途 | 请求或证据 | SignPlex 处理 |
| --- | --- | --- |
| 校验账号 | 带本人凭据的 `GET /api/user/self`，成功资料含 `data.id`，可含 `data.quota` 和 `data.used_quota` | 验证凭据与账号归属。仅在本次签到成功后读取并保存余额，奖励估算复用同一份签后资料 |
| Cookie 首选接口 | `POST /api/user/sign_in`，JSON 请求体 `{}` | Cookie 账号先调用此接口 |
| Bearer 接口与 Cookie 兼容接口 | `POST /api/user/checkin`，空请求体 | Bearer 账号只向此接口提交。Cookie 账号仅在首选路由明确缺失或明确不接受 POST 时使用 |
| 签到回执 | 布尔 `success: true`、数值 `ret: 1`、数值 `code: 0`，以及明确的“今日已签到”业务提示 | 区分本次新签、原已签到和结果未知 |
| 当日状态 | 部分部署提供每日状态 GET | 默认按当日任务和明确回执判断。提供状态接口的部署可开启“先查后签” |

`/api/user/self` 成功只说明账号会话可用。`today_income`、余额变化和普通 HTTP 200 都不足以证明当天已经签到。站点基础地址可以包含部署前缀，例如基础地址为 `https://router.example/panel` 时，资料请求落到 `/panel/api/user/self`。

## 2. Web 配置与管理接口

1. **添加站点。** 在「站点与账号」选择 AnyRouter，填写地址、时区和计划即可使用默认协议。沿用站点代理、账号代理覆盖、随机延迟及启停设置。站点已有账号时锁定类型与基础地址。
2. **添加账号。** 填写显示名称，在遮罩输入框「Access Token 或 Cookie」中粘贴一种凭据。接受令牌原文、`Bearer <令牌>`、`session=<会话值>` 或多项 Cookie 请求头值。可选的「站点用户 ID」是本人账号的数字标识。
3. **测试连接。** 仅读取资料和显式配置的状态 GET，显示已核实的用户 ID、状态查询能力、匹配结果和业务日期。失败提示包含实际请求路径及 HTTP 状态。若命中验证页特征，另显示 Cloudflare、Turnstile、`acw_sc__v2` 或 CAPTCHA。服务仅保存特征名称。默认协议显示「签到状态由提交回执确认」。
4. **更换凭据。** 通过「更换凭据」录入同一账号的新令牌或 Cookie，可切换认证方式。详情显示认证类型、状态、版本及更新时间。上游明确拒绝凭据时提示「需更新凭据」，遇到交互验证时提示「需要交互验证」。

创建站点时传 `kind: "anyrouter"`，可省略整个 `anyrouter` 配置。通过 `POST /api/v1/sites/{site}/accounts` 建立账号，例如 `{"name":"主账号","access_token":"<令牌>"}`。`access_token` 和别名 `token` 均按内容识别类型，旧字段 `cookie` 仅接受 Cookie。创建与 `PUT /api/v1/sites/{site}/accounts/{account}/credential` 换证时均只填一个凭据字段。账号响应的 `anyrouter_auth` 标明 `bearer` 或 `cookie`。可选的 `remote_user_id` 支持十进制字符串。

**可选状态查询和奖励设置。** 下例是某个二开站点的配置示意。启用查询时填写该站点实际的 GET 路径和状态字段。所有响应字段沿用点分语法，布尔、数值、字符串按 JSON 类型匹配。查询成功条件可按站点配置或显式清空。请求路径沿用现有站内相对路径校验，查询参数值支持 `{date}`。

```json
{
  "kind": "anyrouter",
  "anyrouter": {
    "reward_field": "data.reward",
    "status_path": "/extensions/attendance?date={date}",
    "status_success": { "field": "success", "value": true },
    "status_rule": { "field": "data.checked", "signed_value": true, "unsigned_value": false },
    "date_field": "data.date",
    "status_reward_field": "data.today.reward"
  }
}
```

默认 `reward_field` 为 `data.reward`。`status_path` 留空表示按回执判断。启用状态查询后，填写必需的状态字段，已签和未签值初始为布尔 `true` 和 `false`，查询成功条件初始为 `success = true`。显式清空成功条件可直接匹配状态字段。查询失败或字段无法判定时停止本轮提交。Web 仅在开启查询后展开相应字段。

## 3. 凭据、会话与账号隔离

- **录入。** 令牌支持 RFC 6750 字符和末尾的 `=` 填充。Cookie 接受单行 `name=value` 列表并保留值内的等号。可用 `Bearer ` 或 `Cookie:` 前缀明确指定类型。两种格式均限制长度并拒绝控制字符和换行。
- **出站。** 使用账号生效代理和全局 User-Agent。Bearer 模式只用 `Authorization: Bearer …` 认证，Cookie 模式只用 `Cookie` 认证。请求发送 `Accept: application/json`，签到请求带 `X-Requested-With: XMLHttpRequest`。按参考协议产生同源 `Origin` 和部署目录下的 `/console` Referer。凭据限定于已配置的协议、主机、端口和部署路径，认证请求遇重定向停止。公开元数据、站点图标与外域图标使用匿名客户端。
- **确认本人身份。** 优先使用已核实的 ID 或用户明确填写的本人 ID 作为 `New-API-User`。没有 ID 时先用当前凭据读取 `/self`。若站点明确要求该请求头，Cookie 账号可使用本人 Cookie 中的明确 ID 作为一次只读校验的候选。只有成功响应中有效的 `data.id` 才能建立绑定。无法确定 ID 时提示补填。换证后资料 ID 与原绑定不一致时停止提交，保护原账号历史。[参考身份发现流程](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_auth.go#L74)
- **兼容用户 ID 请求头。** 参考实现给部分同系部署发送 `Veloera-User`、`voapi-user`、`User-id`、`Rix-Api-User` 和 `neo-api-user`。适配器可一次构造该固定集合，所有头均携带当前账号的同一 ID，仅用于站内认证请求。[参考兼容请求头](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_auth.go#L201)
- **轮换与失效。** 一次账号操作共用一个独立的 Cookie jar。按域、路径、Secure、有效期和删除指令处理同源响应中的 `Set-Cookie`，后续请求立即使用新值。持久化保留这些属性，避免把服务端签发的窄路径 Cookie 展开成下次请求的全站 Cookie。用户导入的请求头缺少属性，初始可用范围限定在所配站点及部署目录。已删除的旧值不会在下次操作重新导入。会话续用依赖上游正常签发的新 Cookie，要求重新登录时通过更换凭据恢复。[参考 Cookie 会话处理](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_session.go#L69)
- **并发与保存。** 按账号串行执行可能轮换 Cookie 的资料、测试和签到请求。用有截止时间的账号租约协调调度器与 Web 操作，网络请求放在 SQLite 事务外。同一操作中的资料、提交和核对复用已持有的会话。收到轮换后及时在短事务中写入新密文与指纹，并检查账号 ID、操作者的 `credential_version`、会话修订号和租约持有者。手工换证递增凭据版本并作废旧租约，服务端轮换只递增会话修订号。发生竞争时加载最新已提交的会话，已可能送达的签到仍遵守只读恢复规则。
- **保密。** Bearer 和 Cookie 分用途加密及去重。Bearer 模式在整个操作中使用录入的令牌，响应的 `Set-Cookie` 仅在 Cookie 模式中参与会话轮换。列表、概览、执行记录和连接测试只输出白名单字段及原因码，验证页原文和远端回显的凭据均不展示。

## 4. 执行、回退与核对

手动单账号、站点批量和自动调度共用 `(account_id, target_day)` 的每日任务。目标日使用任务保存的站点时区。已完成的本地任务直接返回。处于 `submitting`、已保存提交版本或已标记不确定的任务优先进入恢复分支。

| 时点 | 条件 | 动作与结果 |
| --- | --- | --- |
| 提交前 | 核实本人身份、可选状态 GET | 默认协议于身份核实后就绪。有状态接口时，已签记 `already_signed`，明确未签才继续。资料查询或状态查询遇到临时错误进入现有读请求退避，遵守 `Retry-After` |
| 准备主 POST | 账号与站点启用、两个租约有效、凭据与规则版本一致、仍为目标日 | 在短事务内保存 `submitting`、提交凭据版本和核对规则快照，写入主路由尝试，提交事务后发出请求 |
| 路由明确缺失 | 可识别的“此 POST 路由不存在”404，或 405 且 `Allow` 明确排除 POST | Cookie 首选路由缺失时，记录拒绝并复核租约、版本和日期，再登记兼容路由尝试并向 `/api/user/checkin` 发送一次空体 POST。Bearer 路由或 Cookie 最后一条路由明确缺失时显示「签到接口不可用」 |
| 收到当日完成回执 | Cookie 首选 `/api/user/sign_in` 返回合法的 `success:true`，成功标记一致，消息为空且缺少奖励 | 记 `confirmed`。计入当日完成，新增签到数为零。配置了状态接口时先核对目标日 |
| 收到其他明确成功回执 | HTTP 2xx、合法 JSON，至少一个成功标记且所有出现的标记一致 | 默认协议记 `signed`。若配置了状态查询，先持久化回执，再 GET 核对目标日已签后记 `signed` |
| 收到明确重复回执 | 可信签到 JSON 的 `message`、`msg` 或 `error.message` 明确表示今日已签，可接受已知的 2xx 或 409 形式 | 默认协议记 `already_signed`。启用状态接口时再核对。重复回执不计本次新领奖励 |
| 提交后证据不足 | 超时、断连、429、5xx、重定向、HTML、空响应、字段缺失或冲突，或在提交边界后重启 | 保留提交标记。有状态接口时进入 `verifying`，仅发 GET，沿用现有 1 分钟、5 分钟重查与限流退避。无可用核对接口时直接记 `unknown` 并解释原因 |
| 认证或交互问题 | 401、403、明确会话失效或验证页面 | 分别显示凭据、权限或交互原因。提交前可在处理原因后重试。提交后保留已发出标记和不确定结果。这些响应不触发换路由 |

Cookie 首选接口回退只接受能证明原请求未执行的路由级证据。普通 HTML 404、业务对象不存在、鉴权错误均不满足条件。启用验证平台后，已知 Turnstile 中间件明确拒绝的请求允许携带 token 重试一次，详见[任务调用方案](verification-platforms-design.md)。其他情况下 Bearer 任务最多提交一次。进程在任一 POST 发出与回执落库之间退出，恢复时按“可能已送达”处理。尝试记录保留阶段、路径、HTTP 状态和识别到的验证特征，路径省略查询参数。

例如 `{"success":false,"message":"Already checked in today"}` 表示上游拒绝重复领取，可记为已签。识别重复提示时排除否定语义，例如“未签到”和 `not checked in today`。字符串 `"0"`、`null`、`{"success":false,"code":0}`、仅有 `{"message":"success"}` 都不能证明成功。对仅含“今天”语义的结果，要求请求发出和收到结果都在目标业务日。跨午夜时需要带目标日期的远端记录。余额上涨、测试连接成功或次日的“今天已签”不能补证昨日任务。[参考回执边界用例](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_checkin_flow_test.go#L141)

后续只读核对使用提交时的配置快照。回执丢失或仅证明当日完成，且查到目标日记录时记 `confirmed`。遇到验证页时，详情使用提交标记区分「本次尚未提交签到」和「已尝试提交」，并提供「打开原站」。仅有回执的站点在原站核实结果，有状态接口时可返回任务点击「只读核对」。[ua-pro 的空消息回执处理](https://github.com/1466109846/ua-pro/blob/67e7409319778a7dadb36a9481f2023eb3ab043a/src/newapi.mjs#L300)

## 5. 余额、奖励与页面展示

- **账号余额。** 从 `/api/user/self` 读取 `data.quota` 作为剩余额度。`used_quota` 是累计用量。换算优先采用匿名 `/api/status` 提供的有效 `data.quota_per_unit`，否则使用参考实现的 AnyRouter 兼容值 **500,000 quota/USD**，在余额提示中标明比例来源。用整数或有理数计算并返回现有 `balance_usd` 字符串。例如 750,000 quota 按兼容比例显示为 $1.50。余额字段缺失只影响余额展示，身份已核实的账号仍可签到。[参考余额常量](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/balance.go#L19) · [参考余额计算](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/balance.go#L193)
- **直接奖励。** 优先读取配置的提交奖励字段，其次使用已核实目标日期的状态奖励字段。保留数值精度、短文本及显式的 `0`。既无直接奖励也无可信估算时显示「—」。已经签到时查到的历史奖励可展示为当日奖励，本次新领保持为空。独立来源与单位的奖励按账号展示。
- **余额估算。** 参考项目会在缺少直接奖励时利用前后余额补算。初版建议仅在同一次操作明确新签、两次新鲜快照属于同一已核实账号且使用同一比例、累计用量完整且未回退时启用。计算 `(签到后 quota − 签到前 quota + 签到后 used_quota − 签到前 used_quota) / quota_per_unit`。正值标为「估算 · USD」，充值等并发入账仍可能影响估值。零差值、负差值、缺少快照、重启补查或重复签到时保留空值。先落库签到结果，再补写缺失奖励，奖励查询失败不改变结果。[参考奖励补算](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/checkin_balance.go#L105)
- **统一展示。** 账号总览沿用状态、美元余额、上下次运行时间及行内签到。站点详情显示会话状态。执行记录和批量结果读取 `reward_value`，美元估算值标注「估算」，New API 的新领奖励按站点比例换算为美元后汇总。图标经站点代理优先匿名读取网站根目录的 `/logo.png`，失败后依次尝试公开接口公布的 Logo、首页图标和常用图标路径。

## 6. 代码与 SQLite 迁移

| 位置 | 实现 |
| --- | --- |
| Go 协议与出站 | `internal/anyrouter` 处理凭据识别、账号资料、预设签到端点、回执和验证页诊断。复用 `internal/outbound` 的全局 UA、代理、15 秒单请求超时和停止重定向策略。认证 JSON 响应沿用 2 MiB 上限 |
| 服务与调度 | 按 `Site.Kind` 在签到、测试和余额入口明确分派 AnyRouter。账号会话由服务层持有。继续使用现有每日任务、执行租约和提交边界，在兼容路由登记与会话更新处加入版本检查。长操作按步骤检查剩余期限，确保持有有效租约才可开始写请求 |
| 站点与会话 | `anyrouter_checkin_configs` 存可选规则及修订号。`anyrouter_sessions` 存认证类型、已核实用户 ID、会话修订号、租约、凭据状态及更新时间。账号的 `token_box` 保存加密的 Cookie 状态或 Bearer 令牌。`remote_user_id` 保留操作者提供的 ID |
| 运行与 Web | 复用 `runs.verify_config`、`submit_version`、`submit_ack`、`duplicate_reply`、`reward_value`。在 `runs` 增加可空奖励来源，在 `attempts` 增加可空端点标识，用来区别资料、主路由、兼容路由及状态查询。站点与账号编辑器、连接测试反馈、执行记录及批量结果均按类型展示 |

**v12 → v13。** `anyrouter_sessions.auth_mode` 的默认值为 `cookie`，原有账号沿用同一密文、已核实 ID 和凭据版本。`attempts.challenge` 为可空字段，只有新请求识别到验证特征时才写入，旧记录保留原有原因码。

**v9 → v10。** v9 已有 New API 和 Sub2API 两种站点类型。扩充 `sites.kind` 的 CHECK 约束时，在同一事务内复制旧值、建立新表和可空字段，再推进 `user_version`。

```sql
ALTER TABLE sites ADD COLUMN kind_v10 TEXT NOT NULL DEFAULT 'new-api'
  CHECK (kind_v10 IN ('new-api', 'sub2api', 'anyrouter'));
UPDATE sites SET kind_v10 = kind;
ALTER TABLE sites DROP COLUMN kind;
ALTER TABLE sites RENAME COLUMN kind_v10 TO kind;
```

设计阶段已用项目的 SQLite 驱动（SQLite 3.53.2）在内存中演练上述约束迁移。包含两种旧站点的 v9 数据能保留类型、账号密文字节、Sub2API 配置与会话修订号、计划和既有签到记录；新类型可插入，外键检查通过。模拟迁移中途失败回滚后，版本号与原类型约束均恢复。

## 7. 实施次序与验收

1. **迁移与录入。** 覆盖新库、v9 双类型数据升级和失败回滚。模拟单 Cookie、多项 Cookie、值中含等号、无效输入、过期和手工换证；验证 API、日志、历史和页面均不会回显新旧 Cookie。
2. **会话与隔离。** 一个站点建两个账号，分别走继承代理和自定义代理。覆盖同源轮换、窄路径、Secure、删除后重启；并发执行余额、测试和签到，同时手工换证，断言账号身份、Cookie 和版本均不串用。
3. **签到闭环。** 用模拟站点记录请求顺序、方法、请求体和次数。覆盖单次成功、已有签到、可确定的主路由缺失、双路由缺失、错误 ID、失效 Cookie、429、验证页、字段冲突、远端入账后断连、主路由与兼容路由各自的崩溃窗口、跨日和编辑规则。没有可核对状态时应保留未知，已配置状态时只能通过 GET 恢复。
4. **展示与回归。** 验证账号余额、直接奖励为零、文本奖励、缺失奖励、并发消费估算、已签不重计、图标匿名获取，以及签到计划和随机时间。运行现有 New API/Sub2API 回归、Go 竞态测试、前端构建和浏览器端双账号流程。

自动化测试使用模拟站点，覆盖 v9 混合数据升级、v12 Cookie 账号升级后次日签到、两种认证方式的请求头与提交路径、同账号切换凭据、会话轮换并发、验证页诊断、提交中断恢复及跨日核对。真实部署可先用「测试连接」核实账号身份，再用一次手动签到核对该站点的回执与奖励字段。
