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

奖励可选择原值、USD 或 quota。quota 必须设置每美元数量，例如 `500000`：`250000 quota = 0.5 USD`。USD 换算结果在确认任务时保存，后续修改比例不重算旧奖励；原值奖励不参与美元合计。已信任提交回执中的奖励优先于后续查询奖励，数值 `0` 会保留；缺失或无法转换时显示「—」。余额只支持 USD 或 quota 换算，允许负余额。

未配置日期字段的状态响应只用于当天核对。跨日核对需要状态接口能查询目标日期，并返回该日期；可以在查询参数中引用 `{{date}}`。提交回执不含日期时，必须在目标日内收到才作为可信回执。

## 执行与恢复

启用状态查询时：

1. 查询状态。已签即结束；只有明确未签才继续。
2. 构造请求，校验凭据及模板。需要 Turnstile 时先获取 token，再复查状态。
3. 检查账号凭据版本、站点配置、启用状态和目标日期，登记一次提交后发送请求。
4. 解析回执，然后再次查询状态确认。如果状态接口仍显示未签到，系统会安排复查。在等待期间点击「立即签到」或执行记录里的「只读核对」也可以立即查询一次。
5. 本次任务成为「签到成功」或「已核实」后，执行可选余额查询并保存快照。

关闭状态查询时，只有明确成功或重复回执才确认任务；超时、响应丢失、应用退出或无法解析时保留不确定状态。再次点击签到不会重放当天已登记的提交，需在原站查看结果。

登记过的自定义签到请求只提交一次，包括 GET 签到。核对沿用提交时保存的请求、查询成功条件和日期字段。如果公共请求头、状态查询请求、查询成功条件、日期字段和状态字段都与提交时一致，未确认的任务会采用修正后的已签值和未签值。例如将 `can_spin` 的已签值从 `true` 改为 `false` 后，原任务可以通过同一状态接口核实。提交时连接中断、随后查到目标日已签的任务记为「已核实」。

更换账号凭据后，旧任务不能用新凭据确认。修改站点规则后，不使用旧任务快照中的余额模板刷新当前余额。

「测试连接」只调用状态 GET，不签到、不刷新余额、不创建验证任务；没有状态查询时仅返回本地配置检查结果。打开账号总览和执行记录不会触发账号余额请求。

## Turnstile

若接口要求 Turnstile，在站点中开启「提交签到前获取验证结果」，填写 Site Key、可选验证页面路径、action/cData，以及 token 位置和字段名。支持查询参数、JSON 顶层字段和表单字段；字段不能与签到模板中已有字段冲突。

平台启用与 API Key 由「全局设置」控制。两家都启用时优先 PigeonW，失败再尝试 SolverQ。查询到已签、测试连接和只读核对均不会调用平台。token 仅用于本次提交，不持久保存；历史记录中只保留平台调用结果。

自定义接口要求显式提供验证参数，不探测 New API 的 `/api/status`，也不在不确定的提交失败后猜测参数并重复提交。仅支持接口层 Turnstile，不提供浏览器登录、reCAPTCHA、动态 JS 签名、自动获取 CSRF 或 Cookie 轮换。CSRF 如每次变化，应手动更新凭据或使用专门适配器。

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

数据库升级到版本 19，保留已有站点、账号和执行历史；新增自定义规则表、凭据字段名称元数据和实际请求方法记录。无需更改原有站点配置。
