# AnyRouter 站点接入设计

自 SignPlex v0.2.1 起，AnyRouter 使用账号的 **Cookie（`session=xxx`）和站点用户 ID（`New-Api-User`）**。一个站点允许多个账号，分别保存加密凭据、签到计划、身份绑定、余额与执行记录。手动、批量、定时签到使用同一流程。

## 1. 参考协议

- [anyrouter-check-in](https://github.com/millylee/anyrouter-check-in)：先取得防护 Cookie，再与账号 Cookie、用户 ID 一起调用接口；其防护准备使用浏览器。
- [Octopus Plus](https://github.com/suprelory/octopus-plus)：提供 Go 实现的 `acw_sc__v2` 计算、Cookie 签到接口与严格回执处理。

SignPlex 在 Go 中解析已知 ACW 挑战，不运行远端 JavaScript，不启动浏览器。无法识别的算法或需要浏览器交互的防护返回明确诊断。

| 用途 | 请求 | 说明 |
| --- | --- | --- |
| 防护准备 | 匿名 `GET /login` | 获取防护 Cookie；可识别的 ACW 挑战计算后，仅重试此 GET |
| 校验账号 | `GET /api/user/self` | 携带 session、防护 Cookie、用户 ID；响应的 `data.id` 必须匹配配置和既有绑定 |
| 默认签到 | `POST /api/user/sign_in`，JSON `{}` | 携带相同 Cookie 和身份请求头 |
| 兼容签到 | `POST /api/user/checkin`，空请求体 | 仅在默认接口明确不存在或明确不接受 POST 时调用 |
| 可选状态查询 | 用户配置的站内 GET | 明确未签后提交，提交后核对；默认不启用 |
| 余额换算比例 | 匿名 `GET /api/status` | 成功签到后读取；缺少比例时使用 500,000 quota/USD |

基础地址支持部署前缀。例如 `https://router.example/panel` 对应 `/panel/login` 和 `/panel/api/user/sign_in`。公开请求不携带账号凭据或身份头。

## 2. 配置与管理 API

「添加账号」要求填写名称、Cookie 和正整数站点用户 ID。Cookie 输入框遮罩显示，只接受一项非空 `session`，兼容 `Cookie: session=xxx` 前缀以及值内的等号。拒绝访问令牌、多项 Cookie、控制字符、换行和超长输入。用户 ID 可从本人站点请求的 `New-Api-User` 请求头中取得。

创建站点传 `kind: "anyrouter"`，默认可省略 `anyrouter` 配置。创建账号示例：

```http
POST /api/v1/sites/{site}/accounts
Content-Type: application/json

{"name":"主账号","cookie":"session=xxx","remote_user_id":"12345"}
```

更换凭据时可在同一事务中更新 Cookie 和用户 ID，凭据版本只增加一次：

```http
PUT /api/v1/sites/{site}/accounts/{account}/credential
Content-Type: application/json

{"cookie":"session=new-value","remote_user_id":"12345"}
```

`remote_user_id` 支持十进制字符串，避免浏览器丢失大整数精度。换证时省略该字段可沿用已有正整数 ID。已核实的远端身份不能换成其他账号；需要另一远端账号时创建新记录。`access_token`、`token` 不再用于 AnyRouter。

「编辑账号」可补填用户 ID；「更换凭据」同时展示 Cookie 和用户 ID。已有核实 ID 可预填，但仍需用户保存。列表只显示凭据状态、版本、更新时间和身份信息，不返回 Cookie。

可选状态规则示例：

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

响应字段使用点分语法，严格按 JSON 类型匹配；查询参数值支持 `{date}`。查询失败或字段不明确时不提交签到。

## 3. 防护 Cookie 与会话隔离

1. 取得本次账号会话租约，检查凭据版本、Cookie 模式和用户 ID。
2. 使用账号生效代理、当前全局 User-Agent 匿名访问 `/login`。只接收 `acw_tc`、`cdn_sec_tc`、`acw_sc__v2`；公开页面签发或删除的 `session` 不影响账号凭据。
3. 对已知 ACW 页面提取 40 位十六进制 `arg1`、完整且唯一的排列和 XOR 种子。支持明文种子及参考实现的混淆 Base64 字符串表，按排列重排后异或得到 `acw_sc__v2`。输入有大小上限，缺失、歧义或非法内容不猜测结果。
4. 携带新防护 Cookie 重新 GET `/login`，最多共 3 次请求、总计 30 秒。单请求仍有 15 秒超时。重定向停止，不把 Cookie 发往其他站点。
5. 普通登录页准备完成；普通 404 兼容没有登录页面的 API 部署。登录页仅含验证码表单不视为 API 拦截；实际接口仍保留独立验证诊断。已识别的未知 ACW、Cloudflare 整页防护或非成功验证码页会停止操作。
6. 后续认证请求合并账号 Cookie 与防护 Cookie，设置 `New-Api-User`。同系兼容身份头使用同一用户 ID，并按原协议发送 Origin、`/console` Referer 和 POST 的 `X-Requested-With`。

防护 Cookie 仅保留在本次账号操作的内存中，遵守域、路径、Secure、有效期和删除指令。不同账号、不同操作不共享；历史凭据内的这三种防护 Cookie 会被过滤，本次重新获取。防护准备与后续请求复用同一代理线路，固定本次全局 UA。现有 Turnstile 平台如返回 UA，仅携带其 token 的请求继续采用平台 UA。

账号会话的正常 `Set-Cookie` 轮换继续加密持久化，及时写入后续请求；防护 Cookie 更新只进入临时 jar。按账号租约、凭据版本、会话修订号阻止并发旧响应覆盖手工换证。所有网络操作在 SQLite 写事务外。日志、API、奖励字段不输出验证页原文或 Cookie 值。

## 4. 签到流程与提交边界

已完成的本地每日任务直接返回。新任务依次执行：**防护准备 → 身份校验 → 可选状态查询 → 登记提交边界 → POST → 原有回执与状态核对 → 成功后刷新余额**。

测试连接执行防护准备、资料和可选状态 GET，不发送签到 POST，不创建收费验证任务。无状态接口的历史不确定任务仍只返回原结果，不重新准备防护或重发请求。

| 情况 | 行为 |
| --- | --- |
| 资料 ID 与配置不一致 | 未绑定账号提示核对 ID；已绑定账号提示身份变化，停止提交 |
| 状态查询明确已签 | 记 `already_signed`，不 POST |
| 提交前检查通过 | 在事务中保存提交版本与规则快照，复核启停、日期、配置和租约后发送 POST |
| 默认路由明确缺失 | 仅识别明确路由 404 或 `Allow` 排除 POST 的 405；重新检查提交条件后调用兼容接口 |
| 默认接口 `success:true`、空消息、无奖励 | 记 `confirmed`，当日完成，新增签到数为零 |
| 明确成功回执 | HTTP 2xx、合法 JSON，`success:true`、`ret:1` 或 `code:0` 至少一个成立，出现的成功标记不能冲突；可记 `signed` |
| 明确当日重复提示 | 按原严格消息规则记 `already_signed`，排除“未签到”等否定语义 |
| POST 超时、断连、验证页或证据不足 | 保留可能已送达标记；有状态接口则只读核对，否则记 `unknown` |
| POST 返回 ACW 验证页 | 记录验证特征，不现场计算后重发 POST，也不转备用接口 |
| 明确的应用 Turnstile 拒绝 | 沿用现有验证平台任务和至多一次安全重试，参见[验证平台设计](verification-platforms-design.md) |

回执、跨日核对、每日去重、重启恢复及奖励解释沿用既有规则。余额上涨、HTTP 200、资料读取成功都不能独立证明签到成功。尝试记录分别保存 `/login`、资料、状态、提交和核对路径（不含查询参数）、实际方法、HTTP 状态、结果码和挑战名称；防护准备成功记录 `protection_ready`。

## 5. 余额与奖励

账号总览和余额接口读取本地缓存。仅签到成功后读取资料并刷新余额；测试连接和打开页面不更新余额缓存。`data.quota` 按站点公布的比例换算 USD，缺失比例时使用 500,000 quota/USD 并标明来源。

奖励优先使用配置的回执字段或已核实状态字段，保留数值精度、短文本和显式零。明确新签但无直接奖励时，只有同一次操作的前后资料齐全、累计用量未回退且日期一致，才按 `(签后 quota − 签前 quota + 签后 used_quota − 签前 used_quota) / quota_per_unit` 计算正值，标为「估算 · USD」。同期充值等入账可能影响估值。先保存签到结果，再补写缺失奖励；读取失败不撤销已确认结果。

## 6. 升级与兼容

本次无需新增表或数据库迁移。保留 `anyrouter_sessions.auth_mode` 识别历史 Bearer 记录，不把旧令牌自动解释成 session。旧账号显示 `anyrouter_cookie_required`，在发起任何站点请求前阻止使用，用户通过「更换凭据」一次录入 Cookie 和 ID 即可恢复。旧 Cookie 账号缺少显式 ID 时显示 `remote_user_id_required`，在编辑账号中补齐即可。

原密文在用户更换前保留；已有账号 ID、已核实身份、历史执行记录和每日去重均保留。新创建及换证后认证类型统一为 `cookie`。历史 Cookie 轮换、删除和作用域继续受原有会话机制保护。
