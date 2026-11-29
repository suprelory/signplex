# SignPlex 签到结果多渠道通知设计

状态：随 SignPlex v0.3.0 发布，通知表由数据库 v20 迁移引入，v0.3.0 的数据库版本为 v22。[配置与使用](notifications.md)。首版覆盖通用 Webhook、Telegram Bot、飞书群机器人、钉钉群机器人和企业微信群机器人。每种渠道可建立多条配置，每条对应一个接收端。例如一个运维群接收所有站点，另一个群只接收指定站点的异常。

## 用户会收到什么

默认每个接收端对同一批次生成一条汇总，每个出现异常的账号另发一条提醒。管理员可以勾选「批次汇总」「异常提醒」，并为异常订阅附加「异常恢复」。前两项默认开启，恢复提醒默认关闭。新安装和升级时渠道列表为空，创建渠道时可以先保存、发送测试消息，再启用正式通知。

例如一次站点签到涉及 4 个账号，1 个新签、1 个此前已签、1 个核实成功、1 个跨日待确认。一个同时订阅汇总和异常的群会收到 **2 条消息**。跨日回执一经保存就能提醒，汇总再给出全批结果。

```text
SignPlex · 签到需处理 · 示例站 / 工作账号
任务 #812 · 目标 2026-11-29（Asia/Shanghai）
原站回执计入 2026-11-28，目标日仍待核对。
请核对原站的换日时间。目标日记录出现后，可在执行记录中点「只读核对」。
```

```text
SignPlex · 站点签到汇总 · 示例站
2026-11-29（Asia/Shanghai）· 4 个账号
新签 1 · 此前已签 1 · 已核实 1 · 待确认 1
本批新领奖励 $0.25
```

## 批次怎么划分

| 入口 | 通知批次 |
| --- | --- |
| 账号「立即签到」 | 为该账号当天新建的任务单独成批 |
| 手动「站点签到」 | 一次点击为该站点各账号新建的任务组成一个批次 |
| 定时签到 | 一轮到期扫描中新建的账号任务组成一个批次。跨站点时在消息里按站点及业务日期分组 |
| 自动重试、服务重启、手动只读核对 | 更新任务首次所属批次。迟到的核对沿用原批次 ID |
| 重复点击、空扫描、测试连接 | 已存在的任务沿用原归属，只有新增成员才建立通知批次。连接测试属于只读诊断 |

现有 `Runner.Execute` 返回的 `Batch` 是这次调用的即时结果。`due` 同时返回新任务和以前到期重试的任务。新增通知批次应在 `manual` 或 `due` 的现有写事务中建立，利用 `ensure` 的插入结果区分新建与复用。先取得全部新成员，再原子保存批次、成员和匹配的接收端。`run_id` 在通知成员表中唯一，多进程竞争时只有首次建任务的事务取得归属。原管理 API 仍可返回点击范围内的全部账号。通知汇总的分母是本批新纳入且该接收端订阅的账号数。[执行入口和现有汇总](../internal/checkin/runs.go)

**汇总时机。** 首轮执行返回后写入 `first_pass_at`。成员都已完成或进入需要处理的状态时，封存一次汇总。建议从建批起最多等 15 分钟，覆盖现有 1 分钟和 5 分钟的常规复查。达到时限时如实列出「待执行 / 待核对」数量。进程中断导致 `first_pass_at` 缺失时，同一截止时间也能收尾。封存后的新状态进入执行记录，异常继续按账号提醒，每个接收端的汇总最多生成一次。若开启恢复订阅，先前告警的账号核实后可另收一条恢复消息。

**订阅范围。** 每个渠道按全部或指定站点、手动或定时触发筛选，默认全部。建批时保存订阅范围和接收端版本。混合批次先按接收端筛选成员，再计算数量、金额和明细，零匹配跳过该接收端。跨时区批次以成员的 `target_day` 和 `timezone` 分组，发送时间单独记录。

## 哪些状态值得提醒

