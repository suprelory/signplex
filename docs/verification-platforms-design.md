# Turnstile 任务调用与平台配置

SignPlex 在签到执行器中调用 PigeonW 和 SolverQ 的 Turnstile 服务。管理员分别控制平台启用状态和 API Key。手动、站点批量及定时签到共用同一流程；连接测试、打开列表、读取余额及「只读核对」不会创建验证任务。平台只用于 Turnstile token，不接入 reCAPTCHA、`cf_clearance` 或 `acw_sc__v2` 求解。AnyRouter 的已知 ACW 挑战在客户端本地计算，详见 [AnyRouter 设计](anyrouter-design.md)。[平台 API 参考](verification-platforms-api.md)

## 配置与调用顺序

「全局设置 → 验证平台」分别保存两家的启用状态和加密 API Key。新库默认关闭，已有配置升级后保留。仅启用一个平台时只调用该平台；同时启用时，按 **PigeonW → SolverQ** 顺序尝试。每个平台一次创建任务，PigeonW 每秒查询结果，SolverQ 每 3 秒查询结果。每个平台总等待不超过 90 秒，每次 HTTP 请求不超过 15 秒。

首个平台返回失败、额度不足、超时或格式错误时可尝试第二家；成功取得结果即停止回退。目标站拒绝已取得的 token 时，本次不再创建新的任务。进程取消、停用平台、更换 API Key、暂停账号或站点时，停止当前验证，不转移到第二家继续执行。

开关同时控制任务调用和手动额度查询。填写 API Key、启用并保存后，点「测试连接并查询额度」读取 PigeonW 剩余额度和限额，或 SolverQ 剩余积分。打开页面只读取本地快照。停用会保留加密密钥，更换密钥会清除旧额度快照，清除密钥会同时停用平台。实际计费和退款以平台规则为准。

| 管理 API | 行为 |
| --- | --- |
| `GET /api/v1/verification-platforms` | 读取启用状态、是否有密钥及最近额度快照 |
| `PATCH /api/v1/verification-platforms/{provider}` | 保存开关或密钥，并递增配置版本 |
| `DELETE /api/v1/verification-platforms/{provider}/credential` | 清除密钥和额度快照，同时停用 |
| `POST /api/v1/verification-platforms/{provider}/balance/refresh` | 仅查询额度，用于检查平台凭据 |

`provider` 为 `pigeonw` 或 `solverq`。没有独立的任意求解管理接口，平台任务只能由签到执行器按当前账号任务创建。

## 各站点类型的签到流程

