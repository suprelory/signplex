# 签到结果通知

支持通用 Webhook、Telegram Bot、飞书群机器人、钉钉群机器人和企业微信群机器人。同种渠道可添加多个接收端，各自独立配置订阅范围、消息类别和发送代理。

## 添加接收端

进入「全局设置 → 消息通知 → 添加渠道」，填写名称、渠道类型与接收端配置：

| 渠道 | 填写内容 | 成功判定与协议说明 |
| --- | --- | --- |
| 通用 Webhook | URL，可选 Bearer Token、HMAC 密钥（内网 HTTP 需显式允许明文） | `POST` JSON，HTTP `2xx`；附带 `Idempotency-Key`（同 `event_id`） |
| Telegram Bot | Bot Token、`chat_id`（群组可为负数），可选话题 ID | 官方 `sendMessage`（`parse_mode=HTML`），HTTP 成功且 `ok=true`（上限 4096 字符） |
| 飞书群机器人 | 官方 Webhook，可选签名密钥与关键词 | `msg_type=interactive` 消息卡片，HMAC-SHA256 秒级加签，要求 `code=0`（兼容 `StatusCode=0`） |
| 钉钉群机器人 | 含 `access_token` 的官方 Webhook，可选签名密钥与关键词 | `msgtype=markdown`，HMAC-SHA256 毫秒级加签，要求 `errcode=0` |
| 企业微信群机器人 | 含 `key` 的官方 Webhook | `msgtype=markdown`，要求 `errcode=0`（按 3800 UTF-8 字节渲染预算截断） |

新渠道默认关闭正式通知。建议先保存并点「测试」（会发送带测试标记的真实消息），验证通过后再启用。URL、聊天 ID、Token 和密钥均加密保存，编辑时留空保留原值，可单独清除 Bearer 或签名密钥。停用与删除位于渠道的更多菜单。

## 订阅与消息

默认订阅全部站点的手动与定时签到，接收批次汇总和异常提醒；可按站点、触发方式筛选，并可选开启异常恢复提醒或用任务编号代替账号名。

- **批次划分**：单账号「立即签到」独立成批；「站点签到」为本次新建任务成批；一轮定时扫描跨站成批。重复点击、重试、重启和只读核对沿用原批次，测试连接不发通知。
- **汇总封存**：每接收端每批最多一条汇总，仅统计其订阅成员。首轮完成且成员全部结束或需处理时封存，最长等待 15 分钟；超时如实列出待执行/待核对数量。
- **异常与恢复**：失败、待确认、需处理、过期及 New API 跨日回执均会触发异常提醒（主动暂停静默；Custom 等待自动重试时不提前告警）。同一任务反复核对归属同一轮异常；开启恢复提醒时，仅在对应异常成功投递后发送。
- **奖励口径**：本批新领奖励仅累加新签任务（已签与核实成功不重复计入）。保留精确美元金额，Sub2API 数值奖励按 USD 参与汇总，缺失或不可换算显示「金额未知」（区分明确的 0）。

### 聊天渠道的消息排版

Telegram、飞书、钉钉和企业微信按站点、目标日和时区分组。每个站点组只显示一次站点名，每个账号单独成段。优先显示有异常的站点和账号。可以在渠道编辑窗口展开「消息样例」，切换「使用任务编号代替账号显示名」查看隐藏效果。预览不会发送消息。通用 Webhook 仍接收下文约定的 JSON。

```text
⚠️ SignPlex · 签到汇总（1 项异常 / 共 4 个）
方式：定时签到
目标日：2026-12-26
时区：Asia/Shanghai
完成：新签 1 · 已签 1 · 已核实 1
异常：需处理 1
本批新领：$0.25

站点：星河 API
账号：工作账号
状态：⚠️ 需处理
原因：凭据无效
任务：#812

账号：主账号
状态：✅ 新签
奖励：$0.25

站点：云帆服务
账号：日常账号
状态：✅ 已核实

账号：备用账号
状态：☑️ 已签
```

汇总只列出数量大于零的状态。目标日和时区一致时在开头显示一次，存在差异或保存的明细已截短时，在各站点下分别显示。Custom 等待自动重试的账号计入「处理中」，有可用时间时按站点时区显示「下次重试」，跨日时附日期。