| 持久化结果 | 汇总口径 | 单独提醒 |
| --- | --- | --- |
| `signed` | 新签 | 默认由批次汇总覆盖 |
| `already_signed` | 此前已签 | 同上 |
| `confirmed` | 已核实，新增领取归属未知 | 默认由批次汇总覆盖 |
| `needs_action` 或 `unknown` 且 `reason=paused` | 只计入汇总的 `paused`（已暂停） | 主动暂停默认静默 |
| 其余 `needs_action`、`unknown`，以及 `failed`、`expired` | 按状态分别计入需处理、待确认、失败、过期 | 首次进入本轮异常时提醒 |
| `pending`、`checking`、`submitting`、`verifying` | 截止时列为待执行或待核对 | 普通网络重试和暂时的 `no_record` 等待最终结果 |
| New API 有成功回执，`remote_day` 与 `target_day` 不同 | 保留两个日期，按实际运行状态归类 | 可立即提示「已计入另一日期」。随后同一任务查询不到目标日时，沿用这次异常 |

同一任务从异常进入核对、再次返回相同或不同的异常原因，都属于同一轮异常。告警标记跨越 `checking`、`verifying`，进入任一完成态才结束这轮异常。后续证据若把已核实结果改为 `unknown`，则开始新一轮告警。`confirmed → already_signed` 属于完成状态的细化，只更新仍未封存的汇总。勾选恢复订阅的接收端，在对应异常成功投递后才能投递恢复消息。前序异常仍在重试时，恢复消息保留依赖关系。前序异常取消或最终失败时，取消对应的恢复消息。

**奖励。** 复用现有 `Summary.add` 的规则，用本批首次落库为 `signed` 的成员还原 `NewlySigned`，每个 `run_id` 只计一次。`confirmed` 和 `already_signed` 可展示当日结果，新增奖励只来自新签。USD 使用已保存的十进制值，quota、数值原值和估算值标明来源。零奖励保留为零，缺失或无法折算时显示「金额未知」。通知只从数据库读取已提交的结果，AnyRouter 后补的估算仅进入尚未封存的汇总。[汇总实现](../internal/checkin/runs.go) · [AnyRouter 奖励补充](../internal/checkin/anyrouter.go)

## 事件如何从签到到达渠道

```mermaid
flowchart LR
    A["手动执行 / 到期扫描"] --> B["SQLite 登记批次、成员、订阅"]
    B --> C["现有签到与核对流程"]
    C --> D["同一事务保存任务结果和状态变更"]
    D --> E["生成账号提醒或封存批次汇总"]
    E --> F["每个接收端一条投递记录"]
    F --> G["后台发送器"]
    G --> H["Webhook / Telegram / 群机器人"]
    G --> I["结果、下次重试时间、投递历史"]
```

1. **事务内记录结果。** 在 SQLite 为 `runs` 的相关字段建立 `AFTER UPDATE` 触发器。只处理已加入通知批次、租约已释放、出现可报告结果或明确回执日期冲突的任务，追加到 `notification_run_changes`。保存生成顺序、任务 ID、结构化状态、原因码、目标日、回执日和时间。这样既覆盖 `Runner.finish`，也覆盖 `claim` 直接写入的过期或凭据变化，以及 AgentRouter 核对身份后对已确认结果的修正。保持触发器轻量，消息渲染和网络 I/O 都放在提交之后。[主要状态写入点](../internal/checkin/worker.go) · [AgentRouter 补充核对](../internal/checkin/agentrouter.go) · [身份修正](../internal/service/agentrouter_session.go)
2. **事务内生成投递记录。** 后台按变更序号处理，更新成员的异常轮次，给匹配的接收端插入持久化投递记录。处理标记与插入同事务提交。封存汇总时先消费该批已提交的变更，再在同一数据库快照读取成员结果、生成各接收端的汇总并设置 `closed_at`。进程在中途退出时可以重新执行这一步。
3. **事务外进行投递。** 在 `cmd/signplex/main.go` 启动独立后台循环，可由本地信号唤醒，启动时和每 5 秒也扫描到期记录。短事务领取一条记录并写入租约，释放数据库连接后才发送 HTTP。回写以投递 ID、租约所有者、接收端版本为条件。关停时停止领取，未能完成的记录在租约到期后恢复。远端渠道断线只改变通知的投递状态。[服务生命周期](../cmd/signplex/main.go) · [SQLite 写事务与单连接配置](../internal/store/store.go)

