# 自定义 HTTP 签到

站点类型显示名称为「自定义 HTTP」，API 标识为 `custom-http`。适用于能通过 HTTP 接口和静态凭据完成签到、返回 JSON 结果的站点。每个站点保存一套请求和响应规则，下设多个账号，各账号独立保存凭据、签到计划和执行记录。

## 在页面中配置

1. 在「站点与账号」添加站点，选择「自定义 HTTP」，填写地址、时区和默认计划。
2. 选择 Cookie、Bearer Token、API Key 或 Cookie + CSRF 模板，或自行定义凭据字段及公共请求头。字段名如 `cookie`、`token`；真实值在添加账号时填写。
3. 配置状态查询和签到请求。路径以 `/` 开头，相对于站点部署目录；例如站点地址 `https://example.com/panel` 加路径 `/api/checkin` 得到 `https://example.com/panel/api/checkin`。查询参数在参数表中填写。
4. 按接口返回的 JSON 设置状态、成功、奖励和可选日期字段。字段路径用 `.` 分隔，例如 `data.checked`，数组可以用 `data.records.0.date`。
5. 如需显示余额，启用「签到成功后刷新余额」，填写 GET 路径、成功条件、余额字段和单位。
6. 添加账号，填入其 Cookie 或其他凭据，点「测试连接」检查配置和状态。随后可手动签到，或等待定时任务。

一个站点支持多账号；账号可继承站点计划、随机延迟窗口和代理，也可覆盖计划和选择独立代理。所有普通请求使用全局 User-Agent；Turnstile 平台若返回 UA，仅携带该验证 token 的请求使用平台返回的 UA。

## 请求模板

模板支持以下两种变量。

| 写法 | 含义 | 示例 |
| --- | --- | --- |
| `{{credentials.字段名}}` | 取当前账号在该站点已声明的凭据字段。将「字段名」替换为实际名称 | `Cookie: {{credentials.cookie}}`、`Authorization: Bearer {{credentials.token}}`、`X-API-Key: {{credentials.api_key}}`、`X-CSRF-Token: {{credentials.csrf}}` |
| `{{date}}` | 本次任务目标日期，按站点时区计算 | 查询参数 `date={{date}}` |

凭据字段名最长 64 个字符，以英文字母或下划线开头，后续可使用英文字母、数字和下划线。

变量可用于请求头值、查询参数值、表单值和 JSON 字符串。查询参数及表单会分别进行 URL 编码，JSON 值通过 JSON 编码器处理；Cookie 等凭据中的特殊字符不会改变请求结构。JSON 模板中的固定数字、布尔值、数组及对象会保留原类型；凭据替换结果始终是字符串。

请求地址、路径、参数名、请求头名、JSON 键名不支持变量。路径不接受外站 URL、查询字符串或相对目录跳转。接口专用请求头覆盖同名公共请求头。User-Agent、Accept、Content-Type、Host、连接及传输控制头、代理认证头和幂等键由系统管理。请求不跟随重定向。

状态查询及余额查询只支持 GET；执行签到支持 GET 或 POST。POST 可选择无请求体、JSON 对象或 `application/x-www-form-urlencoded` 表单。即使签到接口采用 GET，SignPlex 也将它作为写操作处理。

真实 Cookie、Token 等应放在账号凭据中。公共模板及接口配置会在管理 API 中返回；不要把真实凭据直接写入请求模板。常见认证头会校验是否引用了凭据变量。账号值存入加密凭据区，列表仅返回已配置字段的名称。更换凭据会整组替换，未填写的可选字段不会沿用旧值。

## 响应判定

| 配置 | 规则 |
| --- | --- |
| 状态查询成功条件 | 可选，例如 `success` 等于 `true`。配置后必须命中 |
| 签到状态字段 | 启用查询时必填；分别设置已签值与未签值 |
| 签到成功条件 | 必填，例如 `success` 等于 `true`，或 `code` 等于 `0` |
| 重复签到条件 | 可选，例如 `code` 等于 `"already_checked"` |
| 日期字段 | 可选，值应为与目标日期一致的 `YYYY-MM-DD` 字符串 |
| 奖励字段 | 查询及提交可各自配置；支持数字或短文本 |