异常提醒会给出处理建议。原站回执跨日时，目标日、回执日和时区会连续分行显示。恢复提醒仅展示最新结果和可用的奖励，不重复此前的异常原因和建议。隐藏账号时，每个账号段只显示一次任务编号。

消息过长时仍保留完整统计，优先为各站点的异常账号留出空间。放不下的账号整段省略，消息末尾会注明省略的账号总数，可在「执行记录」查看详情。

## 投递历史与重试

点击「投递历史」可按渠道、批次、任务和状态筛选，查看摘要、尝试次数、HTTP 状态、安全错误码和下次重试时间；失败记录在正文保留期内支持「重投」（不重新签到）。

勾选当前页的记录，或用「全选本页」选中本页所有可删除的记录，再点击「批量删除」并确认。每次最多删除 100 条，只允许删除已发送、失败和已取消的记录。删除后列表会刷新，消息正文和发送尝试详情无法恢复。系统保留通知去重和恢复提醒所需的状态。

- **投递调度**在服务启动时检查队列。本进程产生签到结果、提交渠道测试或手动重投后，会立即唤醒发送程序。同一条消息要等到重试时间、渠道发送间隔和限流冷却时间都满足后才能发送。后台按最早可发送时间、批次汇总截止时间和发送租约到期时间中最早的一项安排下次检查。
- **空闲检查**每 30 秒执行一次，用于发现其他进程写入的任务。跨进程新增的消息可能需要等待约 30 秒才被发现。实际投递时间还受渠道限流、并发和网络状况影响。
- **并发与重试**：单次发送超时 10 秒，全局最多 4 并发，同一渠道最多 1 条在途请求。网络错误、HTTP 408/429/5xx 与平台临时错误最多自动尝试 6 次（约 30 秒、2 分钟、10 分钟、1 小时、6 小时退避，优先遵守 `Retry-After`）。钉钉与企业微信按共享目标限速（每机器人至少间隔 3 秒）。
- **保留与变更**：正文与尝试详情保留 30 天，去重状态随任务保留。修改接收端地址、订阅范围或停用渠道会取消旧队列未发记录；删除渠道清除密钥并保留脱敏历史。

## Webhook 接收约定

请求为 `POST application/json`，不跟随重定向。`schema_version` 固定为 `1`，事件类型包括 `batch.summary`、`run.alert`、`run.recovered`、`channel.test`，公共字段为 `event_id`、`type`、`occurred_at`（UTC RFC 3339）和 `batch_id`。汇总的 `counts.total` 为 `signed`、`already_signed`、`confirmed`、`failed`、`needs_action`、`unknown`、`expired`、`paused`、`pending` 之和，金额为十进制字符串，超长时标明 `truncated` 和 `omitted_count`。

配置 HMAC 时附带 `X-SignPlex-Timestamp`（Unix 秒）和 `X-SignPlex-Signature`（`v1=<hex>`）：

```text
HMAC-SHA256(secret, timestamp + "." + 原始请求体字节)
```

接收端应按原始字节校验签名与时间窗口，并依据 `event_id` 去重。

## 管理 API

所有接口位于 `/api/v1` 鉴权组内：

| 接口 | 说明 |
| --- | --- |
| `GET /notification-channels`、`POST /notification-channels` | 列举与创建渠道 |
| `PATCH /notification-channels/{id}`、`DELETE /notification-channels/{id}` | 修改（JSON 传 `revision`）与删除（`?revision=N`），版本过期返回 409 |
| `POST /notification-channels/{id}/test` | 排入一条测试消息，返回 202 与 `delivery_id` |
| `GET /notification-deliveries`、`GET /notification-deliveries/{id}` | 分页查询与查看投递详情 |
| `POST /notification-deliveries/{id}/retry` | 手动重投失败记录 |
| `DELETE /notification-deliveries/{id}` | 删除单条已结束的投递历史，成功返回 204 |
| `POST /notification-deliveries/batch-delete` | JSON 传入 `{"ids":["投递编号"]}`，每次 1–100 条。成功返回 204，存在仍在投递的记录时返回 409，存在找不到或已删除的记录时返回 404。失败时整批保留 |

创建 Telegram 渠道示例（`POST /api/v1/notification-channels`）：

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
