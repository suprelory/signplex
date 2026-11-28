# SignPlex 的 Turnstile 处理与平台配置设计

本期只为 Cloudflare Turnstile 增加明确的识别和处理提示。管理员可以独立启用 PigeonW、SolverQ 并管理各自的 API Key。平台开关控制该平台的凭据测试和额度查询。签到遇到 Turnstile 时自动记录原因，由用户在原站完成验证与签到，然后回到面板核对结果。[两家平台的接口与计费](verification-platforms-api.md)

## 全局设置

在「全局设置 → 验证平台」中为 PigeonW 和 SolverQ 分别提供启用开关、API Key 输入框及「测试连接并查询额度」按钮。新安装和升级后的默认状态均为两家关闭，管理员可以启用任意一家或同时启用两家。打开页面时读取本地配置和最近一次查询结果。[现有全局设置页面](../web/src/settings.tsx)

| 用户操作 | 预期行为 |
| --- | --- |
| 首次启用 | 可以在同一次保存中填入 API Key 并启用。缺少密钥时提示填写，保留原配置 |
| 只切换开关 | 留空的密钥框表示保留已保存的密钥。关闭后停止发起该平台的新查询，再次启用可沿用原密钥 |
| 更换或清除密钥 | 更换时清除旧密钥的额度快照。清除密钥时在同一事务内关闭该平台 |
| 测试某个平台 | 仅对所选且已启用的平台调用一次余额接口。PigeonW 显示剩余额度与可用限额字段，SolverQ 显示积分。成功返回零也表示该密钥可用 |

以下管理接口沿用现有管理员会话和同源校验。`{provider}` 接受 `pigeonw` 和 `solverq`。[管理 API](../internal/api/verification_platforms.go)

| 管理接口 | 行为 |
| --- | --- |
| `GET /api/v1/verification-platforms` | 返回两条记录，包含 `provider`、`enabled`、`has_api_key`、额度快照、读取时间和查询结果 |
| `PATCH /api/v1/verification-platforms/{provider}` | 原子保存可选的 `enabled` 与 `api_key`。前端密钥框留空时省略 `api_key`。尝试启用且没有可用密钥时返回 HTTP 400 |
| `DELETE /api/v1/verification-platforms/{provider}/credential` | 原子清除密钥、快照和启用状态，重复清除也可成功 |
| `POST /api/v1/verification-platforms/{provider}/balance/refresh` | 服务端再次检查启用状态。已关闭时返回 HTTP 409，已启用时读取该平台的余额 |

单个平台的保存、清除和测试接口都返回该平台的配置。成功读数位于 `snapshot.balance`，以十进制字符串表示，`observed_at` 为读数时间。PigeonW 返回的数值限额位于 `snapshot.limits`。最近一次测试的时间、结果和上游 HTTP 状态分别为 `tested_at`、`last_result`、`last_http`。时间均为 Unix 秒。平台返回错误时，面板接口仍返回保存后的测试记录。若查询期间配置已变更或已有更新的查询，接口返回 HTTP 409。

Go 服务端按平台选择固定的 HTTPS 主机和余额接口。PigeonW 使用 Bearer 请求头，SolverQ 将密钥放入 JSON 请求体。查询只向对应平台发送其自身的凭据。沿用现有出站超时、全局 User-Agent 和禁止重定向的策略。复用现有主密钥为平台凭据加密，将平台标识绑定到密文。管理页只回显密钥的配置状态，额度查询日志只记录平台、结果分类及 HTTP 状态。[出站 HTTP 客户端](../internal/outbound/http.go) · [凭据加密](../internal/secret/secret.go)

SQLite 以 `provider` 为主键，每个平台保存 `enabled`、加密的 `api_key_box`、配置版本 `revision` 及额度快照。更改开关或密钥时递增版本。HTTP 查询在事务外执行，写回时检查平台仍启用且版本一致，防止停用或换密钥前发出的请求覆盖新设置。解析时先检查 HTTP 状态和 `errorId`，再读取数值 `balance`。成功查到零额度也更新快照。遇到鉴权失败、限流、网络错误或响应缺字段时，记录原因并保留同一令牌最近成功的读数和时间。