匹配值使用 JSON 标量，区分 `true`、`"true"`、`1` 和 `"1"`。字段不存在、类型不匹配或结构异常都不会被当成明确未签。HTTP 200 本身不能代表签到成功。成功与重复条件同时命中会记录冲突，等待人工核实。

奖励可选择原值、USD 或 quota。quota 必须设置每美元数量，例如 `500000`：`250000 quota = 0.5 USD`。USD 换算结果在完成任务时保存，后续修改比例不重算旧奖励；原值奖励不参与美元合计。提交成功使用本次可信回执奖励，提交前查到已签使用查询奖励。失败回执的奖励不会沿用到下一次执行，数值 `0` 会保留；缺失或无法转换时显示「—」。余额只支持 USD 或 quota 换算，允许负余额。

未配置日期字段的状态响应只用于当天核对。跨日核对需要状态接口能查询目标日期，并返回该日期；可以在查询参数中引用 `{{date}}`。提交回执不含日期时，必须在目标日内收到才作为可信回执。

## 执行与恢复

手动签到、定时签到和失败重试共用同一账号、同一业务日期的一条任务，每次执行追加请求历史：

1. 检查本地当天记录。已有「签到成功」「已签到」「已核实」结果时直接返回，保留原来的奖励和成功类型。
2. 启用状态查询时，查询远端。明确已签即保存「已签到」；明确未签继续。查询失败或响应与规则不匹配时记录失败，不据此猜测未签。未配置查询时直接进入提交准备。
3. 构造请求并校验凭据及模板。需要 Turnstile 时获取新的 token，并在提交前再次查询已配置的状态接口。
4. 检查账号凭据版本、站点配置、启用状态、目标日期及任务租约，登记本次提交后发送一次请求。GET 签到也按写操作处理，不由 HTTP 客户端自动重放。
5. 回执明确满足成功条件和日期要求时，直接保存「签到成功」，不再强制查询状态；重复签到条件命中则保存「已签到」。成功后执行可选余额查询，余额失败不撤销签到成功。
6. 其他结果保存失败原因。网络异常、限流、远端服务错误、无法识别的响应及业务失败会重新执行完整流程，每轮最多 3 次（首次加两次自动重试），间隔分别为 1 分钟和 5 分钟。服务端 `Retry-After` 更长时按其要求等待。凭据、配置或权限问题需要修正后手动重试。

失败且有下次尝试时间时表示「等待重试」，不会提前发送最终失败通知。自动重试耗尽后保留失败；「立即签到」和执行记录中的「重新签到」可开启新一轮，历史总次数不清零。手动执行可提前进行本地退避中的重试，但不能绕过远端限流时间。每日任务只在目标业务日内提交，跨日停止旧任务的重试。

提交标记只记录提交历史，不会永久阻止重试。每次重新执行读取最新配置和凭据，历史保留当次配置版本、凭据版本、触发方式、执行序号、HTTP 状态和脱敏网络错误。修改凭据或配置不自动重签已成功任务；执行中配置或凭据变化会阻止使用过时信息提交。

「只读核对」使用当前配置查询，不提交、不消耗执行次数；未签或查询失败时保留原来的失败原因与重试计划，本次查询结果追加到历史。查询确认已签时结束任务并取消重试。未配置查询时没有只读核对入口。

超时或连接中断不代表原站没有完成签到。有状态查询时，下轮会先查询；没有查询接口或其状态存在延迟时，重试可能重复到达原站，可配置原站的重复签到回执条件将其识别为已签到。

升级时，已有可信成功回执的未完成任务直接完成；其余旧「核对中／待确认」任务按原因转换为失败或等待重试。恢复执行前检查目标日期，过期任务不重新提交。失败和请求历史均保留。

「测试连接」只调用状态 GET，不签到、不刷新余额、不创建验证任务；没有状态查询时仅返回本地配置检查结果。打开账号总览和执行记录不会触发账号余额请求。

## Turnstile

