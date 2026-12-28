# SignPlex 优化计划

代码基线为 `0366925`（2026-12-27）。初稿整理于 2026-12-28，复核于 2026-12-29。

**15 项优化中，12 项已在本地通过验收。** 已统一 Cron 预览与保存，优化独立读、历史索引、总览查询、代理复用和历史汇率查询。管理面板新增登录限频、会话上限、可信反代与 Cookie 策略、请求异常恢复和可选访问日志。第四批补充更新检查的代理配置、存活与就绪探针及镜像健康检查。剩余 3 项涉及中文字体、SQLite 参数和大文件拆分。

## 排期与进度

保留原有 15 个编号，按实施顺序排列。初次核查时，7 项核心判断成立，6 项需要修正或限定场景，2 项属于工程取舍。各项末尾的复选框记录验收进度。

| 编号 | 排期 | 优先级 | 核查结论 | 进度与下一步 |
| --- | --- | --- | --- | --- |
| [OPT-01](#opt-01-统一-cron-预览与保存) | 首批 | P0 | 需修正 | 已完成，预览与保存共用后端校验和计算 |
| [OPT-02](#opt-02-消除编辑器同步扫描) | 首批 | P0 | 成立 | 已完成，移除同步搜索，合并输入并取消旧请求 |
| [OPT-06](#opt-06-分离独立读查询) | 首批 | P1 | 成立 | 已完成，独立读使用读池，保留写事务边界 |
| [OPT-09](#opt-09-优化历史分页和渠道查询) | 首批 | P1 | 需修正 | 已完成，v27 增加三个索引，保留投递历史与依赖 |
| [OPT-03](#opt-03-限制登录失败频率和会话数量) | 部署相关 | P0/P1 | 成立 | 已完成，限制单 IP 与全局失败次数，最多保留 64 个会话 |
| [OPT-05](#opt-05-明确反代下的-cookie-策略) | 部署相关 | P1 | 有条件 | 已完成，可强制 Secure，默认仅采信配置的反代 |
| [OPT-04](#opt-04-补齐-api-异常处理和日志) | 部署相关 | P1 | 成立 | 已完成，统一请求 ID、安全头、异常恢复及可选访问日志 |
| [OPT-08](#opt-08-批量读取总览数据) | 第二批 | P1 | 成立 | 已完成，非空总览固定 5 次查询，按各站点当地日期统计 |
| [OPT-10](#opt-10-复用同版本代理连接) | 第二批 | P1 | 成立 | 已完成，连接按代理版本复用，保留账号隔离和独立拨号策略 |
| [OPT-11](#opt-11-缩短历史汇率查询等待) | 第二批 | P1/P2 | 需修正 | 已完成，临时故障时历史查询退避，保留实时刷新能力 |
| [OPT-12](#opt-12-说明更新检查的代理配置) | 第四批 | P2 | 需修正 | 已完成，补齐进程和 Compose 配置及代理选择测试 |
| [OPT-14](#opt-14-区分存活和就绪探针) | 第四批 | P2 | 成立 | 已完成，分开探测 HTTP 响应和 SQLite 读取，镜像使用就绪检查 |
| [OPT-13](#opt-13-衡量中文字体的发布成本) | 按需 | P2 | 需修正 | 按包体目标和跨平台显示效果取舍 |
| [OPT-07](#opt-07-评估-sqlite-参数与空间回收) | 按需 | P2 | 工程取舍 | 保留持久性默认值，按指标决定是否调整 |
| [OPT-15](#opt-15-按职责拆分大文件) | 按需 | P2 | 工程取舍 | 随功能迭代拆分，单独提交纯移动 |

## 首批 · 调度正确性与数据库查询

### OPT-01 统一 Cron 预览与保存

旧版前端只搜索未来 35 天，可能漏掉闰日，也可能接受后端会拒绝的计划。现在[预览接口](internal/api/schedule.go)和保存都调用 [`nextPlan`](internal/service/config.go#L273-L298)，由 [`schedule.Parse` 和 `NextUnix`](internal/schedule/schedule.go#L23-L54)校验时区、表达式、随机延迟及下次执行时间。

**保留日期与星期的 OR 语义。** `robfig/cron/v3@v3.0.1` 在日期和星期都明确限定时按 OR 匹配。任一字段带通配标志时按 AND 匹配。`*/1` 保留通配标志，旧版前端只识别字面量 `*`。

固定起点为 2026-01-02 00:00 UTC（星期五），下表比较未叠加随机延迟的基础时间。

| 输入 | 旧版前端 | 当前预览与保存 |
| --- | --- | --- |
| `0 8 15 * 1` | 1 月 5 日 08:00 | 1 月 5 日 08:00，星期一已满足条件 |
| `0 8 */1 * 1` | 1 月 2 日 08:00 | 1 月 5 日 08:00 |
| `0 8 * * 7` | 1 月 4 日 08:00 | 拒绝星期 7，周日可写 `0` 或 `SUN` |
| `0 8 * * MON-FRI` | 格式错误 | 1 月 2 日 08:00 |
| `0 8 ? JAN MON` | 格式错误 | 1 月 5 日 08:00 |
| `0 8 29 2 *` | 有效，缺少下次时间 | 2028 年 2 月 29 日 08:00 |
| `0 8 31 2 *` | 有效，缺少下次时间 | 拒绝不可达计划 |
| `0 8 * * *` 配无效时区 | 回退到 UTC | 拒绝无效时区 |

[鉴权路由](internal/api/server.go#L90-L93)提供 `POST /api/v1/schedule/preview`。请求包含生效的 `cron`、`timezone` 和 `random_delay_minutes`。服务端按当前时间返回下一次基础触发时间 `next_at`（Unix 秒）及延迟上限。预览不抽取随机数，也不改动账号已排定的任务。

- [x] **验收**　[固定时钟测试](internal/api/schedule_test.go)逐行比较预览和保存，涵盖夏令时跳时、账号继承与覆盖、跨日延迟和无效输入。[鉴权测试](internal/api/server_test.go)覆盖未登录请求。

### OPT-02 消除编辑器同步扫描

基线在渲染闰日样例时创建了 842 个 `Intl.DateTimeFormat` 实例，Chromium 159 的同步计算中位数为 33.2 ms。现在[计划编辑器](web/src/editors.tsx)在输入停止 250 ms 后请求预览，还会显示随机延迟可能跨越的日期。前端只保留[常见计划的简短描述](web/src/lib/cron.ts)。

表达式、时区、延迟或模式改变时，编辑器清除旧结果、取消待发或进行中的请求并忽略迟到响应。校验错误直接显示服务端提示。预览服务不可用时仍可提交，保存时重新校验。

- [x] **验收**　[浏览器回归](web/tests/ui-smoke.mjs)覆盖连续输入、闰日和跨日窗口、无效时区、星期 7、旧请求取消、模式切换及预览失败后保存。[描述测试](web/tests/cron-theme.test.ts)覆盖常用表达式和复杂计划。

### OPT-06 分离独立读查询

[SQLite 连接池](internal/store/store.go)保留单写连接与最多四个只读连接。基线占住写连接后，读取 User-Agent 超过 80 ms 截止时间。现在独立读取通过 `Reader()` 查询，涉及多次查询且需要一致视图的操作通过 `Read()` 使用同一快照。

- [站点、代理、账号归属与余额](internal/api/server.go)、[图标缓存](internal/api/site_icon.go)、[User-Agent](internal/service/settings.go)、[代理配置](internal/service/proxies.go)、[批次状态](internal/checkin/batches.go)和[渠道列表](internal/notification/channels.go)已迁移。暂不增加设置缓存。
- [站点检查与账号列表](internal/api/server.go#L371-L384)共用只读事务。[账号测试](internal/checkin/worker.go#L778-L801)在同一快照读取账号和站点，发起网络请求前释放事务。
- 写事务内的读取、`UPDATE … RETURNING`、任务认领和[通知发送前的版本与租约复核](internal/notification/worker.go#L129-L143)保持原有顺序。

**本地并发实验**　在 v26 临时库中同时清理 2,000 条记录、对 20 个账号发起签到，并用 4 个并发客户端请求站点、账号、代理、渠道和设置共 600 次。三轮中位数如下，计时包括本地 HTTP 处理，不含网络往返。

| 指标 | 迁移前 | 迁移后 |
| --- | ---: | ---: |
| 写池 `WaitCount` 增量 | 799 次 | 11 次 |
| 写池 `WaitDuration` 增量 | 487.64 ms | 55.12 ms |
| 查询请求 P95 | 3.07 ms | 1.01 ms |

- [x] **验收**　[写连接占用测试](internal/api/read_pool_test.go)确认独立读不会等待写池，未提交的更新不可见，提交后和修改设置后均能读到新值。[进行中的批次](internal/checkin/batches_test.go)仍可查询，通知租约与渠道变更回归通过。

### OPT-09 优化历史分页和渠道查询

[v27 迁移](internal/store/migrations/027_history_indexes.sql)增加以下索引。保留 `runs_due`、[`runs_cleanup_date`](internal/store/migrations/022_history_cleanup.sql#L68-L71) 和原有渠道历史索引。

| 查询 | 新索引 | 执行计划变化 |
| --- | --- | --- |
| [执行记录按状态分页](internal/checkin/runs.go#L127-L208) | `runs_by_state_day` | 按状态查找，按业务日期和 ID 倒序取行 |
| [全局投递分页](internal/notification/history.go#L33-L76) | `deliveries_visible_time` | 只索引可见记录，按创建时间和 ID 倒序取行 |
| [渠道最近成功时间](internal/notification/channels.go#L98-L101) | `deliveries_visible_channel_sent` | 按渠道查可见记录的最大 `sent_at`，最新错误仍用原索引 |

**本地实验**　在 v26 临时库中生成 100 个账号、36,500 条执行记录、20 个渠道和 20,000 条投递。约三分之一投递已软删，分页取前 30 行。表中为每个场景预热后 120 次服务层调用的 P95，单位为毫秒。分页包含 COUNT、取行和解码，无外部汇率请求。

| 查询 | 原索引 | 仅加两个分页索引 | v27 三个索引 | 再加渠道创建时间索引 |
| --- | ---: | ---: | ---: | ---: |
| `failed` 执行记录 | 9.26 | 0.64 | 0.71 | 0.66 |
| 可见投递全局列表 | 15.63 | 0.87 | 0.98 | 1.05 |
| 渠道列表及最近状态 | 7.13 | 6.94 | 0.28 | 0.25 |
| 单渠道投递分页 | 0.65 | 0.76 | 0.34 | 0.31 |

**取舍**　前三个索引合计增加 1,416 KiB。第四个候选 `deliveries_visible_channel_time` 再占 264 KiB，渠道列表和单渠道分页 P95 各再减少约 0.03 ms，暂不加入。最新错误子查询仍需处理创建时间相同的记录，外层渠道排序也保留。

单独测 COUNT，执行记录从 0.14 ms 到 0.24 ms，仍用 `runs_due`，投递从 1.40 ms 到 0.63 ms。事务内批量插入 1,000 行再回滚，执行记录耗时从 10.48 ms 到 9.62 ms，投递从 8.91 ms 到 9.45 ms。写入结果受本机波动影响，未计持久化提交。

**保留投递行。** [`prune`](internal/notification/events.go#L250-L262)已清理过期尝试、消息正文和已处理变更。[软删](internal/notification/history.go#L163-L168)保留事件键与状态，供[去重和依赖](internal/store/migrations/020_notifications.sql#L33-L53)及[恢复通知](internal/notification/events.go#L308-L329)使用。执行历史清理也会[保留投递快照](internal/historycleanup/worker.go#L213-L234)。若空间持续紧张，另行设计归档条件，排除仍可能重放或有依赖的事件。

- [x] **验收**　[新库和升级库](internal/store/schema_equivalence_test.go)结构一致，覆盖 v26 升级。`EXPLAIN QUERY PLAN` 确认两个分页查询不再临时排序。[同时间戳分页与软删](internal/notification/history_test.go)、渠道状态、[去重、人工重试和恢复通知](internal/notification/notification_test.go)均通过。

## 部署相关 · 管理面板防护

[服务](cmd/signplex/main.go)仍默认监听回环地址，[Compose](compose.yml)默认只发布到宿主机回环地址。非回环监听或配置可信反代时必须设置管理令牌。新增选项已写入 [环境变量模板](.env.example)和[运维指南](docs/usage.md#反向代理与管理会话)，现有本地 HTTP 部署可沿用默认配置。

### OPT-03 限制登录失败频率和会话数量

[登录校验](internal/api/login.go)在同一把锁下核对最近 60 秒的失败次数。每个 IP 最多失败 5 次，单进程全局最多 60 次。两项预算共用最多 60 条记录，新登录时清理到期项。达到任一上限后返回 429 和向上取整的 `Retry-After` 秒数。受限请求不延长等待时间，已登录会话仍可使用。

[管理会话](internal/api/access.go)保留 12 小时空闲过期、7 天绝对期限和每分钟最多一次续期。成功登录先移除过期会话，仍达到 64 个时淘汰最久未续期的一项。限频和会话均保存在进程内，重启后清空，多实例之间不共享。

- [x] **验收**　[限频测试](internal/api/login_test.go)使用可控时钟核对到期恢复、全局与单 IP 预算、并发容量和淘汰顺序。[会话测试](internal/api/access_test.go)覆盖本机免登录、续期、注销及过期会话不可恢复。

### OPT-05 明确反代下的 Cookie 策略

[启动配置](cmd/signplex/http.go)默认忽略来源和协议转发头。`SIGNPLEX_TRUSTED_PROXIES` 可指定可信直连代理的 IP 或网段。仅接受它覆盖的单值 `X-Forwarded-For` 和 `X-Forwarded-Proto`，来源地址无效或有多值时按直连 IP 限频。

[登录和注销](internal/api/access.go)使用相同的 Cookie 策略。本地默认按 TLS、HTTPS Origin 或可信代理传来的 HTTPS 协议自动判断。仅通过 HTTPS 访问的面板可设 `SIGNPLEX_SECURE_COOKIE=true` 强制使用 `Secure`。保留 `HttpOnly`、`SameSite=Strict` 和 `/api/v1` 路径。

- [x] **验收**　[Cookie 测试](internal/api/access_test.go)覆盖本地 HTTP、直接 TLS、缺少 Origin 的 HTTPS 反代、无效或不可信的转发头及强制配置。[进程测试](cmd/signplex/http_test.go)验证环境变量解析、可信代理必须配置管理令牌和真实 HTTP 回源时的登录与注销。

### OPT-04 补齐 API 异常处理和日志

[请求中间件](internal/api/http_middleware.go)在主机、来源和会话检查前生成请求 ID，并统一设置 `nosniff` 和 `no-referrer`。API 默认 `no-store`，静态资源和站点图标继续按原策略缓存。`SIGNPLEX_ACCESS_LOG=true` 可单独开启 JSON 访问日志，默认关闭。只记录请求 ID、HTTP 方法、路由模板、实际状态码和耗时，未匹配时不回退到原始路径。

[普通错误](internal/api/server.go)和请求处理中的 panic 均可按请求 ID 排查。恢复时丢弃未提交的响应头，返回统一的 JSON 500。若已经写出响应头、正文或执行刷新，只记录异常并完成原有 [gzip 数据流](internal/api/compression.go)，不追加错误正文。日志省略 panic 原文和请求内容。

- [x] **验收**　[中间件测试](internal/api/http_middleware_test.go)覆盖访问日志开关、鉴权与来源拒绝、错误关联、敏感数据排除及普通和 gzip 响应在不同阶段发生 panic。[压缩回归](internal/api/compression_test.go)覆盖静态资源、JSON、HEAD、Range 和无正文响应。

## 第二批 · 总览与外部请求

### OPT-08 批量读取总览数据

[总览快照](internal/api/overview.go)仍在同一个只读事务内读取余额、代理和站点。基线每个站点额外查询一次账号和一次执行记录，共 `3 + 2N` 次顶层 SELECT。现在没有站点时只查 3 次，有站点时固定查 5 次。

[账号批量查询](internal/service/config.go#L256-L271)按站点分组，保留组内名称和 ID 排序。每个时区只计算一次当地七日窗口，执行记录按所有窗口的日期范围一次取回，再按所属站点的本地日期筛选。没有账号的站点继续返回空数组。

**本地对照**　在临时库中固定时钟，预热后各取 120 次快照。P95 仅计服务端快照耗时，分配量为每次调用平均分配的字节数。前三组使用 UTC，最后一组使用四个时区和 15,000 条执行记录。

| 站点 / 账号总数 | 查询次数 | 基线 P95（ms） | 当前 P95（ms） | 基线分配（B/次） | 当前分配（B/次） |
| --- | --- | ---: | ---: | ---: | ---: |
| 1 / 0 | 5 → 5 | 0.246 | 0.273 | 11,985 | 12,539 |
| 10 / 0 | 23 → 5 | 1.132 | 0.277 | 69,785 | 25,599 |
| 100 / 0 | 203 → 5 | 8.324 | 0.942 | 613,892 | 147,313 |
| 100 / 500 | 203 → 5 | 20.216 | 11.240 | 3,521,597 | 1,624,173 |

四组新旧快照序列化后的 CRC32 校验值均一致。100 个站点、500 个账号时 P95 降低约 44%，平均分配量减少约 54%。单个空站点的查询次数没变，本轮 P95 增加 0.027 ms，平均多分配 554 字节。

[轮询间隔](web/src/stores/workspace.ts#L62-L67)在手动批次或活跃执行时为 4 秒，等待自定义重试时为 15 秒，其余为 60 秒。[轮询器](web/src/lib/polling.ts#L1-L55)会在隐藏或离线时暂停，且等待上次请求完成再计时。

**暂缓强 ETag。** `as_of` 随当前秒数变化，API 默认 `no-store`，[前端请求封装](web/src/api.ts#L257-L283)会将直接收到的 304 视为失败。若传输仍是瓶颈，再分离时间元数据，设计业务变化、各时区换日和会话切换时的失效规则。

- [x] **验收**　[总览回归](internal/api/overview_test.go)统计实际查询次数，覆盖排序、空列表、七日统计、今日任务 ID、等待换日与重试状态。固定在 UTC 1 月 2 日 10:30，验证 UTC−12 和 UTC+14 的七日窗口并集为 9 天，各站点只统计自身的 7 天。

### OPT-10 复用同版本代理连接

[已保存的代理](internal/service/proxies.go)在每次使用前通过读池核对配置，按代理 ID 和版本复用 [HTTP Transport](internal/outbound/route_pool.go)。每个操作独立构造客户端和请求，保持账号的 Cookie 和请求头隔离。空代理 ID 走默认网络，未保存的代理草稿单独拨号。[外部图标](internal/siteicon/transport.go#L22-L47)保留地址校验和指定 IP 拨号，[自定义 HTTP 写请求](internal/customhttp/client.go)继续使用独立连接。

每个 [Store](internal/store/store.go) 最多缓存 64 条路由，每条最多保留 16 条空闲连接。路由空闲 90 秒后回收。容量满时淘汰最久未使用的空闲路由，全部在用时为当前操作创建独立路由。更新或删除成功提交后，停止分配旧版本，正在使用它的请求和后台汇率查询可以完成，最后一次释放时关闭旧连接。关闭 Store 时清空缓存。

**本地对照**　模拟 HTTP 代理中，连续 5 次独立获取路由、发起请求、读完响应并释放路由，TCP 连接数由 5 条降至 1 条。实际复用率还取决于代理和目标服务的长连接策略。

- [x] **验收**　[服务层测试](internal/service/proxy_route_test.go)验证跨账号请求隔离、连接数、配置替换与删除期间的在途响应、版本校验和关闭回收。[连接池测试](internal/outbound/route_pool_test.go)覆盖并发首次借用、重复释放、更新与查询交错、后台持有、容量和空闲期限。[协议测试](internal/outbound/proxy_test.go)覆盖 HTTP、HTTPS、CONNECT、SOCKS5 和 SOCKS5H。

### OPT-11 缩短历史汇率查询等待

[历史换算](internal/checkin/runs.go#L264-L307)在读事务结束后按站点地址和代理分组，最多并发 4 组，整页保留约 5 秒等待预算。仅对缺少美元快照且需要换算的记录查询当前汇率。响应使用 `current_rate_usd` 标识现价，保留数据库中的原始回执和[签到时的美元快照](internal/checkin/worker.go#L728-L740) `quota_usd`。

[汇率缓存](internal/newapi/balance.go)按代理版本和完整站点地址（含部署路径）隔离。成功结果保留 1 分钟，同键并发加载继续由 `singleflight` 合并，单个等待者取消不影响其他调用。临时失败后，历史查询在 10 秒内直接显示原始 quota，若上游 `Retry-After` 指定更长的等待时间，则按其提示延长。取消、无效汇率和非临时错误不触发退避。签到和余额查询仍可直接刷新，刷新成功后历史页立即复用新汇率，刷新失败也不会缩短已有的限流等待时间。

**本地对照**　同站点连续翻两页，每页 30 条待换算记录。成功时仍只请求上游 1 次，持续返回 503 时由 2 次降至 1 次。仅含美元快照的页面请求上游 0 次。首次未命中缓存时仍可能等到整页预算耗尽，暂缓异步补价。

- [x] **验收**　[客户端测试](internal/newapi/balance_test.go)覆盖同键合并、取消、退避到期、秒数和 HTTP 日期两种限流提示、代理版本和部署路径隔离。[历史分页测试](internal/checkin/rewards_test.go)核对上游请求次数、快照与临时换算结果，确认历史回执未被改写。

## 第四批 · 更新检查与健康探针

### OPT-12 说明更新检查的代理配置

[更新检查器](internal/update/checker.go#L93-L150)沿用 Go 默认传输配置，自动和手动检查都遵循 `HTTPS_PROXY` 与 `NO_PROXY`。[Compose](compose.yml) 通过 `SIGNPLEX_HTTPS_PROXY` 和 `SIGNPLEX_NO_PROXY` 显式传入这两个变量。示例见[环境模板](.env.example)和[更新检查与代理](docs/usage.md#更新检查与代理)。其他使用默认网络的 HTTPS 请求也可能受影响，面板暂不提供更新检查专用的代理选择。

- [x] **验收**　[代理测试](internal/update/proxy_test.go)在独立进程中拦截拨号，验证直连、使用代理和排除 GitHub 的行为，并检查 10 秒超时、HTTPS 同主机重定向限制和失败冷却。测试未连接外部服务。

### OPT-14 区分存活和就绪探针

[探针路由](internal/api/server.go#L81-L85)保留主机访问限制，无需管理会话。`GET /healthz` 仅确认 HTTP 服务能响应。`GET /readyz` 通过[只读查询](internal/api/health.go)检查 `settings` 固定行，超时设为 500 毫秒。读就绪不保证数据库可写或外部站点可用。

[镜像](Dockerfile#L29-L35)内置 [`signplex healthcheck`](cmd/signplex/healthcheck.go)，根据监听地址直连 `/readyz`，不使用环境代理或跟随重定向。[运维指南](docs/usage.md#健康检查)说明了检查范围和异常处理。

- [x] **验收**　[探针测试](internal/api/health_test.go)覆盖管理鉴权、主机限制、写连接占用、读池超时与恢复、配置行缺失和读池关闭。读失败时就绪返回 503，存活仍返回 200，响应不含内部信息。[命令测试](cmd/signplex/healthcheck_test.go)覆盖实际服务、监听地址、超时、重定向和异常正文。

## 按需推进 · 体积与维护

### OPT-13 衡量中文字体的发布成本

[前端入口](web/src/main.tsx#L26)已导入 Noto Sans SC，[主题](web/src/theme.css#L2)将它列为首选字体。[Git 忽略 dist](.gitignore#L12)，[容器构建](Dockerfile#L1-L21)会重建前端并通过 [Go embed](web/embed.go#L9) 嵌入产物。

Vite 内存构建共 5,425,947 字节，其中 98 个 Noto 字体文件占 4,491,296 字节。仅移除入口导入后产物为 822,202 字节，含 CSS 变化共减少约 4.39 MiB。浏览器按字符范围请求分片，首屏下载量还需单独测量。

- [ ] **验收**　有包体目标时，对比当前方案与 Geist 加系统中文字体的前端产物、二进制、镜像及首屏传输量。检查[字体与表格布局](web/tests/ui-typography.mjs)、中文缺字和金额对齐，再决定是否精简。

### OPT-07 评估 SQLite 参数与空间回收

[数据库初始化](internal/store/store.go#L125-L144)启用 WAL，新库实测 `synchronous=FULL`、`auto_vacuum=NONE`。[历史清理](internal/historycleanup/worker.go#L76-L188)已分批提交，释放的页可被 SQLite 复用。WAL 下切换到 NORMAL 可能在断电时丢失最近已提交的事务，影响[外部提交前的状态登记](internal/checkin/worker.go#L383-L395)。

**实施**　保留当前持久性默认值。先观察提交延迟、WAL 大小、`page_count`、`freelist_count` 和内存，再评估低频 `PRAGMA optimize`。已有 NONE 模式库切到 INCREMENTAL 通常需要重建，单独执行 `incremental_vacuum` 不会回收文件空间。

- [ ] **验收**　如需调整，先用副本比较写延迟、空间和内存，验证断电恢复、任务一致性、备份与回退。缺少收益证据时保留原参数。

### OPT-15 按职责拆分大文件

[签到执行](internal/checkin/worker.go)、[API 路由](internal/api/server.go)、[配置服务](internal/service/config.go)和[执行记录](internal/checkin/runs.go)各约 580 至 880 行。随相关功能迭代，优先拆出历史查询与价格换算，再按站点、账号和代理分离 HTTP 处理器。

- [ ] **验收**　纯移动与行为改动分开提交。保留任务认领、提交登记和完成写回的事务边界，确认路由、接口响应和现有测试行为不变。

## 验证范围与后续复测

- 第四批通过 `go test -count=1 ./...`、`go vet ./...`、`go test -race -count=1 -timeout=10m ./...` 和 Windows、Linux amd64 构建。实测服务就绪和停止时，`signplex healthcheck` 退出码分别为 0 和 1。已核对 Compose 变量、镜像检查命令、CI 脚本语法和发布包文档链接。本机缺少容器运行环境，[容器测试](.github/workflows/ci.yml)将在 CI 中验证启动和重启后的健康状态。
- 部署相关改动通过 `go test ./... -count=1`、`go vet ./...`、`go test -race -count=1 ./cmd/signplex ./internal/api` 和 `git diff --check`。本地启动子进程验证了 HTTP 回源的会话 Cookie 与访问日志。已核对 Compose YAML 和环境变量模板，未启动 Docker 容器或接入生产反代。
- 前两批回归通过 `go test ./... -count=1`、`go vet ./...` 和 `git diff --check`。API、签到、通知、配置服务、存储、出站连接、New API、站点图标和自定义 HTTP 九个包还通过了 `-race` 竞态检查。
- `web` 下通过 `pnpm run test`（样式、分包检查和 68 个单元测试）、生产构建及 `node tests/ui-smoke.mjs` 浏览器回归。另用本地实例检查了时区切换和跨日预览。
- 基线 Cron 数据为预热后 11 次计时的中位数。单独 COUNT 取 7 组批量查询的单次均值中位数，批量插入取 11 次中位数。所有数据库实验均用临时库和模拟上游。生产并发、外网延迟、断电恢复和完整镜像体积需按部署环境复测。