解析失败响应时保留 HTTP 状态，读取文档已知的业务码后映射为本地提示。例如 PigeonW 的 HTTP 403 可以提示「账号已禁用」或「账号已过期」，HTTP 503 可以提示「平台繁忙」或「平台维护中」。SolverQ 独立映射其公共错误表中的拼写。PigeonW 可能预占额度，SolverQ 存在退费窗口，均以余额接口的实际读数更新快照。[错误码与计费规则](verification-platforms-api.md)

## 签到遇到 Turnstile 时

1. **先查签到状态。** New API 已有能力字段 `data.turnstile_check`。先按站点时区查询目标账号当日状态，已签即结束。当明确未签且该开关为真时，在提交前进入 `needs_action / interaction_required`。[New API 执行流程](../internal/checkin/worker.go)
2. **记录验证类型。** 能力开关、站点明确返回的 Turnstile 错误和含 Turnstile 组件的页面会在请求尝试中记录 `challenge = 'turnstile'`。New API、Sub2API、AnyRouter 和 AgentRouter 共用对组件和错误信息的判断。通用 Cloudflare 页面、普通 CAPTCHA 提示和单独的 HTTP 403 沿用适配器原有分类。手动签到、站点批量签到、定时任务和「测试连接」使用相同的类型判断。[Turnstile 特征](../internal/outbound/turnstile.go)
3. **处理当前账号。** 在执行详情显示「需要交互验证（Turnstile）」和「打开原站」，链接取自已保存的站点地址。支持状态查询的任务同时提供「只读核对」。「测试连接」可通过现有 `challenge` 字段显示同一提示。当前账号需要交互时，批次中的其他账号继续执行。两个平台的开关都关闭时，Turnstile 提示和已有核对入口仍可用。[执行详情](../web/src/history.tsx) · [已有的验证类型标签](../web/src/api.ts)

| 用户操作或远端证据 | SignPlex 的处理 |
| --- | --- |
| 用户在原站完成当日签到 | 返回执行记录，点击已有的「只读核对」，按账号、任务日期和站点时区查询状态 |
| 任务此前未提交签到，核对查到该日已签 | 记录 `already_signed`，本批次新领奖励为零，保留原余额快照 |
| 任务已有提交意图，回执不确定 | 沿用已保存的提交记录和适配器核对规则，核对过程只查询签到结果 |
| 原站尚未产生签到记录，或只有新一天的当日状态 | 保留待处理或待确认结果。跨日核对需要匹配目标日期的证据 |
| 站点配置只提供提交回执 | 沿用「请在原站查看当天记录」提示，保留已有回执 |

「只读核对」使用现有管理接口 `POST /api/v1/runs/{run}/verify`。平台额度查询只更新该平台的快照，账号的签到结果和 USD 余额继续以目标站点的记录为准。[任务核对](../internal/checkin/runs.go) · [签到执行器](../internal/checkin/worker.go)

如目标站点由部署者维护，且希望允许无人值守签到，可由目标站提供限定账号和签到权限的官方服务凭据，SignPlex 按该站点公布的服务端 API 接入。浏览器用户仍在原站完成其交互验证。

## 验收场景

| 场景 | 预期结果 |
| --- | --- |
| 两家都关闭、只开 PigeonW、只开 SolverQ、两家都开启 | 对两张配置分别测试，仅已启用且被选中的平台收到额度请求 |
| 无密钥时启用、停用后再启用、清除密钥 | 依次验证缺少密钥时的错误提示、密钥保留和清除后自动停用 |
| 模拟两个平台，分别查询额度 | 每次仅访问对应的余额接口，方法、主机和鉴权位置与平台文档一致 |
| 平台返回零、缺少 `balance`、返回 429 | 依次显示零额度、格式错误、限流。后两次仍可查看上次成功的快照 |
| 返回 `ERROR_ZERO_BALANCE`，或任一平台文档中的服务不可用业务码 | 显示额度不足或服务不可用，保留最近成功的读数。两个平台分别使用各自文档中的原始错误码作为测试样本 |
| 查询在途时停用、更换或删除密钥 | 旧响应不能写入新配置，管理接口和日志均无密钥回显 |
| 站点明确要求 Turnstile、只返回通用 Cloudflare 页面、只返回 HTTP 403 | 仅第一种命中 Turnstile 专用提示 |
| 当日已签，或未签且明确需要交互验证 | 前者直接完成，后者提示到原站操作。两种情况下向原站提交签到的次数均为零 |
| 在原站完成签到后核对，再重复核对 | 以站点返回的目标日证据完成同一任务，新领奖励不会重复计入 |