若接口要求 Turnstile，在站点中开启「提交签到前获取验证结果」，填写 Site Key、可选验证页面路径、action/cData，以及 token 位置和字段名。支持查询参数、JSON 顶层字段和表单字段；字段不能与签到模板中已有字段冲突。

平台启用与 API Key 由「全局设置」控制。两家都启用时优先 PigeonW，失败再尝试 SolverQ。查询到已签、测试连接和只读核对均不会调用平台。token 仅用于本次提交，不持久保存；历史记录中只保留平台调用结果。

自定义接口要求显式提供验证参数，不探测 New API 的 `/api/status`，也不根据提交失败猜测验证参数。验证配置或凭据错误时记录失败，需要修正后重新签到；重新执行时获取新的 token。仅支持接口层 Turnstile，不提供浏览器登录、reCAPTCHA、动态 JS 签名、自动获取 CSRF 或 Cookie 轮换。CSRF 如每次变化，应手动更新凭据或使用专门适配器。

## 管理 API 示例

以下是站点创建请求 `POST /api/v1/sites`。它假设查询返回 `{"success":true,"data":{"checked":false,"date":"2026-11-29"}}`，签到返回 `{"success":true,"data":{"reward":250000,"date":"2026-11-29"}}`。

```json
{
  "name": "示例站点",
  "kind": "custom-http",
  "base_url": "https://example.com/panel",
  "timezone": "Asia/Shanghai",
  "default_cron": "20 8 * * *",
  "random_delay_minutes": 20,
  "custom_http": {
    "credential_fields": [
      { "name": "cookie", "label": "Cookie", "required": true },
      { "name": "csrf", "label": "CSRF Token", "required": true }
    ],
    "headers": {
      "Cookie": "{{credentials.cookie}}",
      "X-CSRF-Token": "{{credentials.csrf}}"
    },
    "status": {
      "request": {
        "method": "GET", "path": "/api/checkin/status",
        "query": { "date": "{{date}}" }
      },
      "success": { "field": "success", "value": true },
      "rule": { "field": "data.checked", "signed_value": true, "unsigned_value": false },
      "date_field": "data.date",
      "reward_field": "data.reward_today"
    },
    "submit": {
      "request": {
        "method": "POST", "path": "/api/checkin",
        "body_type": "json", "json": { "date": "{{date}}" }
      },
      "success": { "field": "success", "value": true },
      "duplicate": { "field": "code", "value": "already_checked" },
      "date_field": "data.date",
      "reward_field": "data.reward"
    },
    "reward": { "unit": "quota", "quota_per_usd": "500000" },
    "balance": {
      "request": { "method": "GET", "path": "/api/profile" },
      "success": { "field": "success", "value": true },
      "field": "data.balance", "unit": "usd"
    }
  }
}
```

添加账号使用 `POST /api/v1/sites/{site_id}/accounts`：

```json
{
  "name": "工作账号",
  "custom_credentials": {
    "cookie": "sid=YOUR_COOKIE_VALUE",
    "csrf": "YOUR_CSRF_TOKEN"
  }
}
```

更新站点复用 `PATCH /api/v1/sites/{site_id}`，提交完整的 `custom_http` 对象。更新凭据复用 `PUT /api/v1/sites/{site_id}/accounts/{account_id}/credential`，提交完整的 `custom_credentials`。禁止与 `token`、`auth_token`、`refresh_token`、用户名密码等其他类型凭据混用。

当天未完成的自定义 HTTP 任务可通过 `POST /api/v1/runs/{run_id}/retry` 重新签到，返回当前任务结果。`POST /api/v1/runs/{run_id}/verify` 保持只读语义。任务详情新增 `execution_count`（历史执行总次数）、`retry_count`（本轮失败次数）、`retry_not_before`（原站要求的最早重试时间），请求历史增加 `execution_no`、`trigger_mode`、`config_revision` 和脱敏的 `network_cause`。

数据库升级到版本 19，保留已有站点、账号和执行历史；新增自定义规则表、凭据字段名称元数据和实际请求方法记录。无需更改原有站点配置。
