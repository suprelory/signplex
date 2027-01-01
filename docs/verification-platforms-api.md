# 验证平台 API 参考

> 本页保留三家上游的协议与旧版调用示例，供配置时核对。数据库版本 28 起无内置平台，实际路径、鉴权、轮询间隔、配额与测试方式取决于[自定义配置](verification-platforms-design.md)。

SignPlex 使用 PigeonW、SolverQ 两家平台的余额查询和异步 Turnstile 任务接口，以及用户自建的 Cloudflare Solver 的健康检查和异步 Turnstile 任务接口。PigeonW 与 SolverQ 部分于 2026-12-20 对照 [PigeonW 接口文档](https://cloudflare.pigeonw.com/docs) 和 [SolverQ 使用文档](https://solver.000.moe/#docs) 核对，示例金额来自平台文档。Cloudflare Solver 部分于 2026-12-24 对照 [cloudflare-solver 接口文档](https://github.com/kyuphoenix/cloudflare-solver/blob/1c0a38bb16c567232ec2503d7816c376e0fbd8c7/docs/api.md) 及同一提交的服务端实现核对。

## 能力对照

| 文档列出的项目 | PigeonW | SolverQ | Cloudflare Solver |
| --- | --- | --- | --- |
| Cloudflare Turnstile | 支持 | 支持，提供同步和异步两种服务形式 | 支持，异步接口 |
| Google reCAPTCHA v2 | 未列出 | 未列出 | 未列出 |
| Google reCAPTCHA v3 | 支持 | 未列出 | 未列出 |
| Google reCAPTCHA Enterprise | 明确列出评分型 | 未列出 | 未列出 |
| Cloudflare 站点访问验证 | 有单独说明，并说明与其他项目组合时的计费 | 未列为独立服务 | 提供 `/cf_clearance`，SignPlex 未使用 |

「未列出」表示平台文档未给出对应接口。PigeonW 对 Enterprise 的说明限于评分型。

## 计费和结果保留

| 项目 | PigeonW | SolverQ | Cloudflare Solver |
| --- | --- | --- | --- |
| 额度单位 | 平台额度。进行中的任务会预占额度 | 积分。核对时 Turnstile 成功一次 1 积分，查询余额和任务结果均免费 | 无。自建服务不计费，也没有余额接口 |
| 结算 | 普通任务成功扣 1 次，包含前置 Cloudflare 验证的组合任务成功扣 2 次。平台判定失败或超时不扣费 | 失败、超时或 10 分钟内未领取结果的任务自动退还积分 | 不扣费。并行求解数受部署的 `MAX_BROWSERS × TABS` 限制，排队超时返回 `ERROR_NO_SLOT_AVAILABLE` |
| 结果保留 | 当前接口文档未注明保留时长 | 结果在服务端保留 5 分钟 | 结果保留 10 分钟，按 API Key 隔离 |

SolverQ 的 **5 分钟**用于描述结果可读取的时长，**10 分钟**出现在未领取结果的退费规则中。PigeonW 的 `billing_units` 描述一次操作的消耗。SignPlex 仅从余额接口读取剩余额度 `balance`，未按单次消耗推算余额。金额和期限以平台当期文档为准。

## 余额查询的鉴权

SignPlex 查询 PigeonW 余额时通过请求头传递平台令牌，查询 SolverQ 积分时通过 JSON 请求体传递。Cloudflare Solver 没有余额接口，改用[连接测试](#cloudflare-solver-连接测试)检查服务与密钥。

### PigeonW 余额与限额

| 项目 | 契约 |
| --- | --- |
| 方法及地址 | `GET https://cloudflare.pigeonw.com/balance` |
| 鉴权 | 请求头 `Authorization: Bearer <平台令牌>` |
| 请求体 | 无 |
| 成功标记 | 示例返回数值 `errorId: 0` |

以下是 PigeonW 返回的成功响应示例。SignPlex 校验成功标记后只保存 `balance` 数值和本次查询的时间。

```json
{
  "errorId": 0,
  "balance": 950,
  "quota_total": 1000,
  "quota_used": 50,
  "daily_limit": 0,
  "daily_used": 12,
  "rpm_limit": 30,
  "concurrency_limit": 5,
  "in_flight": 1,
  "expires_at": null
}
```

| 字段 | 含义 |
| --- | --- |
| `balance` | 平台返回的剩余额度，直接读取该字段 |
| `quota_total`、`quota_used` | 总额度、已用额度 |
| `daily_limit`、`daily_used` | 日限额、当日用量 |
| `rpm_limit`、`concurrency_limit`、`in_flight` | 每分钟请求限制、并发限制、当前在途数 |
| `expires_at` | 有效期信息，文档示例为 `null` |

### SolverQ 积分余额

| 项目 | 契约 |
| --- | --- |
| 方法及地址 | `POST https://solver.000.moe/getBalance` |
| 请求格式 | `Content-Type: application/json` |
| 鉴权 | JSON 请求体中的 `clientKey` |
| 成功标记 | 数值 `errorId: 0`，`balance` 为积分余额 |

请求体只需要 SolverQ 平台令牌。

```json
{
  "clientKey": "<平台令牌>"
}
```

SolverQ 余额查询的成功响应示例。

```json
{
  "errorId": 0,
  "errorCode": "",
  "errorDescription": "",
  "balance": 100
}
```

## Turnstile 任务接口

SignPlex 在服务端创建任务并查询结果。请求与响应字段可对照项目实现和上游参考实现。[SignPlex 平台客户端](../internal/verification/tasks.go) · [Octopus Plus 固定版本](https://github.com/suprelory/octopus-plus/tree/2158e125a61b63475d5ca79098fa4c6596bea16e/internal/turnstile)

### PigeonW 创建与查询

PigeonW 的余额、创建和结果接口均支持 GET 查询参数或 POST JSON。SignPlex 沿用 GET 和 `Authorization: Bearer <API Key>` 请求头，平台密钥不会进入 URL。下表列出项目向 `GET https://cloudflare.pigeonw.com/turnstile` 发送的参数。

| 查询参数 | 含义 |
| --- | --- |
| `url` | 验证组件所在页面的完整 URL，必填 |
| `sitekey` | 组件公开的 Site Key，必填 |
| `action` | 可选，组件的 action |
| `cdata` | 可选，组件的 cData |

```json
{"errorId":0,"taskId":"task-id"}
```

SignPlex 每隔 1 秒调用 `GET https://cloudflare.pigeonw.com/result?id=<taskId>`，使用相同 Bearer 鉴权。平台也接受 `taskId` 作为查询参数名。

```json
{"status":"processing"}
```

```json
{"errorId":0,"status":"ready","solution":{"token":"0.example-token"},"elapsed_time":7.12,"billing_units":1}
```

处理中可没有 `errorId`。失败时可没有 `status`，应先判断错误码。普通 Turnstile 成功示例没有 User-Agent。SignPlex 忽略 `elapsed_time` 和 `billing_units`，执行记录展示本地测得的耗时。

平台可选参数 `timeout` 范围为 10–180 秒，文档未注明默认值。官方 Python 示例在客户端最多等待约 210 秒。SignPlex 不传 `timeout`，每个平台本地最多等待 90 秒。平台明确返回 `ERROR_TIMEOUT` 时不扣费。本地停止等待时，上游任务可能仍在执行，最终扣费以平台结算为准。

### SolverQ 创建与查询

创建任务：`POST https://solver.000.moe/createTask`，`Content-Type: application/json`。

```json
{
  "clientKey":"<API Key>",
  "task":{
    "type":"TurnstileTaskProxyless",
    "websiteURL":"https://example.com/checkin",
    "websiteKey":"0x4AAAAAAA...",
    "metadata":{"action":"checkin","cdata":"optional-data"}
  }
}
```

`websiteURL`、`websiteKey` 必填；`metadata` 及其中的字段可选。此类型不接收代理配置。创建成功返回：

```json
{"errorId":0,"errorCode":"","errorDescription":"","taskId":"task-id"}
```

查询任务：`POST https://solver.000.moe/getTaskResult`，使用相同 JSON 格式，建议间隔 3 秒：

```json
{"clientKey":"<API Key>","taskId":"task-id"}
```

```json
{"errorId":0,"status":"processing"}
```

```json
{"errorId":0,"status":"ready","solution":{"token":"0.example-token","userAgent":"Mozilla/5.0 ..."}}
```

通常需 15–30 秒。token 只使用一次，有效期约 300 秒，应在取得后尽快提交。`solution.userAgent` 为求解所用 UA，需要匹配 UA 的站点应随该请求使用。SolverQ 也提供同步 `/solve`，本项目使用异步接口。

### Cloudflare Solver 创建与查询

Cloudflare Solver 由用户自行部署，请求发往保存的 API 地址，下文记为 `<API 地址>`，可带路径前缀。Solver 接受 `Authorization: Bearer`、`X-API-Key` 请求头和 `api_key` 查询参数三种鉴权方式。SignPlex 只使用 Bearer 请求头，密钥不会进入 URL。Solver 未设置 `API_KEY` 时接口开放，任意密钥都能通过鉴权。

SignPlex 向 `GET <API 地址>/turnstile` 发送下列参数，Solver 立即返回任务号。

| 查询参数 | 含义 |
| --- | --- |
| `url` | 验证组件所在页面的完整 URL，必填 |
| `sitekey` | 组件公开的 Site Key，必填 |
| `action` | 可选，组件的 action |
| `cdata` | 可选，组件的 cData |
| `timeout` | 单次求解预算。SignPlex 传 `90`，与本地等待上限一致 |

```json
{"errorId":0,"taskId":"18ee9164f540b6a4..."}
```

Solver 的 `timeout` 范围为 10–180 秒，不传时使用部署的默认值（`timeOut` 环境变量，默认 29 秒）。SignPlex 不传 `proxy`，求解走 Solver 自身配置的出口（`DEFAULT_PROXY`、WARP 或直连）。

SignPlex 每隔 1 秒调用 `GET <API 地址>/result?id=<taskId>`，使用相同 Bearer 鉴权。

```json
{"errorId":0,"status":"processing"}
```

```json
{"errorId":0,"status":"ready","solution":{"token":"1.example-token"},"elapsed_time":4.23}
```

处理中和完成的响应都必须带 `errorId`。Turnstile 结果不含 User-Agent，提交 token 的请求沿用全局 UA。SignPlex 忽略 `elapsed_time`。

token 在目标站点中的提交位置由该站点协议决定。New API 读取 URL 参数 `turnstile`；Sub2API 二开的字段需单独配置。平台返回 token 不等于目标站已完成签到。

### 任务失败

```json
{"errorId":1,"errorCode":"ERROR_CAPTCHA_UNSOLVABLE","errorDescription":"Workers could not solve the Captcha"}
```

PigeonW 下列任务错误随 HTTP 200 返回。执行记录中的 `verification_tasks[].result_code` 保留具体原因。

| PigeonW 错误码 | 结果码 | 含义 |
| --- | --- | --- |
| `ERROR_WRONG_PAGEURL` | `invalid_task` | 请求参数缺失或格式无效 |
| `ERROR_WRONG_CAPTCHA_ID` | `task_not_found` | 任务不存在或不属于当前平台账号 |
| `ERROR_PROXY_REQUIRED` | `proxy_required` | 目标站点触发整页 Cloudflare 验证，超出当前支持范围 |
| `ERROR_CF_CLEARANCE_FAILED` | `clearance_failed` | 前置 Cloudflare 验证失败 |
| `ERROR_TIMEOUT` | `platform_timeout` | 平台报告任务超时。本地等待超时记为 `timeout` |
| `ERROR_CAPTCHA_UNSOLVABLE` | `unsolvable` | 平台未能完成验证 |

| SolverQ 错误码 | 结果码 | 含义 |
| --- | --- | --- |
| `ERROR_CAPTCHA_UNSOLVABLE` | `unsolvable` | 平台未能完成验证 |
| `ERROR_TASKID_INVALID` | `task_expired` | 验证任务不存在或已过期 |
| `ERROR_INVALID_TASK_DATA` | `invalid_task` | 请求参数缺失或格式无效 |
| `ERROR_TASK_NOT_SUPPORTED` | `invalid_task` | 任务类型不受支持 |

SignPlex 继续将 SolverQ 的旧错误码 `ERROR_WRONG_CAPTCHA_ID`、`ERROR_TASK_NOT_FOUND` 归为 `task_expired`。PigeonW 返回 `ERROR_WRONG_CAPTCHA_ID` 时仍按该平台的任务归属规则解释。

Cloudflare Solver 的鉴权、参数和任务错误如下。它对未知路径返回 HTTP 404，错误码同为 `ERROR_WRONG_PAGEURL`，SignPlex 按 HTTP 状态区分路径错误和参数错误。

| Cloudflare Solver 响应 | 结果码 | 含义 |
| --- | --- | --- |
| HTTP 401，`ERROR_KEY_DOES_NOT_EXIST` | `key_invalid` | 密钥无效或缺失 |
| HTTP 404 | `endpoint_not_found` | 接口路径不存在，通常是 API 地址的路径前缀有误 |
| HTTP 200，`ERROR_WRONG_PAGEURL` | `invalid_task` | 缺少 url 或 sitekey，或参数格式错误 |
| HTTP 200，`ERROR_WRONG_CAPTCHA_ID` | `task_expired` | 任务不存在、不属于当前密钥或已过期 |
| HTTP 200，`ERROR_CAPTCHA_UNSOLVABLE` | `unsolvable` | Solver 未能完成验证 |
| HTTP 200，`ERROR_NO_SLOT_AVAILABLE` | `platform_busy` | 排队超时，暂无可用求解槽位 |
| HTTP 5xx | `platform_unavailable` | Solver 或其前置反向代理不可用 |
| 其他错误码 | `business_error` | 包括 `ERROR_PROXY_UNREACHABLE`。SignPlex 不传代理，正常不会出现 |

下面的公共错误码也适用于任务调用。不要将 `errorDescription` 或未知错误码原样写入日志，它们可能回显请求参数。

## 平台错误码

本节对照两家托管平台的公共错误码，Cloudflare Solver 的错误码见[任务失败](#任务失败)。PigeonW 给出了 HTTP 状态与业务码的对应关系。SolverQ 文档说明 `createTask`、`getTaskResult` 和 `getBalance` 通常以 HTTP 200 返回 `errorId` 和 `errorCode`，另在限流说明中列出 HTTP 429。同步接口 `/solve` 有单独的错误格式，SignPlex 未使用该接口。

| 含义 | PigeonW 文档 | SolverQ 文档 |
| --- | --- | --- |
| 令牌无效、已停用或过期 | HTTP 401，`ERROR_KEY_DOES_NOT_EXIST` | `ERROR_KEY_DOES_NOT_EXIST` |
| 账号被禁用或已过有效期 | HTTP 403，分别为 `ERROR_KEY_DENIED_ACCESS`、`ERROR_ACCOUNT_EXPIRED` | 公共错误表未单列这两种账号状态 |
| 额度不足 | HTTP 402，`ERROR_ZERO_BALANCE`，进行中的任务可能已预占额度 | `ERROR_ZERO_BALANCE`，可能是积分或令牌额度不足 |
| 平台繁忙 | HTTP 503，`ERROR_NO_SLOT_AVAILABLE` | `ERROR_NO_SLOT_AVAILABLE` |
| 平台维护或不可用 | HTTP 503，`ERROR_SERVICE_UNAVAILABLE` | `ERROR_SERVICE_UNAVALIABLE`，按文档原拼写 |

### 限流

余额查询、创建任务和轮询结果使用同一套分类。两家平台的 HTTP 429 响应中，只有下表对应平台的错误码可以细分原因。响应缺失、格式异常、超出大小限制或错误码无法识别时，统一记为 `rate_limit`。日志仅记录已识别的上游错误码。

| 平台 | 错误码 | 结果码 | 含义 |
| --- | --- | --- | --- |
| PigeonW | `ERROR_DAILY_LIMIT` | `daily_limit` | 已达到每日额度上限 |
| PigeonW | `ERROR_RATE_LIMIT` | `rpm_limit` | 已达到每分钟请求上限 |
| PigeonW | `ERROR_CONCURRENCY_LIMIT` | `concurrency_limit` | 已达到并发任务上限 |
| SolverQ | `ERROR_TOO_MUCH_REQUESTS` | `site_failure_limit` | 同一站点当日验证失败次数过多，北京时间次日 00:00 恢复 |

SolverQ 返回 HTTP 200 或 429 且 `errorCode` 为 `ERROR_TOO_MUCH_REQUESTS` 时，SignPlex 都会显示站点限制和恢复时间。恢复时间由 SolverQ 按北京时间计算，SignPlex 不会据此安排自动重试。

### 余额与日志

读余额时，同时检查 HTTP 状态、业务结果及数值字段。成功响应中的 `balance: 0` 是有效读数。额度不足、限流等查询失败时保留上次成功快照及其采集时间，最近测试结果单独更新。PigeonW 的两类 503 可依据业务码区分。SolverQ 的服务不可用错误码和 PigeonW 拼写不同，适配器应分别识别。

平台额度、目标站点的账号余额和签到奖励是三种独立的数据。SignPlex 中的展示和核对流程见[验证平台接入设计](verification-platforms-design.md)。

## Cloudflare Solver 连接测试

「测试连接」由 SignPlex 服务端依次发出两个请求。它不调用 `/turnstile`，不会创建任务或占用求解槽位。

1. `GET <API 地址>/health`，不携带密钥。要求返回 JSON，且 `status` 为 `ok`。
2. `GET <API 地址>/result?id=signplex-probe-<随机值>`，携带 Bearer 密钥。Solver 只有在鉴权通过后，才会对不存在的任务号返回 HTTP 200 和 `ERROR_WRONG_CAPTCHA_ID`。SignPlex 据此判定密钥已被接受，结果记为 `ok`。

健康检查的公开响应示例。

```json
{"status":"ok","dyno":"local","capacity":8,"available":8,"active":0}
```

第一步失败时不会发送密钥。第二步返回 HTTP 401 时记为 `key_invalid`，其他错误按[任务失败](#任务失败)中的 Cloudflare Solver 映射。下列结果码也适用于创建和轮询请求。

| 结果码 | 触发条件 |
| --- | --- |
| `invalid_url` | 保存的 API 地址无效 |
| `network` | 无法连接 API 地址 |
| `redirect` | 返回 3xx。SignPlex 不跟随重定向，避免密钥被转发到其他主机 |
| `invalid_response` | 2xx 响应不是预期的 JSON 或超出 64 KiB，或者健康检查、随机任务号的应答不符合 Solver 协议 |

测试结果写入平台的 `tested_at`、`last_result` 和 `last_http`，不生成额度快照。日志只记录结果码、HTTP 状态、阶段（如 `health`、`auth`）、已识别的上游错误码和网络错误类别，不记录 `errorDescription`。

## PigeonW 用量与服务状态

以下接口仅供参考，SignPlex 当前不会调用。

| 接口 | 范围与限制 |
| --- | --- |
| `GET /api/v1/usage?days=7` | Bearer 鉴权，返回当前平台账号的汇总用量。支持 1、7、14、30 天，默认 7 天。每账号每分钟最多 60 次，查询免费，成功请求会计入调用记录 |
| `GET /api/public/live`、`GET /api/public/status` | 公开的全站与各服务汇总数据，无需登录 |
