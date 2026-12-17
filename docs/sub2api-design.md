# Sub2API 二开站点

站点类型为 `sub2api`。Sub2API 官方提供面板会话、令牌刷新和用户资料接口，签到接口由各二开站点自行实现。每个站点保存一份签到接口配置，每个账号独立保存面板会话，共用站点时区、随机延迟、代理继承和每日任务去重。

## 官方认证协议

| 数据或操作 | 协议约定 |
| --- | --- |
| 访问令牌 | 浏览器保存为 `auth_token`，接口使用 `Authorization: Bearer <auth_token>` |
| 刷新令牌 | 浏览器保存为 `refresh_token`，向 `POST /api/v1/auth/refresh` 提交 `{"refresh_token":"<令牌>"}`（无需 Bearer） |
| 刷新响应 | HTTP 200 且数值 `code = 0`，`data` 含 `access_token`、`refresh_token`、`expires_in`（秒）和 `token_type: "Bearer"`；上游会消费旧刷新令牌 |
| 过期时间 | 浏览器的 `token_expires_at` 为 Unix **毫秒**时间戳（`当前毫秒 + expires_in × 1000`） |

若浏览器与 SignPlex 共用同一份复制的 `refresh_token`，一方刷新后另一方持有的旧值会失效。上游若启用 IP/UA 会话绑定并返回 `SESSION_BINDING_MISMATCH`，需在面板重新录入凭据。

## 站点与账号配置

添加 Sub2API 站点时需填写「签到状态查询路径」（GET）和「执行签到路径」（POST，默认空请求体；`empty_json: true` 时发 `{}`），两者可为同一路径。已有账号的站点仍可[修改站点地址](usage.md#修改站点地址)和接口配置，站点类型保持锁定。改址后，系统会在查询签到状态前重新核对已绑定的远端用户 ID。

`POST /api/v1/sites` 示例（编辑站点使用 `PATCH /api/v1/sites/{siteID}` 提交完整 `sub2api` 对象）：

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

- **响应判定**：所有字段使用点分路径（如 `data.checked`、`data.items.0.checked`）。默认按 HTTP 2xx、数值 `code = 0`、`data.checked_in_today` 判断；`status_success`、`submit_success`、`duplicate_rule` 均采用 `{"field":"code","value":0}` 形式（`{"field":""}` 跳过）。状态值按 JSON 标量类型比较，支持可选 `date_field`。
- **路径解析**：两条路径均相对于站点部署目录，允许固定查询参数，状态 GET 参数值支持 `{date}`（`YYYY-MM-DD`）。拒绝外站 URL、片段或目录逃逸，请求不跟随重定向。
- **签到奖励**：`reward_field` 取提交回执，`status_reward_field` 取已签状态补录。数字或可解析数字字符串视为 USD 金额并计入本次新领总额（已签与核实成功不重复累计）；非数值短文本仅存于本地记录，缺值显示「—」。
- **账号凭据**：`POST /api/v1/sites/{siteID}/accounts` 和 `PUT /api/v1/sites/{siteID}/accounts/{accountID}/credential` 使用 `auth_token`（必填）、`refresh_token`（自动续期用）、`token_expires_at`（可选，毫秒时间戳）。仅填 `auth_token` 也可签到，到期后手动更换；换证时省略 `refresh_token` 会转为手工续期。
- **余额与测试**：「测试连接」只读状态 GET（必要时刷新会话）。签到成功后从 `GET /api/v1/auth/me` 读取美元余额 `data.balance` 与远端 `data.id`；若后续换证或刷新核实远端身份不一致，会标记「需更新凭据」以保护原账号历史。

## 签到流程与自动刷新

1. **查询与提交**：每账号独立用 Bearer 查询状态；明确已签记 `already_signed`，状态未知（超时、HTML、缺字段、日期冲突等）停止提交；仅明确未签才登记 `submitting` 并发送一次 POST。
2. **结果核对**：提交后以同一代理和提交时快照规则再次 GET 核对。提交超时、5xx、401 或进程重启后均从持久化记录进入只读核对；无远端日期字段的站点仅在起止日期均等于目标日时采信结果。
3. **自动刷新**：服务启动及每分钟扫描启用且含刷新令牌的账号，按 `min(120 秒, expires_in / 5)` 提前续期；同账号并发刷新进程内合并，确保只向上游兑换一次。只读请求遇可恢复 401 时刷新并最多重试一次 GET；明确撤销、停用或绑定不匹配时停止自动刷新并提示换证。