**Go 代码分工。** `internal/checkin` 负责建批和标记首轮执行结束。执行页与通知共用纯函数计算奖励和计数。新增 `internal/notification` 管理消息快照、渠道渲染和队列投递。五种发送器共用 `Send(ctx, destination, message)` 约定，返回厂商回执 ID 或分类错误，以及可选的重试等待时间。`internal/api` 处理配置和投递历史，`cmd/signplex` 注入数据库、时钟和代理路由，并与服务一起启动和停止后台循环。触发器写入若遇到本地数据库故障，状态事务整体回滚并沿用已有签到恢复机制。重投通知只操作投递记录。

### 数据库迁移

迁移 `020_notifications.sql` 将 SQLite v19 升至 v20。以下为表名和主要约束，既有 `runs` 与 `attempts` 仍是签到结果的来源。共享接收端的限流状态独立保存在 `notification_rate_limits`，手动重投通过 `cycle_attempts` 重置自动尝试预算并保留总尝试数。

| 表 | 主要字段与用途 |
| --- | --- |
| `notification_channels` | `id, kind, name, enabled, revision, routing_epoch, proxy_id, filters_json, config_box, rate_key, deleted_at`。一行对应一个接收端，`rate_key` 使用带密钥指纹识别共享限流额度的目标 |
| `notification_batches` | `id, trigger, created_at, first_pass_at, deadline_at, closed_at`。一个批次只封存一次 |
| `notification_batch_members` | `run_id PRIMARY KEY, batch_id, site_id, display_snapshot, last_change_id, alert_episode, alert_open, signed_in_batch`。固定成员与显示名称，持久化异常去重状态 |
| `notification_batch_targets` | `PRIMARY KEY(batch_id, channel_id)`，保存 `routing_epoch` 及站点范围、消息类别、显示偏好的快照 |
| `notification_run_changes` | 单调递增的 `id`、`run_id`、结果快照、`occurred_at, processed_at`。记录连续的异常与恢复，即使它们都发生在两次队列扫描之间 |
| `notification_deliveries` | `id, channel_id, routing_epoch, event_key, kind, batch_id, run_id, depends_on, payload, state, attempts, next_attempt_at, lease_owner, lease_until, last_http, last_error_code, sent_at`。`UNIQUE(channel_id, event_key)`。测试投递另存发起时的渠道 `revision` |
| `notification_delivery_attempts` | `delivery_id, attempt_no, started_at, finished_at, http_status, error_code, provider_message_id`。按投递和尝试序号唯一。领取租约时登记一次尝试，结束时写入结果。租约超时且缺少回执时，该次尝试记为结果未知 |

逻辑键分别为 `summary/<batch_id>`、`alert/<run_id>/<episode>` 和 `recovered/<run_id>/<episode>`。每次明确发起的测试使用独立测试 ID。投递 ID 是对外暴露的随机 `event_id`，同一条投递的所有重试复用它。为待消费变更、开放批次截止时间、投递状态及下次尝试时间、渠道历史建立索引。

升级从新建且命中启用渠道的任务开始订阅。无接收端时跳过建批。建议终态消息正文与尝试详情保留 30 天，已消费的变更按批清理。未完成投递保留至终态。批次封存标记、成员异常轮次、每个接收端的事件键和最终投递状态随对应任务保留，以便旧任务在正文清理后仍可正确去重和关联恢复提醒。人工重投窗口与正文保留期一致。

