# PigeonW 与 SolverQ 平台 API 参考

2026-11-28 分别登录两家平台，核对 PigeonW「接口文档」和 SolverQ「使用文档」的正文、计费说明、示例及错误表。下文按平台能力、账务规则、余额查询和异常处理整理。JSON 金额取自文档示例，本次只访问文档页面。[PigeonW 接口文档](https://cloudflare.pigeonw.com/#/docs) · [SolverQ 使用文档](https://solver.000.moe/#docs)

## 能力对照

| 文档列出的项目 | PigeonW | SolverQ |
| --- | --- | --- |
| Cloudflare Turnstile | 支持 | 支持，提供同步和异步两种服务形式 |
| Google reCAPTCHA v2 | 未列出 | 未列出 |
| Google reCAPTCHA v3 | 支持 | 未列出 |
| Google reCAPTCHA Enterprise | 明确列出评分型 | 未列出 |
| Cloudflare 站点访问验证 | 有单独说明，并说明与其他项目组合时的计费 | 未列为独立服务 |

「未列出」表示登录态文档没有给出相应能力的契约。PigeonW 对 Enterprise 的说明限于评分型，最终是否接受验证结果由目标站决定。[PigeonW 接口文档](https://cloudflare.pigeonw.com/#/docs) · [SolverQ 使用文档](https://solver.000.moe/#docs)

## 计费和结果保留

| 项目 | PigeonW | SolverQ |
| --- | --- | --- |
| 额度单位 | 平台额度。进行中的任务会预占额度 | 积分。文档标价为 Turnstile 成功一次 1 积分，查询余额免费 |
| 结算 | 组合成功时，结果中的 `billing_units` 表示实际扣费单位。组合失败不交付部分结果，也不扣费 | 失败、超时或 10 分钟内未领取结果的任务自动退还积分 |
| 结果保留 | 文档给出的默认保留时间为任务结束后 10 分钟 | 结果在服务端保留 5 分钟 |

SolverQ 的 **5 分钟**用于描述结果可读取的时长，**10 分钟**出现在未领取结果的退费规则中。PigeonW 的 `billing_units` 描述一次操作的消耗，账户剩余额度由余额接口的 `balance` 表示。金额和期限以平台当期文档为准。[PigeonW 接口文档](https://cloudflare.pigeonw.com/#/docs) · [SolverQ 使用文档](https://solver.000.moe/#docs)

## 余额查询的鉴权

网页登录会话用于进入控制台阅读文档。两家的余额 API 都使用各自的平台令牌，但传递位置不同。服务端可据下表选择请求格式。[PigeonW 接口文档](https://cloudflare.pigeonw.com/#/docs) · [SolverQ 使用文档](https://solver.000.moe/#docs)

### PigeonW 余额与限额

| 项目 | 契约 |
| --- | --- |
| 方法及地址 | `GET https://cloudflare.pigeonw.com/balance` |
| 鉴权 | 请求头 `Authorization: Bearer <平台令牌>` |
| 请求体 | 无 |
| 成功标记 | 示例返回数值 `errorId: 0` |

登录态接口文档给出的成功响应如下。[PigeonW 接口文档](https://cloudflare.pigeonw.com/#/docs)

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

请求体只需要 SolverQ 平台令牌。[SolverQ 使用文档](https://solver.000.moe/#docs)

```json
{
  "clientKey": "<平台令牌>"
}
```

使用文档给出的成功响应如下。[SolverQ 使用文档](https://solver.000.moe/#docs)

```json
{
  "errorId": 0,
  "errorCode": "",
  "errorDescription": "",
  "balance": 100
}
```

## Turnstile 任务接口

以下为本项目使用的异步任务契约。接口来源为两家的官方文档；调用方式也可对照 [Octopus Plus 求解适配器](https://github.com/suprelory/octopus-plus/tree/main/internal/turnstile)。本项目不调用其他验证码或站点 clearance 接口。

### PigeonW 创建与查询

创建任务：`GET https://cloudflare.pigeonw.com/turnstile`，使用请求头 `Authorization: Bearer <API Key>`。

| 查询参数 | 含义 |
| --- | --- |
| `url` | 验证组件所在页面的完整 URL，必填 |
| `sitekey` | 组件公开的 Site Key，必填 |
| `action` | 可选，组件的 action |
| `cdata` | 可选，组件的 cData |

```json
{"errorId":0,"taskId":"task-id"}
```

查询任务：`GET https://cloudflare.pigeonw.com/result?id=<taskId>`，使用相同 Bearer 鉴权，建议间隔 1 秒。

```json
{"status":"processing"}
```

```json
{"errorId":0,"status":"ready","solution":{"token":"0.example-token"}}
```

处理中可没有 `errorId`；失败时可没有 `status`，应先判断错误码。成功结果不包含 User-Agent。[PigeonW 文档](https://cloudflare.pigeonw.com/#/docs)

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

通常需 15–30 秒。token 只使用一次，有效期约 300 秒，应在取得后尽快提交。`solution.userAgent` 为求解所用 UA，需要匹配 UA 的站点应随该请求使用。SolverQ 也提供同步 `/solve`，本项目使用异步接口。[SolverQ 文档](https://solver.000.moe/#docs)

token 在目标站点中的提交位置由该站点协议决定。New API 读取 URL 参数 `turnstile`；Sub2API 二开的字段需单独配置。平台返回 token 不等于目标站已完成签到。

### 任务失败

```json
{"errorId":1,"errorCode":"ERROR_CAPTCHA_UNSOLVABLE","errorDescription":"Workers could not solve the Captcha"}
```

| 错误码 | 处理 |
| --- | --- |
| `ERROR_CAPTCHA_UNSOLVABLE` | 本平台验证失败，可尝试另一家已启用的平台 |
| `ERROR_WRONG_CAPTCHA_ID` | 任务不存在或结果已过期 |
| `ERROR_INVALID_TASK_DATA` | 检查页面 URL、Site Key 及可选参数 |
| `ERROR_TASK_NOT_SUPPORTED` | 任务类型不受支持 |

下面的公共错误码也适用于任务调用。不要将 `errorDescription` 或未知错误码原样写入日志，它们可能回显请求参数。

## 平台错误码

以下摘自两家文档的公共错误表。PigeonW 在表中给出了 HTTP 状态与业务码的对应关系。SolverQ 将通用业务码和同步服务的 HTTP 状态分表说明，未说明余额接口会返回同步服务表中的全部状态。[PigeonW 错误码](https://cloudflare.pigeonw.com/#/docs) · [SolverQ 错误码和常见问题](https://solver.000.moe/#docs)

| 含义 | PigeonW 文档 | SolverQ 文档 |
| --- | --- | --- |
| 令牌无效、已停用或过期 | HTTP 401，`ERROR_KEY_DOES_NOT_EXIST` | `ERROR_KEY_DOES_NOT_EXIST` |
| 账号被禁用或已过有效期 | HTTP 403，分别为 `ERROR_KEY_DENIED_ACCESS`、`ERROR_ACCOUNT_EXPIRED` | 公共错误表未单列这两种账号状态 |
| 额度不足 | HTTP 402，`ERROR_ZERO_BALANCE`，进行中的任务可能已预占额度 | `ERROR_ZERO_BALANCE`，可能是积分或令牌额度不足 |
| 平台繁忙 | HTTP 503，`ERROR_NO_SLOT_AVAILABLE` | `ERROR_NO_SLOT_AVAILABLE` |
| 平台维护或不可用 | HTTP 503，`ERROR_SERVICE_UNAVAILABLE` | `ERROR_SERVICE_UNAVALIABLE`，按文档原拼写 |

读余额时，同时检查 HTTP 状态、业务结果及数值字段。成功响应中的 `balance: 0` 是有效读数。收到 `ERROR_ZERO_BALANCE` 是一次业务失败，缺少新的余额读数，应保留上次成功快照。PigeonW 的两类 503 可依据业务码区分。SolverQ 的服务不可用错误码和 PigeonW 拼写不同，适配器应分别识别。

平台额度、目标站点的账号余额和签到奖励是三种独立的数据。SignPlex 中的展示和核对流程见[验证平台接入设计](verification-platforms-design.md)。
