# Turnstile 验证平台配置

SignPlex 支持在签到执行器中调用 PigeonW 和 SolverQ 求解应用级 Turnstile token。手动、站点批量与定时签到共用同一流程；连接测试、查看列表、读取余额和「只读核对」不会创建验证任务。平台仅用于 Turnstile，不处理 reCAPTCHA、`cf_clearance` 或 `acw_sc__v2`（AnyRouter 的 ACW 挑战由本地计算，见 [AnyRouter](anyrouter-design.md)）。上游协议见 [验证平台 API 参考](verification-platforms-api.md)。

## 配置与调用顺序

在「全局设置 → 验证平台」分别管理两家平台的开关与加密 API Key（新库默认关闭）。仅启用一家时只调该家；同时启用时按 **PigeonW → SolverQ** 顺序回退（每平台总等待上限 90 秒，单次请求上限 15 秒；PigeonW 每秒轮询、SolverQ 每 3 秒轮询）。目标站拒绝已取得的 token 时，本次不再重复创建任务。

填写 API Key 并启用保存后，可点「测试连接并查询额度」查看余额/积分；停用保留密钥，更换密钥清空旧额度快照，清除密钥同时停用平台。

| 管理 API（`provider` 为 `pigeonw` 或 `solverq`） | 说明 |
| --- | --- |
| `GET /api/v1/verification-platforms` | 读取开关、密钥状态与额度快照 |
| `PATCH /api/v1/verification-platforms/{provider}` | 更新开关或密钥并递增版本 |
| `DELETE /api/v1/verification-platforms/{provider}/credential` | 清除密钥与额度并停用 |
| `POST /api/v1/verification-platforms/{provider}/balance/refresh` | 查询平台额度 |

## 各站点类型的触发方式

| 站点类型 | 验证参数来源与提交方式 |
| --- | --- |
| New API | `/api/status` 返回 `turnstile_check=true` 时取 `turnstile_site_key` 求解，通过查询参数 `turnstile` 提交；未公布开关但遇明确 Turnstile 拒绝时补取 Site Key 重试一次 |
| AnyRouter | 遇明确 Turnstile 拒绝时从 `/api/status` 取 Site Key，携带 `turnstile` 查询参数重试该步骤一次 |
| AgentRouter | 登录被明确 Turnstile 拒绝且未签发 Cookie 时，携带 `turnstile` 查询参数重试登录一次 |
| Sub2API 二开 | 需在站点 `sub2api.turnstile` 中显式配置（见下例），求解后复查状态再提交 |
| 自定义 HTTP | 需在站点模板中显式配置，支持查询参数、JSON 或表单，见 [自定义 HTTP](custom-http.md#turnstile) |

Sub2API 配置示例（`token_location` 支持 `json` 或 `query`，默认 `json` / `turnstile_token`）：

```json
{
  "turnstile": {
    "site_key": "0x4AAAAAAA...",
    "page_path": "/checkin",
    "token_location": "json",
    "token_field": "turnstile_token",
    "action": "checkin",
    "cdata": ""
  }
}
```

## 提交边界、网络与记录

- **安全边界**：每个账号独立求解，token 仅驻留内存且限单次提交。仅明确的应用层 Turnstile 拒绝才允许清除提交标记并重提；HTML、5xx、超时或 429 不自动重提。进程中断不恢复付费验证任务，标记为需手动重试。
- **网络与 UA**：平台请求直连固定 HTTPS 主机（不走账号代理、不发送账号凭据、不跟随重定向）。SolverQ 返回有效 `solution.userAgent` 时，仅提交该验证 token 的请求使用该 UA，其余请求沿用全局 UA。
- **历史与部署**：`GET /api/v1/runs/{run}` 的 `verification_tasks` 展示平台调用结果，不持久化或返回 taskId 与 token。手动签到采用异步批次执行，反向代理保持默认读取超时即可。
