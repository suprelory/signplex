# AgentRouter 站点接入设计

基线为 SignPlex `d562e6f`、SQLite v10。本次实现新增站点类型 `agentrouter`。每个账号填写自己的**用户名或邮箱、密码**。AgentRouter 的密码登录可能直接发放当日额度，因此登录属于签到任务的写操作。只有「立即签到」、站点批量签到和到期调度可以发起远端登录。

## 1. 已核实的协议

协议依据为 octopus-plus `a20d4a50` 的实现、测试和平台说明。以下接口相对于站点的部署目录。例如站点地址为 `https://router.example/panel`，登录地址为 `/panel/api/user/login`。[平台说明](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/CHECKIN.md#L268-L272)

| 目的 | 请求 | 可采用的证据 |
| --- | --- | --- |
| 登录并触发签到 | `POST /api/user/login`，JSON 包含 `username`、`password`，邮箱也放在 `username` | HTTP 2xx、合法 JSON、布尔 `success: true` 和对象 `data` 表示登录成功。`data.checked_in` 为布尔 `true` 才是当日签到回执 |
| 查询本人签到日志 | `GET /api/log/self/`，保留尾部斜杠，传 `p`、`page_size`、`type=4`、`start_timestamp` 和 `end_timestamp` | 成功响应中符合类型、内容和业务日期的日志，可独立证明目标日已签 |
| 校验会话、查询余额 | `GET /api/user/self` | 成功响应中的 `data.id` 用于识别本人，`data.quota` 为剩余额度 |
| 获取公开换算比例或备用图标 | `GET /api/status` | 正数 `data.quota_per_unit` 用于换算额度。图标优先匿名读取网站根目录的 `/logo.png`，文件缺失或无效时再尝试此接口的 `data.logo` |

参考测试专门覆盖了 `success:true` 但缺少 `checked_in`、返回 HTML、429、503，以及 `checked_in:true` 但没有 Cookie 或用户 ID 的情形。后者仍可确认当日签到。参考实现也指出，`checked_in:true` 可能来自今天较早的一次登录，单凭这个字段无法计算本次新增额度。[登录实现](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/agentrouter.go#L13-L40) · [签到判定](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/agentrouter.go#L54-L91) · [协议用例](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/agentrouter_test.go#L114-L175)

## 2. Web 配置与管理 API

「添加站点」增加 **AgentRouter**。基础地址、时区、默认计划、每账号独立的随机延迟、站点代理和启停沿用现有设置。该类型采用固定协议，表单只显示站点常规设置。站点已有账号时沿用类型与基础地址锁定规则。

「添加账号」在计划和代理设置之外，显示本地名称、登录用户名或邮箱、密码。「工作账号」可以作为显示名称，远端收到的 `username` 来自登录名字段。用户名去除首尾空白并保留大小写。密码只校验必填且非全空白，JSON 编码后原样发送，保留首尾空格、标点和 Unicode。第三方登录用户可填写在原站点已设置密码的本人账号。需要多因素认证、验证码或浏览器验证时显示「需要交互验证」，中间态 Cookie 不能证明身份。已启用的平台可处理符合条件的 Turnstile 拒绝，携带 token 重试登录一次，详见[验证平台方案](verification-platforms-design.md)。[参考表单测试](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/web/tests/e2e/agentrouter-account.spec.ts#L9-L29)

| 管理入口 | 建议行为 |
| --- | --- |
| `POST /api/v1/sites` | 传 `kind: "agentrouter"` 和常规站点字段 |
| `POST /api/v1/sites/{site}/accounts` | 传 `{"name":"工作账号","username":"member@example.org","password":"<本人密码>"}`。只保存配置。按站点类型校验凭据，混传 Cookie、访问令牌或刷新字段返回 400 |
| `PUT /api/v1/sites/{site}/accounts/{account}/credential` | 必填新 `password`，省略 `username` 沿用原登录名，也支持同时更新登录名。普通账号 `PATCH` 只修改名称、代理、计划及启停 |
| 账号的 `POST …/test` | 页面显示「测试会话」。有缓存会话时通过 `GET /api/user/self` 核对身份。没有会话时提示「首次签到后可测试会话」，过期时提示「下次签到时重新登录」 |
| 账号的 `GET …/balance`、任务的 `POST …/verify` | 余额接口读取本地快照。核对按目标日期检查会话与日志，本次提交首次核实成功后更新余额 |
| 账号或站点的 `POST …/runs` | 与调度器共用每日任务。按钮使用「登录并签到」，批量入口沿用「站点签到」 |

账号卡片可显示凭据版本、登录结果、会话状态和最近成功登录时间。密码框保持遮罩，更换时为空。管理接口只返回状态、已核实 ID 等展示字段。保存表单、打开账号总览、读取图标、测试会话和核对历史，应分别验证远端登录请求数为 **0**。账号总览及其刷新按钮只读取本地余额。

## 3. 每日任务与提交边界

1. **确定任务。** 手动、批量、定时共用 `(account_id, target_day)`。按任务保存的站点时区确定业务日。已完成直接返回已有记录。已有 `submit_version`、处于 `submitting` 或 `verifying`、或者此前结果未知时，直接进入只读恢复。
2. **当日首次执行直接登录。** 本地尚无可能送达的提交时，进入登录步骤。昨日会话、日志接口是否开放及其跳转情况均不影响首次登录。测试会话和只读核对使用已有会话，只读核对查到目标日的本人签到记录即可结束。[ua-pro 登录流程](https://github.com/1466109846/ua-pro/blob/67e7409319778a7dadb36a9481f2023eb3ab043a/src/newapi.mjs#L257)
3. **先登记，再登录。** 在一个 SQLite 短事务中重新检查站点与账号启停、任务和账号两把租约、凭据版本、当前时区及任务时区下的日期。将任务置为 `submitting`，写入 `submit_version`、核对快照，以及 `step=submit, endpoint=/api/user/login` 的尝试。提交事务后才发送密码登录请求。冷启动可以直接登记登录尝试，历史中只给真实的 HTTP 请求填写端点。
4. **先保存回执，再补充查询。** 读取响应后，以短事务持久化可用回执、已核实的身份、可保存的会话及本次尝试结果。目标日已有明确回执时直接落库 `confirmed` 和 `remote_day`。可选日志若证明登录前已签，可将其细化为 `already_signed`。缺少明确回执时，先落库 `verifying` 再查询日志。可选会话或余额不可用时仍保存已取得的有效签到证据。
5. **恢复只读。** 登录可能已送达而回执不足时，使用同一远端身份的会话查询目标日日志。暂时性读失败或日志尚未出现，沿用 1 分钟、5 分钟退避并尊重更长的 `Retry-After`。重查用尽或没有可用会话时记 `unknown`，页面显示「待确认」。手动核对和进程重启沿用同一提交标记。后续业务日按自己的计划建立新任务。

私有请求使用账号生效代理，图标使用站点代理。所有请求使用全局 User-Agent，单请求超时为 15 秒，认证 JSON 响应沿用 2 MiB 上限。站点地址沿用 HTTPS 默认和显式允许明文 HTTP 的设置。登录使用同源 `Origin`、指向部署目录 `/login` 的 `Referer`、JSON 请求体及 `Accept: application/json`。登录使用空会话，密码只发往配置站点的固定登录端点，重定向停在首次响应。[参考请求头](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_http.go#L58-L72)

### 结果与异常

| 观察到的事实 | 任务状态及后续动作 |
| --- | --- |
| 登录开始和收到回执都在目标日，身份归属一致，取得布尔 `checked_in:true` | `confirmed`。即使未签发后续会话或日志 GET 失败，也保留这个结果 |
| 只读核对在本地提交前查到目标日签到，或可信日志时间严格早于该任务登录尝试的开始秒 | `already_signed` |
| 仅查到目标日签到日志，时间在开始秒或之后，或者丢失回执后查到记录 | `confirmed`。日志的秒级精度及用户自行登录都可能影响归因 |
| 登录成功但 `checked_in` 为 `false`、缺失或类型错误 | 登录尝试分别记录 `checked_in_false`、`checked_in_missing`、`checked_in_invalid`。查询目标日日志，证据不足时保留待核对状态 |
| 凭据在发送前无法解密、账号暂停，或能证明请求尚未交给传输层 | 保留可恢复的提交前状态，按原因处理 |
| 站点明确拒绝账号密码 | `needs_action` 并标记「需更新登录凭据」。同版本停止自动登录。只有应用层明确拒绝本次登录、可以确定未认证时，允许手动换证后重试当日任务 |
| 登录后超时、断连、429、5xx、意外重定向、HTML 或响应冲突 | 保留提交标记，依可用会话只读核对。交互验证显示 `interaction_required`，身份冲突显示 `identity_changed`。通用 401/403 或错误页单独不足以清除提交标记 |
| 登录请求跨当地午夜 | 无日期的 `checked_in:true` 无法归属昨日。按原 `target_day` 查询带时间戳的日志 |

`success` 必须是 JSON 布尔真，`data` 必须是对象。错误响应里即使夹有 `checked_in:true`，其中的字段也不作为回执。首版将可证实的当日完成计入 `completed`。`newly_signed`、`new_quota` 和奖励保持原有统计口径。AgentRouter 的这些证据无法证明本次新发了多少额度，奖励在详情和批量结果中显示「—」。

## 4. 日志查询与业务日期

参考请求从 `p=1&page_size=20&type=4` 开始，额外传入秒级 Unix 时间范围。响应须为 HTTP 2xx、合法 JSON 且 `success:true`。兼容 `data.items`、顶层 `items` 和 `data` 数组。首版建议先读一页，分页元数据表明还有记录时最多读三页，单次日志查询总预算为 5 秒。页数、时间预算或接口能力限制了查全率，只有匹配到的记录才参与确认。[日志查询实现](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/agentrouter.go#L93-L126) · [响应形状](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/balance.go#L317-L338)

一条可用记录须同时满足以下条件。

- 通过当前账号的已核实会话访问本人日志。若记录还提供 `user_id`，其值须与绑定 ID 一致。
- `type` 精确等于整数 4，`created_at` 是精确的 Unix 整秒。可兼容十进制整数字符串，拒绝毫秒、分数及越界值。
- `content` 表达签到成功。参考短语为「签到成功」、`daily check-in success`、`daily checkin success`，英文忽略大小写。SignPlex 增加否定与失败语义测试，例如「未签到成功」。充值、补贴或只有 `type=4` 的记录不能证明签到。
- 以任务时区解析目标日零点 `start`，用当地日历的次日零点 `next` 作为开区间终点。查询上界为 `min(now, next − 1 秒)`。服务端逐条复核 `start ≤ created_at < next` 且 `created_at ≤ now`。这同时覆盖历史任务、夏令时以及服务器返回越界记录的情况。[日期边界测试](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/agentrouter_test.go#L178-L191)

日志 GET 收到 301 或 308，且目标仅规范化同源、同部署目录下的尾斜杠时，保留原查询参数，按新路径选择 Cookie，跟随一次。同一次分页查询随后使用规范化路径。跳转到登录页、其他来源或未知地址时，详情只保留跳转类别。日志失败记在查询步骤，已确认的登录回执仍然有效。

例如账号在原站于 07:50 签到，SignPlex 当天首次于 08:20 登录，随后读到 07:50 的记录就记为「已签到」。如果本次登录后连接断开，恢复时即使已到次日，也只读原业务日的日志。首次登录连会话都未取得时，当日记录保留「待确认」，日后取得同一账号的可信会话后仍可手动核对。

## 5. 凭据、会话与余额

**主凭据。** `accounts.token_box` 使用现有 AES-GCM Vault 保存一份加密的 `{username,password}`。加密关联数据绑定用途、站点和本地账号。`token_fingerprint` 使用按站点和用途区分的 HMAC 对规范化登录名去重，同一登录名更换密码仍对应原账号。密码按出站登录需要可解密，应用日志、审计、API 响应及执行记录均使用白名单字段和原因码。

**派生会话。** 仅从已确认登录的响应接收会话。优先采用可用于认证的 `Set-Cookie`。旧部署如仅返回 `data.access_token` 或 `data.token`，可将其作为只读 Bearer 会话加密保存。每个请求只选择一种认证方式。`data.id` 支持正整数及其十进制字符串，管理 API 以字符串返回以保留精度。带身份的站内 GET 使用已核实的 `New-API-User` 及现有同系兼容头。只有 Cookie 而缺少 ID 时，可先用本人会话读取 `/api/user/self` 核实归属。会话不可用主要影响日志与余额查询。[旧版令牌兼容](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/agentrouter.go#L28-L39) · [私有请求认证](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/anyrouter_auth.go#L173-L211)

**账号隔离与换证。** 按账号串行执行签到、测试、余额及历史核对。网络请求在事务外进行。Cookie 的 origin、部署目录、Domain、Path、Secure、过期与删除语义复用 AnyRouter 的实现。只读请求收到会话轮换时及时加密保存，提交前校验 `account_id + credential_version + session revision + 租约 owner/有效期`。手工换证递增凭据版本，作废旧租约并清空派生会话和余额快照，同时保留历史身份和当日不确定提交标记。派生会话过期只影响读取能力，原密码被站点明确拒绝时才提示换证。

登录成功响应中的 ID 或随后 `/self` 返回的 ID 与既有绑定发生冲突时，隔离该响应的会话，保留可能已送达的提交记录。对已绑定账号改变登录名后，须核对同一远端 ID 才能归属新的签到或读取结果。跨版本核对历史也需要相同的已核实身份，无法证明归属时保留「待确认」。首次建账或继续使用原登录名时，若目标日回执有效且没有身份冲突，即使响应未返回用户 ID 和会话，也可以确认当日已签。如果后续本人资料明确证明该次无 ID 回执附带的会话属于其他用户，系统会隔离会话，并把对应任务改为「待确认」。超时或资料接口暂不可用时保留已有回执。

保存登录回执时再次校验任务租约、账号租约及凭据版本。换证或租约易主后迟到的响应不能覆盖现会话或确认新版本的任务。任务保留原提交标记，由持有者进入只读恢复。旧版曾因日志预查失败而终止、且没有提交标记的任务，可在同一业务日手动重试。

**余额和奖励。** 通过本人 `/api/user/self` 读取 `data.quota`，复用现有有理数换算和公开比例缓存。优先采用站点的有效正数 `quota_per_unit`，缺失时按 **500,000 quota/USD**，例如 750,000 quota 显示为 `$1.50`。账号总览注明比例来源。读取失败时可显示同账号最近一次可信余额及读取时间，首次没有快照时显示「—」和原因。签到回执先于余额更新落库。`today_income`、登录返回的余额、前后余额变化及固定津贴金额均不参与本次奖励计算。[参考余额协议](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/agentrouter.go#L129-L137) · [奖励处理依据](https://github.com/suprelory/octopus-plus/blob/a20d4a50fe1ffb5e5e7390cea21aa2f638c3559d/internal/sitesync/sync.go#L83-L89)

## 6. SQLite v11 与代码改动

迁移在一个事务内扩充 `sites.kind` 的 CHECK 约束。先逐行复制现有类型，再替换列。修改后的库同时支持 New API、Sub2API、AnyRouter 和 AgentRouter。迁移使用以下 DDL。

```sql
ALTER TABLE sites ADD COLUMN kind_v11 TEXT NOT NULL DEFAULT 'new-api'
  CHECK (kind_v11 IN ('new-api','sub2api','anyrouter','agentrouter'));
UPDATE sites SET kind_v11 = kind;
ALTER TABLE sites DROP COLUMN kind;
ALTER TABLE sites RENAME COLUMN kind_v11 TO kind;

CREATE TABLE agentrouter_sessions (
  account_id TEXT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
  verified_user_id INTEGER CHECK (verified_user_id > 0),
  bound_login_fingerprint BLOB,
  session_box BLOB,
  revision INTEGER NOT NULL DEFAULT 1,
  owner TEXT,
  lease_until INTEGER,
  needs_credentials INTEGER NOT NULL DEFAULT 0 CHECK (needs_credentials IN (0,1)),
  reason TEXT NOT NULL DEFAULT '',
  last_login_at INTEGER,
  last_login_result TEXT NOT NULL DEFAULT '',
  session_updated_at INTEGER,
  balance_quota INTEGER,
  balance_usd TEXT,
  balance_rate_source TEXT,
  balance_at INTEGER,
  CHECK ((owner IS NULL) = (lease_until IS NULL))
);
PRAGMA user_version = 11;
```

`session_box` 的加密用途与主凭据不同，内部标明 Cookie 或 Bearer。`bound_login_fingerprint` 记录上次核实远端 ID 时对应的登录名指纹。`last_login_result` 保存最近一次登录的结果码，`last_login_at` 保存最近一次成功登录的时间。账号租约和会话修订号只保护这个账号。`runs.verify_config` 保存协议版本和提交时可用的身份依据，包括已知远端 ID、登录名指纹。业务日和时区已在 `runs` 中。`submit_ack` 只记录已验证、可归属目标日的签到回执。`attempts` 记录请求的起止时间、目标端点、HTTP 状态和白名单原因码。

设计阶段已用项目的 SQLite 驱动（SQLite 3.53.2）在内存中执行上述 DDL。三类 v10 站点的类型、模拟凭据字节、计划、历史、规则及会话修订号均保留。迁移后同一 AgentRouter 站点可建立两个账号，外键检查通过。人为制造新表名称冲突后，整个事务回滚，版本号和原类型约束恢复到 v10。

| 模块 | 改动 |
| --- | --- |
| `internal/agentrouter` | 独立处理密码登录、严格回执、本人日志匹配和只读会话。提取 AnyRouter 中可共用的 Cookie 状态及账号身份头。现有 AnyRouter 客户端要求请求先带 Cookie，AgentRouter 的首次登录需要支持空会话 |
| `internal/service`、`internal/store` | 增加类型、凭据校验、分用途加密、会话读写及 v11 迁移。轮换会话只更新派生密文。已有 AnyRouter 会话将 Cookie 保存到 `accounts.token_box`，这条写入路径须按站点类型区分 |
| `internal/checkin` | 接入统一手动、批量、调度与只读恢复分派。在登录前复用 `beginSubmitAt` 的事务检查，增加 AgentRouter 账号租约检查。区分明确拒绝与可能送达，保留对迟到响应的版本检查 |
| `internal/api`、`web/src` | 扩充类型、凭据输入与状态 DTO。账号总览返回 `balance_usd`、`rate_source`、`balance_at` 和历史值标记。站点详情说明登录副作用，执行记录显示登录和日志 GET 的端点、HTTP 状态及结果来源 |

## 7. 实施顺序与验收

1. **迁移与录入。** 建立 v10 三种站点的混合数据，验证升级、回滚、外键及原有密文字节、计划、历史和会话修订号。覆盖同站多账号、重复登录名、用户名与邮箱、含空格和 Unicode 的密码，以及不同平台凭据混传。
2. **协议与证据。** 模拟正常回执、有回执无会话、旧版自动签发 Bearer、仅登录成功、`checked_in:false`、字符串布尔、错误业务响应、截断 JSON、HTML、429 和 5xx。校验有效回执遇日志或余额失败仍可完成。模拟站点对 `/api/user/sign_in` 和 `/api/user/checkin` 的 POST 计数均应为 0。
3. **日志与日期。** 覆盖预先已签、同秒登录、目标日日志补证、普通充值、否定文本、错误类型或身份、分页截断、毫秒和未来时间、跨午夜及夏令时。重复查看和历史恢复均不能增加新领奖励。
4. **并发与恢复。** 在登录登记后发包前、远端处理后落库前、回执落库后补查前三个位置模拟进程终止。由定时、手动和批量同时触发同一任务，断言每个可能已送达的登录最多一次。并发测试手工换证与迟到的 Cookie、账号代理覆盖及双账号身份隔离。
5. **Web 与回归。** 浏览器用两个账号走完录入、测试会话、登录签到、余额、只读核对和历史展示。分别统计保存页面、自动刷新、图标及余额引起的远端登录次数。检查管理输出和日志脱敏，运行 Go 竞态测试、前端构建及现有三类站点回归。

方案依据是参考仓库的协议与测试。真实部署首次可通过用户主动发起的一次「登录并签到」核对其回执、日志内容及会话形式。
