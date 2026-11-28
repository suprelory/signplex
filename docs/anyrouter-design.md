# AnyRouter 站点接入设计

SignPlex SQLite v10 新增站点类型 `anyrouter`，每个账号唯一必填的远端凭据是自己的 **Cookie 请求头值**。站点共用接口规则，每个账号独立保存会话、签到计划和执行记录。手动、批量和定时签到使用同一个执行入口。

## 1. 参考协议与默认行为

核对版本为 octopus-plus 的 `a20d4a50`。其内置 Cookie 流程先通过账号资料接口确认身份，再调用签到接口。参考源码和测试给出了以下约定。[平台说明](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/CHECKIN.md#L248) · [Cookie 签到实现](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_checkin.go#L101) · [协议测试](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_checkin_flow_test.go#L21)

| 用途 | 请求或证据 | SignPlex 初版处理 |
| --- | --- | --- |
| 校验账号 | 带 Cookie 的 `GET /api/user/self`，成功资料含 `data.id`，可含 `data.quota` 和 `data.used_quota` | 验证会话与账号归属，同一次操作可复用资料作余额快照 |
| 主签到接口 | `POST /api/user/sign_in`，JSON 请求体 `{}` | 默认使用 |
| 兼容签到接口 | `POST /api/user/checkin`，空请求体 | 主接口明确不存在或明确不接受 POST 时，最多尝试一次 |
| 签到回执 | 布尔 `success: true`、数值 `ret: 1`、数值 `code: 0`，以及明确的“今日已签到”业务提示 | 区分本次新签、原已签到和结果未知 |
| 当日状态 | 上述内置 Cookie 流程未提供可假设所有部署均支持的每日状态 GET | 默认按当日任务和明确回执判断。提供真实状态接口的变体可开启“先查后签” |

`/api/user/self` 成功只说明账号会话可用。`today_income`、余额变化和普通 HTTP 200 都不足以证明当天已经签到。站点基础地址可以包含部署前缀，例如基础地址为 `https://router.example/panel` 时，资料请求落到 `/panel/api/user/self`。

## 2. Web 配置与管理接口

1. **添加站点。** 在「站点与账号」选择 AnyRouter，填写地址、时区和计划即可使用默认协议。沿用站点代理、账号代理覆盖、随机延迟及启停设置。站点已有账号时锁定类型与基础地址。
2. **添加账号。** 显示名称、Cookie 输入框和可选的「站点用户 ID」。输入示例为 `session=<会话值>`，也接受完整的多项 Cookie 请求头值。Cookie 字段遮罩显示。站点用户 ID 是本人账号的标识，首次导入可留空。
3. **测试连接。** 仅执行资料 GET，以及显式配置的状态 GET。分别显示「会话有效」、已核实的用户 ID、状态查询能力、匹配结果和业务日期。默认协议显示「签到状态由提交回执确认」。测试和打开账号总览均不触发签到。
4. **更换 Cookie。** 通过账号的「更换凭据」整组替换。详情只显示凭据状态、版本及最近一次会话更新。上游明确提示未登录或会话过期时，显示「需更新 Cookie」。遇到交互验证时显示「需要交互验证」，由用户在原站点处理。

管理 API 沿用现有路由。创建站点时传 `kind: "anyrouter"`，可省略整个 `anyrouter` 配置。通过 `POST /api/v1/sites/{site}/accounts` 建立账号，例如 `{"name":"主账号","cookie":"session=<会话值>"}`。可选的 `remote_user_id` 支持十进制字符串。通过 `PUT /api/v1/sites/{site}/accounts/{account}/credential` 提交 `{"cookie":"session=<新会话值>"}`。服务端按站点类型校验凭据，混用 Cookie、Bearer 或 Sub2API 刷新字段时返回表单错误。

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

## 3. Cookie 会话与账号隔离

- **录入。** 接受单行 `name=value` 列表，兼容可选的 `Cookie:` 前缀。按第一个等号拆分每个键值，保留值内的等号和合法空格分隔。限制输入大小，拒绝控制字符、换行、整段请求头、响应头 `Set-Cookie:` 和有歧义的认证 Cookie。按 Cookie 语法独立校验，避免沿用项目对无空格访问令牌的校验器。
- **出站。** 使用账号生效代理和全局 User-Agent，请求发送 `Cookie`、`Accept: application/json`，签到请求带 `X-Requested-With: XMLHttpRequest`。按参考协议产生同源 `Origin` 和部署目录下的 `/console` Referer。凭据限定于已配置的协议、主机、端口和部署路径，认证请求遇重定向停止。公开元数据、站点图标与外域图标使用匿名客户端。
- **确认本人身份。** 优先使用已核实的 ID 或用户明确填写的本人 ID 作为 `New-API-User`。没有 ID 时先用 Cookie 读取 `/self`。若站点明确要求该请求头，可使用该账号 Cookie 中可明确辨认的本人 ID 作为一次只读校验的候选。只有成功响应中有效的 `data.id` 才能建立绑定。无法从不透明会话确定 ID 时提示补填。换证后资料 ID 与原绑定不一致时停止提交，保护原账号历史。[参考身份发现流程](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_auth.go#L74)
- **兼容用户 ID 请求头。** 参考实现给部分同系部署发送 `Veloera-User`、`voapi-user`、`User-id`、`Rix-Api-User` 和 `neo-api-user`。适配器可一次构造该固定集合，所有头均携带当前账号的同一 ID，仅用于站内认证请求。[参考兼容请求头](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_auth.go#L201)
- **轮换与失效。** 一次账号操作共用一个独立的 Cookie jar。按域、路径、Secure、有效期和删除指令处理同源响应中的 `Set-Cookie`，后续请求立即使用新值。持久化保留这些属性，避免把服务端签发的窄路径 Cookie 展开成下次请求的全站 Cookie。用户导入的请求头缺少属性，初始可用范围限定在所配站点及部署目录。已删除的旧值不会在下次操作重新导入。会话续用依赖上游正常签发的新 Cookie，要求重新登录时通过更换凭据恢复。[参考 Cookie 会话处理](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_session.go#L69)
- **并发与保存。** 按账号串行执行可能轮换 Cookie 的资料、测试和签到请求。用有截止时间的账号租约协调调度器与 Web 操作，网络请求放在 SQLite 事务外。同一操作中的资料、提交和核对复用已持有的会话。收到轮换后及时在短事务中写入新密文与指纹，并检查账号 ID、操作者的 `credential_version`、会话修订号和租约持有者。手工换证递增凭据版本并作废旧租约，服务端轮换只递增会话修订号。发生竞争时加载最新已提交的会话，已可能送达的签到仍遵守只读恢复规则。
- **保密。** Cookie 状态使用现有 Vault 加密、带密钥指纹去重，关联数据包含站点、账号及凭据用途。列表、概览、执行记录、连接测试和日志只输出白名单字段及原因码。远端报错可能回显旧 Cookie 或刚轮换的新值，原始正文和响应头不进入这些输出。

## 4. 执行、回退与核对

手动单账号、站点批量和自动调度共用 `(account_id, target_day)` 的每日任务。目标日使用任务保存的站点时区。已完成的本地任务直接返回。处于 `submitting`、已保存提交版本或已标记不确定的任务优先进入恢复分支。

| 时点 | 条件 | 动作与结果 |
| --- | --- | --- |
| 提交前 | 校验 Cookie、可选状态 GET | 默认协议于身份核实后就绪。有状态接口时，已签记 `already_signed`，明确未签才继续。资料查询或状态查询遇到临时错误进入现有读请求退避，遵守 `Retry-After` |
| 准备主 POST | 账号与站点启用、两个租约有效、凭据与规则版本一致、仍为目标日 | 在短事务内保存 `submitting`、提交凭据版本和核对规则快照，写入主路由尝试，提交事务后发出请求 |
| 主路由明确缺失 | 可识别的“此 POST 路由不存在”404，或 405 且 `Allow` 明确排除 POST | 同一任务内记录主路由拒绝，再检查租约、版本和日期，在事务内登记兼容路由尝试，然后向 `/api/user/checkin` 发送一次空体 POST。两条路由均明确不支持时显示「签到接口不可用」 |
| 收到确定回执 | HTTP 2xx、合法 JSON，至少一个成功标记且所有出现的标记一致 | 默认协议记 `signed`。若配置了状态查询，先持久化回执，再 GET 核对目标日已签后记 `signed` |
| 收到明确重复回执 | 可信签到 JSON 的 `message`、`msg` 或 `error.message` 明确表示今日已签，可接受已知的 2xx 或 409 形式 | 默认协议记 `already_signed`。启用状态接口时再核对。重复回执不计本次新领奖励 |
| 提交后证据不足 | 超时、断连、429、5xx、重定向、HTML、空响应、字段缺失或冲突，或在提交边界后重启 | 保留提交标记。有状态接口时进入 `verifying`，仅发 GET，沿用现有 1 分钟、5 分钟重查与限流退避。无可用核对接口时直接记 `unknown` 并解释原因 |
| 认证或交互问题 | 401、403、明确会话失效或验证页面 | 分别显示凭据、权限或交互原因。提交前可在处理原因后重试。提交后保留已发出标记和不确定结果。这些响应不触发换路由 |

主接口回退只接受能证明原请求未执行的路由级证据。普通 HTML 404、业务对象不存在、鉴权错误均不满足条件。一次任务的上限是一个主路由 POST 加一个有明确前提的兼容 POST。进程在任一 POST 发出与回执落库之间退出，恢复时按“可能已送达”处理。两个路由的路径标识和 HTTP 状态分别出现在尝试记录中。

例如 `{"success":false,"message":"Already checked in today"}` 表示上游拒绝重复领取，可记为已签。识别重复提示时排除否定语义，例如“未签到”和 `not checked in today`。字符串 `"0"`、`null`、`{"success":false,"code":0}`、仅有 `{"message":"success"}` 都不能证明成功。对仅含“今天”语义的结果，要求请求发出和收到结果都在目标业务日。跨午夜时需要带目标日期的远端记录。余额上涨、测试连接成功或次日的“今天已签”不能补证昨日任务。[参考回执边界用例](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_checkin_flow_test.go#L141)

后续只读核对使用提交时的配置快照。有成功回执且查实为 `signed`，重复回执且查实为 `already_signed`，回执丢失但查到目标日记录为 `confirmed`。没有权威状态接口的历史任务在详情说明「该站点仅提供签到回执」，避免将资料 GET 显示成一次有效的签到核对。

## 5. 余额、奖励与页面展示

- **账号余额。** 从 `/api/user/self` 读取 `data.quota` 作为剩余额度。`used_quota` 是累计用量。换算优先采用匿名 `/api/status` 提供的有效 `data.quota_per_unit`，否则使用参考实现的 AnyRouter 兼容值 **500,000 quota/USD**，在余额提示中标明比例来源。用整数或有理数计算并返回现有 `balance_usd` 字符串。例如 750,000 quota 按兼容比例显示为 $1.50。余额字段缺失只影响余额展示，身份已核实的账号仍可签到。[参考余额常量](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/balance.go#L19) · [参考余额计算](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/balance.go#L193)
- **直接奖励。** 优先读取配置的提交奖励字段，其次使用已核实目标日期的状态奖励字段。保留数值精度、短文本及显式的 `0`。既无直接奖励也无可信估算时显示「—」。已经签到时查到的历史奖励可展示为当日奖励，本次新领保持为空。独立来源与单位的奖励按账号展示。
- **余额估算。** 参考项目会在缺少直接奖励时利用前后余额补算。初版建议仅在同一次操作明确新签、两次新鲜快照属于同一已核实账号且使用同一比例、累计用量完整且未回退时启用。计算 `(签到后 quota − 签到前 quota + 签到后 used_quota − 签到前 used_quota) / quota_per_unit`。正值标为「估算 · USD」，充值等并发入账仍可能影响估值。零差值、负差值、缺少快照、重启补查或重复签到时保留空值。先落库签到结果，再补写缺失奖励，奖励查询失败不改变结果。[参考奖励补算](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/checkin_balance.go#L105)
- **统一展示。** 账号总览沿用状态、美元余额、上下次运行时间及行内签到。站点详情显示会话状态。执行记录和批量结果读取 `reward_value`，美元估算值标注「估算」，New API 的新领奖励按站点比例换算为美元后汇总。图标经站点代理匿名读取公开 Logo，再沿用首页图标和 favicon 回退。

## 6. 代码与 SQLite v10

| 位置 | 实现 |
| --- | --- |
| Go 协议与出站 | 新增 `internal/anyrouter` 处理 Cookie 资料、预设签到端点和回执。复用 `internal/outbound` 的全局 UA、代理、15 秒单请求超时和停止重定向策略。认证 JSON 响应沿用 2 MiB 上限。将现有点分字段、标量匹配、奖励提取和站内路径校验提取为可共用逻辑 |
| 服务与调度 | 按 `Site.Kind` 在签到、测试和余额入口明确分派 AnyRouter。账号会话由服务层持有。继续使用现有每日任务、执行租约和提交边界，在兼容路由登记与会话更新处加入版本检查。长操作按步骤检查剩余期限，确保持有有效租约才可开始写请求 |
| 站点与会话 | 新增 `anyrouter_checkin_configs` 存可选规则及修订号；新增 `anyrouter_sessions` 存已核实用户 ID、会话修订号、租约、凭据状态及最近 Cookie 更新时间。账号现有 `token_box` 保存该类型专用的加密 Cookie 状态，作为唯一有效凭据副本。`remote_user_id` 保留操作者提供的 ID，与服务核实的 ID 分开 |
| 运行与 Web | 复用 `runs.verify_config`、`submit_version`、`submit_ack`、`duplicate_reply`、`reward_value`。在 `runs` 增加可空奖励来源，在 `attempts` 增加可空端点标识，用来区别资料、主路由、兼容路由及状态查询。站点与账号编辑器、连接测试反馈、执行记录及批量结果均按类型展示 |

**迁移注意点。** v9 已有 New API 和 Sub2API 两种真实数据。扩充 `sites.kind` 的 CHECK 约束时需逐行复制旧值。建议在同一事务内执行以下步骤，再建立新表和可空字段，最后推进 `user_version`。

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

以上功能已接入管理 API、Web 面板与调度器。自动化测试使用模拟站点，覆盖 SQLite v9 混合数据升级、手工换证与会话轮换并发、提交中断恢复及跨日核对。Chrome 端到端验证覆盖同站两个账号的独立代理、签到、余额与奖励展示。真实部署可先用「测试连接」核实 Cookie 和用户 ID，再用一次手动签到核对该站点的回执与奖励字段。