签到历史批量清理会跳过尚有通知待处理的任务。清理已结束任务时，移除成员和已处理变更，将投递的 `run_id` 置空，保留投递快照、依赖关系及事件键；混合批次的汇总正文不重写。投递正文及尝试仍按通知保留规则过期。已清理签到记录无法再触发核对或恢复事件。

## 首版五个渠道

| 渠道 | 管理员填写 | 发送与成功判定 |
| --- | --- | --- |
| 通用 Webhook | 目标 URL，可选 Bearer 和 HMAC 密钥 | `POST` 固定版本的 JSON，`2xx` 表示对端接收。附 `Idempotency-Key`，值为 `event_id` |
| Telegram | Bot Token、`chat_id`，可选话题 `message_thread_id` 和渠道代理 | 通过官方 Bot API 的 `sendMessage` 发纯文本，`chat_id` 按字符串保存，支持群组负 ID。要求 HTTP 成功且 `ok=true`。保留 `message_id` 供诊断。[Bot API](https://core.telegram.org/bots/api#sendmessage) |
| 飞书群机器人 | 机器人 Webhook，可选签名密钥、文本关键词 | 使用 `msg_type=text` 和 `content.text`。加签使用秒级时间戳，以 `timestamp + "\n" + secret` 作为 HMAC-SHA256 密钥，对空消息计算摘要并 Base64 编码，写入 JSON 的 `timestamp`、`sign`。以业务码 `code=0` 为准，兼容仅有旧字段 `StatusCode=0` 的响应。[飞书机器人协议](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot) |
| 钉钉群机器人 | 机器人 Webhook，可选加签密钥、文本关键词 | 使用 `msgtype=text` 和 `text.content`。加签使用毫秒时间戳，以 secret 为密钥计算 `HMAC-SHA256(timestamp + "\n" + secret)`，将摘要 Base64 编码，请求 URL 同时携带 `timestamp` 和经过 URL 编码的 `sign`。要求 `errcode=0`。[发群消息](https://open.dingtalk.com/document/orgapp/custom-bot-to-send-group-chat-messages) · [加签规则](https://open.dingtalk.com/document/robots/customize-robot-security-settings) |
| 企业微信群机器人 | 含 `key` 的群机器人 Webhook | 使用 `msgtype=text` 和 `text.content`，要求 `errcode=0`。按 UTF-8 字节控制内容长度，平台文本上限为 2048 字节。[企业微信群机器人协议](https://developer.work.weixin.qq.com/document/path/91770) |

原生机器人适配器同时验证 HTTP 和业务响应。缺失业务码的响应按协议错误处理。飞书、钉钉按各自安全设置生成签名，配置了安全关键词时将其加入固定文本前缀。每个接收端可选择现有代理，默认使用服务端出站网络。[代理路由实现](../internal/service/proxies.go)

**消息长度。** 群消息优先保留总数、异常数、金额和任务编号，再放按站点分组的明细。企业微信可采用 1800 UTF-8 字节的渲染预算，Telegram 遵守 `sendMessage` 的 4096 字符上限。超长列表缩为「另有 N 个账号，详见执行记录」，保证批次仍是一条消息。通用 Webhook 建议上限为 64 KiB，显式返回 `truncated` 和 `omitted_count`，总数始终覆盖该接收端的全部匹配成员。

### Webhook 契约

`schema_version=1`。公共字段为 `event_id, type, occurred_at, batch_id`。`type` 支持 `batch.summary`、`run.alert`、`run.recovered`、`channel.test`。汇总携带 `counts`、`new_reward_usd`、按订阅范围筛选的 `sites` 和截断信息。账号提醒携带对应 `run`。测试事件使用合成数据，`batch_id` 为 `null`。时间戳采用 RFC 3339 UTC，业务日期采用站点时区的 `YYYY-MM-DD`，金额统一为十进制字符串。

汇总的 `counts.total` 等于 `signed, already_signed, confirmed, failed, needs_action, unknown, expired, paused, pending` 各项之和，每个成员只归入一项。`paused` 是根据任务原因派生的统计项，优先于 `needs_action` 和 `unknown`。`pending` 包含仍在执行或核对的账号。例中有 `total=4`、`signed=1`、`already_signed=1`、`confirmed=1`、`unknown=1`，其余为零，`new_reward_usd` 为 `"0.25"`。每个站点分组带稳定的 `site_id`、目标日期和同口径计数。

```json
{
  "schema_version": 1,
  "event_id": "evt_example_812",
  "type": "run.alert",
  "occurred_at": "2026-11-29T01:25:00Z",
  "batch_id": "batch_example_42",
  "trigger": "scheduled",
  "run": {
    "id": 812,
    "site": "示例站",
    "account": "工作账号",
    "target_day": "2026-11-29",
    "remote_day": "2026-11-28",
    "timezone": "Asia/Shanghai",
    "state": "verifying",
    "reason": "date_mismatch"
  }
}
```

启用 HMAC 后发送 `X-SignPlex-Timestamp` 和 `X-SignPlex-Signature`。签名值为 `v1=<hex>`，计算 `HMAC-SHA256(secret, unix秒 + "." + 原始请求体字节)`。重投复用事件 ID 和序列化后的正文，每次请求重新计算时间戳和签名。接收方可以校验时间窗口和签名，并按 `event_id` 去重。

## 重试、限流与配置变化

- **投递状态**依次为 `pending → sending → sent`。可重试错误进入 `retry_wait`，次数用尽或确定的配置错误进入 `failed`，旧接收端失效时进入 `canceled`。建议单次 HTTP 超时 10 秒、租约 30 秒、每进程最多 4 个并发，同一渠道用数据库租约保证最多 1 条在途请求。可发送任务中优先处理异常提醒。
- **重试预算**建议自动尝试最多 6 次。首次立即发送，其余间隔为 30 秒、2 分钟、10 分钟、1 小时和 6 小时，并加少量正向抖动。连接中断、超时、HTTP 408、429、5xx 及厂商明确的临时错误可重试。凭据无效、群不存在、权限不足、签名配置错误直接记录原因。
- **平台限流**优先读取 HTTP `Retry-After` 与 Telegram 的 `parameters.retry_after`，下次尝试取平台要求和本地退避中较晚者。厂商在 HTTP 200 中返回的限流业务码同样触发渠道冷却。依据目标平台配额主动限速，钉钉和企业微信群机器人每个机器人每分钟最多 20 条。多个配置指向同一机器人时按目标指纹共享额度。单个目标限流时其他目标继续投递。
- **投递保证**为本地唯一入队、有限次数重试。接收端已收到消息但响应丢失时，Telegram 或群机器人可能出现重复消息。通用 Webhook 可用同一个幂等键消除这类重复。人工重投沿用原正文及 ID，并遵守正在生效的限流时间。
- **配置变更**使用 `revision` 检查并发编辑。改收件地址、群、Telegram Token、订阅可见范围或停用渠道时，递增 `routing_epoch`，取消旧版本尚未发出的记录。正式投递在发送前复核启用状态与 `routing_epoch`。管理员主动发起的 `channel.test` 可发往已保存但尚未启用的渠道，发送前仍须确认渠道存在且测试时的 `revision` 有效。已经送出的网络请求可能抵达原接收端。改显示名称或轮换同一 Webhook 的签名密钥可继续向该目标投递。删除渠道会终止新投递、清除密钥并保留限期内的脱敏历史。

## 管理界面、接口和凭据

在「全局设置」增加「通知渠道」，沿用现有设置页的列表、编辑弹框和代理选择交互。显示名称、渠道类型、启用状态、订阅范围、最近成功时间和失败原因。默认消息使用面板中的站点与账号显示名，可用任务编号代替账号名。编辑页提供消息类别、样例预览和「发送测试消息」。测试通过实际的目标渠道发送带测试标记的合成消息，可在正式通知启用前完成。投递历史可以按渠道、批次、任务和状态筛选。[设置页入口](../web/src/settings.tsx)

| 管理 API，统一位于 `/api/v1` | 行为 |
| --- | --- |
| `GET /notification-channels`、`POST /notification-channels` | 列举渠道，创建配置 |
| `PATCH /notification-channels/{id}`、`DELETE /notification-channels/{id}` | PATCH 在 JSON 中携带 `revision`，DELETE 使用 `?revision=N`。过期版本返回 409 |
| `POST /notification-channels/{id}/test` | 对已保存配置排入一条测试消息，返回 202 和 `delivery_id` |
| `GET /notification-deliveries`、`GET /notification-deliveries/{id}` | 分页查询及查看状态、尝试次数、安全错误码与下次发送时间 |
| `POST /notification-deliveries/{id}/retry` | 重投仍指向同一有效接收端的失败记录，同时点击只领取一次 |

例如，新建一个接收全部站点结果的 Telegram 群配置，可以向 `POST /api/v1/notification-channels` 提交以下对象。

```json
{
  "kind": "telegram",
  "name": "运维群",
  "enabled": false,
  "site_scope": "all",
  "triggers": ["manual", "scheduled"],
  "events": ["batch.summary", "run.alert"],
  "destination": { "bot_token": "<BOT_TOKEN>", "chat_id": "-1000000000000" }
}
```

创建返回 201、渠道 ID、`revision` 和脱敏配置。测试后可按该版本 PATCH 启用。配置列表与投递查询均使用现有管理鉴权组。完整 Webhook URL、Telegram Token、目标聊天 ID、Bearer 和签名密钥使用项目的 `secret.Vault` 加密，关联数据绑定渠道类型和 ID。读取接口返回目标摘要和密钥已设置标记，PATCH 省略敏感字段表示保留。厂商接口使用固定 HTTPS 域名，通用 Webhook 接受用户配置的地址，内网 HTTP 沿用项目的显式明文选项。发送器只请求保存的目标，关闭重定向。[管理路由](../internal/api/server.go) · [凭据加密](../internal/secret/secret.go)

对外消息采用字段白名单，只取账号显示名或任务编号、站点显示名、业务日期、状态、预定义原因及可信数值奖励。自定义接口返回的任意文本只留在本地执行记录。日志记录渠道 ID、投递 ID、耗时、HTTP 状态和稳定错误码。对厂商错误和 Go 传输错误先分类再落库，尤其要处理 Telegram 路径中的 Token 和群机器人 URL 查询参数中的密钥。

## 实施顺序与验收

| 阶段 | 交付内容 | 验收条件 |
| --- | --- | --- |
| 1. 批次与事件 | SQLite v20、批次归属、结果变更记录、封存和去重 | 手动单账号、站点批量、同轮跨站调度各自产生预期批次。重启、重复点击、历史核对均能保持原归属 |
| 2. 投递与渠道 | 独立发送器、通用 Webhook、Telegram、三种群机器人 | 使用本地 HTTP 测试服务校验五种请求格式、飞书和钉钉签名向量、HTTP 200 业务失败、429、重试与租约恢复 |
| 3. 管理操作 | 设置表单、密钥脱敏、筛选、测试发送、历史、人工重投 | 多渠道并行时互相隔离。修改订阅后，旧消息无法送到新群。测试消息只产生一条通知投递 |
| 4. 端到端验证 | 批次计数、跨日回执、业务日和故障恢复测试 | 4 个账号、1 个异常、2 个匹配渠道时共生成 4 条正式投递。跨日提示显示两个日期，新签奖励不含此前已签和已核实的金额 |

额外覆盖事务回滚、两进程争抢同一投递、服务在成功回包后中断、收件端连续离线、未结束任务超过汇总时限、批次中只有部分站点被订阅，以及 AgentRouter 身份修正后的新异常。升级已有库时核对历史签到数、奖励和凭据，首次开启渠道仅对随后新建的任务生效。
