# AgentRouter 站点

站点类型为 `agentrouter`。每个账号保存用户名（或邮箱）与密码。由于密码登录可能直接发放当日额度，仅「登录并签到」、站点批量签到和定时调度会发起远端登录；保存表单、打开列表、读取图标、测试会话和只读核对均不触发登录。

## 固定请求协议

以下接口均相对于站点部署目录（例如 `https://router.example/panel` 对应 `/panel/api/user/login`）：

| 用途 | 请求 | 判定与字段 |
| --- | --- | --- |
| 登录并签到 | `POST /api/user/login`，JSON 含 `username`、`password` | HTTP 2xx、`success: true` 且 `data` 为对象表示登录成功；布尔 `data.checked_in: true` 为当日签到回执 |
| 签到日志 | `GET /api/log/self/`（保留尾斜杠，传 `p`、`page_size`、`type=4` 及时间范围） | 符合类型、签到成功语义与目标日边界的记录可独立证明已签 |
| 校验与余额 | `GET /api/user/self` | `data.id` 校验身份，`data.quota` 为剩余额度 |
| 公开信息 | `GET /api/status` | `data.quota_per_unit` 换算比例；图标优先 `/logo.png`，回退 `data.logo` |

## Web 配置与管理 API

添加站点选择 AgentRouter 即可，无需额外接口配置。添加账号填写本地名称、登录名（去首尾空白、保留大小写）和密码（保留原样发送）。已启用验证平台时，明确的 Turnstile 登录拒绝会自动求解并重试一次，详见 [验证平台配置](verification-platforms-design.md)。

| 管理接口 | 行为 |
| --- | --- |
| `POST /api/v1/sites` | 传 `kind: "agentrouter"` 及常规站点字段 |
| `POST /api/v1/sites/{site}/accounts` | 传 `{"name":"工作账号","username":"member@example.org","password":"..."}` |
| `PUT /api/v1/sites/{site}/accounts/{account}/credential` | 必填新 `password`，省略 `username` 沿用原登录名 |
| `POST …/test` | 页面显示「测试会话」，有缓存会话时查 `GET /api/user/self`，无会话不触发登录 |
| `GET …/balance`、`POST …/verify` | 余额读本地快照；核对按目标日查会话与日志 |
| `POST …/runs` | 页面按钮为「登录并签到」，与调度器共用每日任务 |

## 签到、日志与恢复边界

- **先登记再登录**：当日首次执行前在事务中复核启停、租约、凭据版本与日期，写入 `submitting` 后发起一次登录。所有请求经账号生效代理、使用全局 UA，超时 15 秒且不跟随跨站重定向。
- **结果判定**：
  - 目标日内取得有效 `checked_in: true` 且身份一致：记 `confirmed`（可选日志若证明登录前已签，细化为 `already_signed`）。
  - 缺少明确回执或登录后超时/5xx/断连：保留提交标记，进入只读日志核对（1 分钟、5 分钟退避），耗尽记 `unknown`（待确认）。
  - 站点明确拒绝账号密码：记 `needs_action` 并停止同版本自动登录，换证后可重试。
- **日志匹配规则**：最多读取 3 页（总预算 5 秒），要求 `type=4`、`created_at` 位于目标日当地零点至次日零点之间、`user_id` 一致，且 `content` 匹配正向签到成功短语（排除否定语义与普通充值）。
- **会话与身份隔离**：主凭据与派生会话（优先 Cookie，兼容旧版 Bearer）分用途 AES-GCM 加密保存。若登录或 `/api/user/self` 返回的远端 ID 与既有绑定冲突，立即隔离会话并标记冲突。换证会清空旧会话与余额快照。
- **余额与奖励**：仅签到完成后通过 `/api/user/self` 刷新余额，优先使用站点 `quota_per_unit`，缺失时按 `500,000 quota/USD` 换算。由于协议无法证明本次新增额度，奖励显示「—」。