| 站点类型 | 获取验证参数与提交行为 |
| --- | --- |
| New API | 先读 `/api/status` 和当日签到状态。已签直接结束；未签且 `data.turnstile_check=true` 时，取 `data.turnstile_site_key` 创建任务，然后在签到 POST 的查询参数 `turnstile` 中提交 token |
| New API 未公布开关 | 如果签到接口明确返回 Turnstile 中间件拒绝，记录拒绝后取得 Site Key，再携带 token 提交一次 |
| AnyRouter | 使用 Access Token 和用户 ID，先校验资料，再通过 `/api/user/checkin` 查询月记录并提交。实际 API GET 自动处理已知 ACW 挑战。遇到明确 Turnstile 拒绝时，从 `/api/status` 读取 Site Key，携带 `turnstile` 查询参数重试该步骤一次 |
| AgentRouter | 保留每日登录即签到协议。只有登录被明确的 Turnstile 校验拒绝，且没有签发 Cookie 时，才携带 `turnstile` 查询参数再登录一次。收到有效回执后继续原有记录与余额流程 |
| Sub2API 二开 | 在站点的「签到接口 → Turnstile 验证」中配置 Site Key、页面路径和 token 字段。查询明确未签后创建任务，按配置将 token 放入签到 POST 的 JSON 或查询参数 |
| 自定义 HTTP | 在站点模板中配置验证参数，支持查询参数、JSON 或表单。启用状态查询时，已签账号直接结束。连接测试和只读核对均不创建验证任务。[自定义 HTTP 配置](custom-http.md#turnstile) |

New API 系列默认将保存的站点地址加 `/` 作为组件所在页面，保留部署子路径。Site Key 通过账号当前生效代理读取，查询不携带账号凭据。缺少 Site Key 时记录明确原因，不创建无效平台任务。New API、AnyRouter 的资料或状态 GET 遭遇同样明确的应用层拒绝时，可求解并重试这个 GET；「只读核对」保持不调用平台。

Sub2API 自身不定义签到契约，因此不猜测二开站点如何读取 token。配置示例：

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

`turnstile` 位于站点 `sub2api` 配置对象内。默认 token 位置为 `json`，字段名为 `turnstile_token`；也可选择 `query`。页面路径可留空，默认为站点首页；action、cData 可选，必须与站点组件一致。配置开启后，每个尚未签到的账号在 POST 前单独创建任务。求解后再次查询签到状态，并使用当前会话，避免等待期间 auth_token 过期或已被后台刷新。未配置时检测到 Turnstile 会提示补充站点参数。状态 GET 必须能依靠账号凭据完成，当前不为 Sub2API 的自定义状态接口猜测验证字段。

## 提交边界、重试与恢复

1. 已签到或只读核对不会创建平台任务。正常签到只在确定需要验证时调用。
2. 每个账号独立求解，token 只存在于内存，限定到一个具体 URL、HTTP 方法及一次发送，不跨账号或步骤复用。
3. 只有已识别的应用层 Turnstile 错误、显式 `success=false`、无冲突业务回执及允许的 HTTP 状态，才视为提交被确定拒绝。HTML 页面、5xx、网络错误、429、重定向或冲突数据不能用于自动重提。
4. 确定拒绝先落库，再清除本次提交标记、求解并登记新提交。新提交前再次检查账号/站点启用状态、凭据版本、配置及业务日期。求解跨过午夜则结束为已过期。
5. 等待平台期间，每次请求前续期签到租约和相关会话租约，仍采用原有租约所有者与版本检查，避免并发创建同一签到任务。
6. 请求取消后停止轮询；配置变更后不使用旧结果。已有外部任务无法撤销，平台可能仍按自己的规则结算。
7. 进程中断时不保存或恢复 token。定时恢复遇到正在验证的中断任务，标记需手动重试，避免无提示地再次创建付费任务。已经登记签到提交的任务仍只做远端状态核对。

## 代理、User-Agent 与数据存储

原站请求沿用账号代理或继承站点代理。平台请求使用固定 HTTPS 主机及服务端默认出站线路，不继承账号代理，不向平台发送账号密码、Cookie、访问令牌或代理凭据。平台在自己的节点求解，当前只使用其无需提交代理的 Turnstile 协议；需要绑定调用方出口 IP 的站点仍可能拒绝结果。

普通请求沿用全局 User-Agent。SolverQ 返回有效 `solution.userAgent` 时，仅提交该验证结果的请求使用此 UA；后续请求恢复全局 UA。PigeonW 没有返回 UA 时使用全局值。两家都禁止 HTTP 重定向，响应有长度限制，平台错误描述原文不进入日志。

数据库 v18 新增 `verification_tasks`，记录关联签到任务、平台、起止时间、白名单结果码及 HTTP 状态。API Key 继续使用现有主密钥加密；平台 taskId、验证 token、原始响应不持久化或返回前端。`GET /api/v1/runs/{run}` 的 `verification_tasks` 数组在「执行记录 → 详情」显示平台调用结果。

平台返回 ready 只表示取得验证结果，签到是否成功仍以原站回执或目标日状态为准。账号 USD 余额仍仅在签到成功后刷新。

## 适用范围与部署

HTML 中出现 Turnstile 特征仅用于识别，不能确定它是应用表单还是 Cloudflare 的整页访问挑战。当前任务调用针对有明确提交契约的应用级 Turnstile，不将 token 当作 Cloudflare clearance Cookie，也不执行网页脚本。缺少参数或不属于该协议时显示原因及原站入口；支持状态查询的任务仍可手动完成后只读核对。

手动签到请求会等待任务结束。如使用 Nginx 等反向代理，建议为管理 API 设置足够的读取超时，例如 `proxy_read_timeout 300s;`；批量账号较多时可能需要进一步延长。浏览器或代理取消请求时，已经被平台接受的任务可能仍产生费用。

## 验证

本地模拟接口覆盖平台协议、错误处理、账号与站点的提交规则、密钥轮换、跨日和只读操作。自定义 HTTP 的提交字段与请求模板随站点配置校验。线上平台可用性、计费和站点接受的结果取决于实际部署。[平台任务测试](../internal/verification/tasks_test.go) · [自定义 HTTP 测试](../internal/checkin/customhttp_test.go)
