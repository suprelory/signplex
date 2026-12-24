# Custom 签到

Custom 适用于通过 HTTP 接口和静态凭据完成签到、返回 JSON 结果的站点。管理 API 中的 `kind` 值为 `custom-http`。每个站点保存一套请求与响应规则，下设多个账号独立保存凭据、计划和执行记录。

## 在页面中配置

1. 在「站点与账号」添加站点，选择「Custom」，填写地址、时区和默认计划。
2. 选择预设凭据模板（Cookie、Bearer Token、API Key 或 Cookie + CSRF）或自定义凭据字段与公共请求头；真实凭据在添加账号时填写。
3. 配置状态查询和签到请求。路径以 `/` 开头并相对于站点部署目录（如 `https://example.com/panel` + `/api/checkin`）。
4. 按响应 JSON 配置状态、成功、奖励和可选日期字段（点分路径，如 `data.checked`、`data.records.0.date`）。
5. 如需显示余额，启用「签到成功后刷新余额」并填写 GET 路径、成功条件、余额字段与单位。
6. 添加账号填入凭据，点「测试连接」检查后即可手动或定时签到。

## 请求模板

支持两种模板变量：

| 变量 | 含义 | 示例 |
| --- | --- | --- |
| `{{credentials.字段名}}` | 当前账号已声明的凭据字段（字段名最长 64 字符，字母/下划线开头） | `Cookie: {{credentials.cookie}}`、`Authorization: Bearer {{credentials.token}}` |
| `{{date}}` | 任务目标日期（按站点时区计算，`YYYY-MM-DD`） | 查询参数 `date={{date}}` |

- 变量可用于请求头值、查询参数值、表单值与 JSON 字符串（自动按位置编码，不破坏结构）；不支持用于地址、路径、参数名、头名或 JSON 键名。
- 状态与余额查询仅支持 GET。签到支持 GET 或 POST（无请求体、JSON 或 `application/x-www-form-urlencoded`），两者均按写操作处理。HTTP 客户端不会自动重放签到请求，任务失败后仍可能[重试整个流程](#执行与恢复)。请求不跟随重定向。
- 真实凭据须存于账号凭据区（加密保存，更换时整组替换），不要写入公共模板。

## 响应判定

| 配置 | 规则 |
| --- | --- |
| 状态查询成功条件 | 可选，如 `success = true`，配置后须命中 |
| 签到状态字段 | 启用查询时必填，分别设置已签值与未签值 |
| 签到成功条件 | 必填，如 `success = true` 或 `code = 0` |
| 重复签到条件 | 可选，如 `code = "already_checked"` |
| 日期字段 | 可选，须匹配目标日 `YYYY-MM-DD` 字符串 |
| 奖励字段 | 查询与提交可分别配置，支持数字或短文本 |

- 匹配按 JSON 标量严格区分类型（`true` / `"true"` / `1` / `"1"`）。缺字段、类型不符或结构异常不视为明确未签；HTTP 200 不能单独代表成功；成功与重复同时命中记冲突。
- 奖励支持原值、USD 或 quota（配置 `quota_per_usd`，完成时持久化换算结果，原值不计入美元总额，显式 `0` 保留，缺值显示「—」）。余额支持 USD 或 quota，允许负值。
- 未配置日期字段的状态响应仅用于当天核对；跨日核对需接口支持按 `{{date}}` 查询并返回对应日期。

## 执行与恢复

1. 当天已有「签到成功 / 已签到 / 已核实」记录时直接返回。
2. 启用状态查询时先查远端：明确已签直接结束，明确未签继续，异常则记失败不猜测未签。
3. 校验凭据与模板；若启用 Turnstile 则先获取新 token 并复查状态。
4. 事务内复核配置、凭据版本、启停与租约后发送一次签到请求。
5. 命中成功条件且日期有效记「签到成功」并刷新可选余额；命中重复条件记「已签到」。
6. 网络异常、限流、5xx 或业务失败时，任务会重跑完整流程。每轮包含首次执行和最多 2 次自动重试，分别等待 1 分钟和 5 分钟，若 `Retry-After` 更长则按其等待。等待期间不提前发最终失败通知。自动重试耗尽后可通过「立即签到」或「重新签到」开启新一轮，跨日停止旧任务重试。

**重复提交风险**　超时或断线时，远端可能已受理上一次签到。如果没有配置状态查询，或远端状态更新有延迟，重试可能再次提交签到。建议选用支持幂等的签到接口，并配置状态查询和重复签到条件。

「只读核对」仅查询状态、不提交、不消耗次数（未配置查询时无此入口）；「测试连接」仅查状态 GET，不签到、不刷新余额、不创建验证任务。

## Turnstile

若接口需要 Turnstile，在站点中开启「提交签到前获取验证结果」，显式填写 Site Key、可选页面路径、action/cData 以及 token 位置（查询参数、JSON 顶层字段或表单字段，不得与模板已有字段冲突）。

平台开关与密钥在「全局设置 → 验证平台」管理（启用多个平台时依次尝试 Cloudflare Solver、PigeonW、SolverQ，前一个失败再用下一个）。仅支持接口层 Turnstile，不提供浏览器登录、reCAPTCHA、动态 JS 签名或自动 CSRF/Cookie 轮换。

## 管理 API 示例

创建站点（`POST /api/v1/sites`）：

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
      "request": { "method": "GET", "path": "/api/checkin/status", "query": { "date": "{{date}}" } },
      "success": { "field": "success", "value": true },
      "rule": { "field": "data.checked", "signed_value": true, "unsigned_value": false },
      "date_field": "data.date",
      "reward_field": "data.reward_today"
    },
    "submit": {
      "request": { "method": "POST", "path": "/api/checkin", "body_type": "json", "json": { "date": "{{date}}" } },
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

添加账号（`POST /api/v1/sites/{site_id}/accounts`）：

```json
{
  "name": "工作账号",
  "custom_credentials": {
    "cookie": "sid=YOUR_COOKIE_VALUE",
    "csrf": "YOUR_CSRF_TOKEN"
  }
}
```

- 更新站点：`PATCH /api/v1/sites/{site_id}`（提交完整 `custom_http`）。
- 更换凭据：`PUT /api/v1/sites/{site_id}/accounts/{account_id}/credential`（提交完整 `custom_credentials`，禁止与其他类型凭据混传）。
- 重新签到：`POST /api/v1/runs/{run_id}/retry`（当天未完成任务）；只读核对：`POST /api/v1/runs/{run_id}/verify`。任务详情包含 `execution_count`、`retry_count`、`retry_not_before`，尝试记录包含 `execution_no`、`trigger_mode`、`config_revision` 与脱敏 `network_cause`。
