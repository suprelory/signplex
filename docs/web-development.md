# Web 前端开发

前端使用 React、TypeScript、Vite、Tailwind CSS 4、shadcn/ui 和 Zustand 5。在 `web` 目录执行 `pnpm install --frozen-lockfile` 安装依赖，`pnpm dev` 启动开发服务，`pnpm run build` 执行类型检查并构建。开发服务将 `/api` 转发到 `http://127.0.0.1:8080`，需要同时运行 Go 服务。

构建产物仍在 `web/dist`，由 Go 的 `embed` 打入程序。Tailwind 只参与构建，不增加浏览器端 JavaScript 运行时，也不需要 CDN。

## 样式入口与层级

`src/main.tsx` 统一引入 `src/app.css`：

| 文件或层级 | 用途 |
| --- | --- |
| Tailwind `theme` 层 | 默认设计变量、间距和标准断点 |
| `src/theme.css` | SignPlex 主题变量、工具类映射、字体和附加断点 |
| `src/styles.css`，`components` 层 | 现有基础规则、组件布局和响应式样式 |
| `src/components.css`，`components` 层 | shadcn 组件与现有布局的适配、原生控件基础规则 |
| `src/loading.css`，`components` 层 | 页面、表格、表单骨架和顶部加载进度条 |
| `src/settings.css`，`components` 层 | 设置页分类、服务卡片、表单与移动端通知布局 |
| Sonner 样式，`components` 层 | 操作提示、移动端定位和堆叠 |
| Tailwind `utilities` 层 | 新组件使用的工具类，可覆盖旧组件的普通样式声明 |

顺序固定为 `theme → base → components → utilities`。业务样式应归入对应层，不要在入口追加未分层的全局规则，否则普通声明会优先于工具类。现有减少动画的 `!important` 规则继续生效。

当前有意不引入 Tailwind Preflight：现有表单和列表仍使用浏览器默认样式与项目自己的基础规则。通用组件显式设置边框、内边距和字体；弹窗统一使用 Radix Dialog，不再使用原生 `<dialog>`。界面跟随系统的浅色或深色设置，`dark:` 变体与深色变量使用同一个 `prefers-color-scheme: dark` 条件，没有手动切换入口。

源码扫描限定为 `src` 和 `index.html`。使用完整的工具类名称，例如 `bg-primary text-primary-foreground`；动态状态使用完整类名的映射，不要拼接 `bg-${color}` 之类无法静态识别的类名。

## 主题变量

颜色保持当前紫色主题，集中定义在 `src/theme.css` 的 `:root` 中，经 `@theme inline` 映射到工具类。旧组件也引用相同的变量。

深色变量在同一文件的 `@media (prefers-color-scheme: dark)` 中覆盖浅色值。样式表在首帧前生效，不需要脚本，CSP 保持不变。`color-scheme: light dark` 让原生控件、滚动条和日期选择器跟随系统。深色下主操作和危险操作改为浅色填充配深色文字，作为文字或填充都保持 4.5:1。活动图在两种主题下都使用自己的深色底。多数站点图标是透明底的深色图形，深色主题为已加载的图标加浅色底板。新增颜色时须同时提供两种主题的值；`pnpm test:ui` 会在深色主题下检查各页面和站点编辑器的文字对比度。

| 语义 | 工具类示例 |
| --- | --- |
| 页面背景、正文 | `bg-background text-foreground` |
| 卡片、弹层 | `bg-card text-card-foreground`、`bg-popover text-popover-foreground` |
| 主操作、次要操作 | `bg-primary text-primary-foreground`、`bg-secondary text-secondary-foreground` |
| 弱化背景、辅助文字 | `bg-muted text-muted-foreground` |
| 危险操作 | `text-destructive`、`hover:bg-destructive-muted` |
| 边框、输入框边框、焦点 | `border-border`、`border-input`、`outline-ring` |
| 成功、警告、提示、暂停 | `bg-success text-success-foreground`，其他状态对应 `warning`、`info`、`neutral` |
| 签到失败 | `bg-destructive-muted text-destructive`，需要处理、结果未知和过期使用警告色 |
| 侧栏 | `bg-sidebar text-sidebar-foreground` |

`--muted` 表示背景色；辅助文字使用 `--muted-foreground`。旧的 `--ink`、`--line`、`--violet` 分别由 `--foreground-strong`、`--border`、`--primary` 替代。

`font-sans` 依次使用 Geist 拉丁字体、苹方、微软雅黑及 Noto / 思源中文字体。正文字重采用 400、500、600、700，中文标题字距为 0。字号使用 `--text-xs/ui/sm/base/lg/xl/2xl` 对应的七档变量，默认根字号下为 12、13、14、16、20、24、30px。输入框、控件、面板和弹窗的圆角均从同一个 `--radius` 推导。状态标签使用各自的文字色、浅色背景及圆点填充色。

页面内容的 180ms 入场动效、按钮按压缩放和表格行渐入仅在系统允许动态效果时启用。表格行的入场延迟最多为 250ms。

Tailwind 标准断点保留，另提供 `compact`（38.125rem）、`tablet`（50rem）、`desktop`（67.5rem）、`wide`（93.75rem），在默认 16px 根字号下分别对应现有 610、800、1080、1500px 布局宽度。旧媒体查询保持原样；迁移时需检查临界宽度，因为 Tailwind 的 `max-*` 使用严格小于条件。

## 通用组件

应用图标使用 [mark.svg](../web/public/mark.svg)：深浅紫色叠片表示多站点，白色勾号表示签到完成。侧栏、登录页、移动端品牌标记与浏览器 favicon 共用此文件；优先使用 SVG 以保持小尺寸清晰。[512px PNG](assets/signplex-icon.png) 可用于外部展示，[设计预览](assets/icon-preview.png) 包含深浅背景和 16–64px 效果，其可编辑源文件为 [icon-preview.svg](assets/icon-preview.svg)。

`components.json` 指向现有 Vite 项目，`@/` 对应 `src/`。`src/components/ui` 基于 shadcn/ui 的 New York 组件源码，按项目主题做了调整，交互使用按需引入的 Radix 包。保留的 MIT 许可在 `public/shadcn-license.txt`，随构建产物打包。后续使用 shadcn CLI 添加或更新组件时，需审查差异，避免覆盖项目的布局和交互约定。

- `Button` 统一普通、边框、轻量和危险操作，以及尺寸和禁用状态。默认 `type="button"`，提交按钮必须显式指定 `type="submit"`。`asChild` 可保留链接语义。
- `Input`、`Textarea` 和 `NativeSelect` 保留原生 `name`、`required`、`disabled` 和 `FormData` 行为。`Checkbox` 使用 `onCheckedChange`，布尔值按 `checked === true` 处理；有 `name` 的复选框通过 Radix 的原生输入参与表单提交。
- `Card`、`Table`、`Badge` 和 `Alert` 统一面板、表格、状态和错误提示。表格外层继续保留 `.table-scroll`，账号和代理表格的小屏卡片布局继续由页面样式控制。
- 业务弹窗使用 `ui.tsx` 的 `Modal`，内部采用 `Dialog`。传入 `busy` 阻止提交期间的关闭、Escape 和遮罩点击，关闭后返回触发按钮；复杂 HTTP 表单允许更宽的弹层，长表单在视口内滚动。
- 删除等危险操作调用 `ui.confirm({ title, description, actionLabel, work })`。`work` 应直接返回请求 Promise，不要嵌套吞掉异常的 `ui.act`；确认框等待成功后关闭并刷新，失败时显示错误并允许重试。初始焦点放在取消按钮。
- 成功和失败提示通过 `ui.notify` 使用 Sonner 队列。移动端提示避开底部导航，提示层位于弹窗之下。
- `Tabs`、`Switch`、`DropdownMenu` 和 `Collapsible` 用于设置分类、启用开关、次要操作与折叠详情，保留 Radix 的键盘导航和焦点行为。设置开关只修改草稿，由对应模块保存；`SettingsActions` 在有修改时统一显示保存与取消，`SettingsDetails` 按需展开辅助信息。

生产页面的 CSP 要求样式来自同源文件。`web/patches/` 中的 pnpm 补丁用于 Sonner 和 Radix 使用的 `react-remove-scroll-bar`。Sonner 的样式由 `app.css` 导入，Radix 管理 `body[data-scroll-locked]` 的计数，页面样式据此锁定滚动。升级这两个依赖时，用 `pnpm test:ui` 检查操作提示、弹窗滚动和浏览器的 CSP 事件。

Vite 对 `react`、`react-dom` 使用 `dedupe`，避免链接依赖或路径大小写差异导致重复 React 实例。仅过滤纯客户端应用中无效的依赖 `use client` 构建提示，其余警告正常显示。

首屏依赖通过 Rolldown 的 `output.codeSplitting.groups` 拆成 `vendor-react`（React、ReactDOM、scheduler）和 `vendor`（其余首屏依赖）。分组带 `$initial` 标签，只按需页面使用的依赖继续留在对应页面的 chunk。只改业务代码时这两个文件名不变，浏览器可以继续使用缓存。`pnpm test` 中的 `scripts/check-vendor-chunks.mjs` 会构建两次来验证这一点。

## 共享状态

`src/stores` 使用 Zustand 管理会话和跨组件共享状态，页面通过 selector 订阅，不再从根组件逐层传递 `ui`、`revision` 和刷新回调，也不再使用代理 Context。

| Store | 职责 |
| --- | --- |
| `session.ts` | 会话检查、登录、退出、会话过期，以及关联 store 的清理 |
| `workspace.ts` | `/overview` 快照、站点／账号／代理／余额、加载错误、刷新版本和请求取消 |
| `ui.ts` | 共享弹窗、危险操作确认、操作锁、通知、保存后的跳转和手动签到批次进度 |

读取单个字段使用 `useWorkspaceStore(state => state.revision)` 一类 selector；常用集合通过 `useSites()`、`useProxies()`、`useBalances()` 读取。多个界面操作可以使用 `useControls()`，内部通过 `useShallow` 保持选中结果稳定。只需要打开弹窗的组件应单独订阅 `useUIStore(state => state.open)`。`WorkspaceDialogs` 负责渲染共享弹窗，弹窗变化无需更新整个工作区。

工作区通常每分钟刷新，页面重新可见或网络恢复时也会检查。发起手动签到后立即检查总览，手动请求仍在执行或最新快照中有进行中的账号时，每 4 秒检查一次。后台检查复用进行中的刷新，有快照时刷新按钮仍可用。手动刷新和写入后的刷新取消旧请求，只有当前请求可以更新数据。后台快照更新不增加 `revision`，各页面独立安排轮询。手动刷新与写操作通过 `revision` 使当前页面重新取数。清理进度使用 `refresh({ invalidate: false })` 更新总览并单独刷新记录列表。刷新失败保留已有快照并显示错误。

写操作使用 `ui.act(resource, work, operation?)`。站点和账号使用各自的 API 路径作为资源键，站点操作与其所有账号互斥，同站不同账号可以并行。手动签到共享读取生效的代理和可能用到的验证平台配置，涉及这些配置的写操作须等签到结束。其他代理、User-Agent、清理策略和通知设置可独立修改。按钮和 store 使用同一个冲突判断，提交时同步取锁。编辑器和删除确认通过 `withLock` 保留表单内的错误与重试。

手动签到接口登记批次后立即返回，`ui.follow` 接着每 2 秒读取 `GET /runs/batches/{id}`，页面隐藏时改为 10 秒，失败时按倍数退避，最长 30 秒。操作锁一直保持到服务端结束批次。用户仍在原页面且没有其他弹窗时打开结果弹窗，逐个账号显示进度。弹窗可以随时关闭，签到在后台继续，结束时用提示告知结果。服务重启后批次进度不再可读，前端停止跟踪并提示到执行记录查看。

退出登录成功或收到 401 时，清除工作区数据、弹窗、操作锁和提示，取消工作区请求。API 层同时使旧会话请求的结果失效，防止迟到的 401 退出新会话。会话切换会使旧的界面操作回调失效，避免旧任务完成后重新打开弹窗、改变新会话的操作锁或跳转。异步操作应使用当前组件捕获的 `ui` 回调，不要在请求结束后重新读取新会话的 actions。保存回调只关闭对应的弹窗，并在用户未离开原页面时跳转到新站点。

所有 store 仅保存在内存中，管理令牌、账号凭据和表单草稿由所属组件管理。执行记录的筛选条件和页码保存在 URL hash 的查询串中，每页条数偏好使用 `localStorage` 的 `signplex:page-size`。存储不可用时仍可在当前列表切换每页条数。

管理会话使用 12 小时空闲期限和 7 天绝对期限。`useSessionActivity` 通过文档事件委托采集前台可信的控件点击、输入、键盘导航、滚轮和触摸滑动，覆盖 portal 弹窗；退出控件使用 `data-session-logout` 排除。不采集鼠标移动、焦点、程序事件或 `scroll`，避免将 `scrollTo()` 和后台任务视为操作。活动调用 `session.renew()`，每分钟最多发出一次 `POST /session/activity`，没有新操作就没有续期请求。网络失败保持当前界面，后续操作在节流期结束后可重试；不会自动重放业务写入。

`GET /session`、普通 API 和后台轮询只验证会话。页面恢复可见、网络恢复、缓存期限到达时调用 `session.check()` 向服务端确认，避免其他标签页已续期却被本地计时误判。有效的检查和续期只更新元数据，保留表单、操作锁和工作区快照。服务端返回 Unix 秒格式的 `server_time`、`expires_at`、`absolute_expires_at` 以及 `renew_after_seconds`；前端按相对时间和单调时钟控制请求。检查与续期共享一个最多 15 秒的请求，登录和退出会取消旧请求，旧响应不能影响新会话。

Cookie 在登录时设置 7 天的 `Max-Age` 和 `Expires`，续期响应不写 Cookie；实际权限仍由服务端两项期限共同控制。`BroadcastChannel` 仅发送变更通知，接收方重新查询服务器，不传递 Cookie、令牌或可信期限；不支持该接口时，其他标签页在下次检查或接口请求时获知变化。会话不持久化，进程重启后失效。

## 轮询与按需加载

页面请求通过 `usePolling` 和 `lib/polling.ts` 安排。回调返回下一次等待的毫秒数，返回 `false` 停止定时查询；页面重新可见或网络恢复时仍检查一次。下一次查询从上次完成后计算，慢请求不会叠加。页面隐藏、离线、依赖变化或组件卸载时取消请求与定时器。失败按 5、10、20、40、60 秒退避，上限 60 秒，成功后恢复正常间隔。请求必须传入回调提供的 `AbortSignal`，错误交给 `onError`，不要在回调中吞掉异常。

| 数据 | 可见页面中的刷新策略 |
| --- | --- |
| 工作区 | 手动签到进行中或账号处于 pending、checking、submitting、verifying 时 4 秒，否则 60 秒 |
| 手动签到批次 | 进行中时 2 秒，页面隐藏时 10 秒，失败后退避至最多 30 秒；结束后停止 |
| User-Agent、验证平台 | 60 秒 |
| 清理状态 | 有任务时 2 秒（执行记录）或 3 秒（设置）；空闲时 60 秒 |
| 签到记录 | 当前页有进行中的任务时 5 秒，否则 60 秒 |
| 签到详情 | 执行中 3 秒，等待后续重试 30 秒，结束后停止定时查询 |
| 通知渠道 | 30 秒，修改后立即刷新 |
| 投递历史 | 切换到历史视图后才查询；当前页有未完成投递时 5 秒，否则 30 秒 |
| 投递详情 | 未完成时 5 秒，完成后停止定时查询 |

通知渠道与投递历史分别请求、分别处理错误；输入批次编号、任务编号时等待 300 毫秒，避免每次键入都请求。筛选期间不展示旧条件的结果，返回渠道列表即取消历史请求。代理定位继续限制为两个自动请求并发，隐藏或离线时停止，恢复后补查到期节点。

设置页分类首次打开时才加载模块和数据。访问过的分类使用 `TabsContent forceMount` 保留组件状态，隐藏分类通过 `active` 参数暂停轮询和自动代理定位。不要仅隐藏 DOM 而继续请求，也不要在切换分类时卸载表单而丢失草稿。分类由 `#/settings/network`、`cleanup`、`verification`、`notifications` 路由决定，支持直接链接与浏览器前进、后退；草稿仅在当前设置页存活期间保存在组件内。

总览、站点、账号、执行记录、设置使用动态 `import()`。入口根据当前 hash 预加载该页面的代码，与会话检查并行。主导航在指针进入和键盘聚焦时预加载目标页面，业务数据由已登录的工作区和挂载后的组件请求。`lazyView` 为每个页面、面板和弹窗共享一次进行中的导入，成功后直接渲染已加载的组件。

页面首次加载时按布局显示骨架，等待超过 200 毫秒时显示 2px 顶部进度条。弹窗和设置面板使用各自的内容骨架。骨架对读屏软件隐藏，加载说明通过 `role="status"` 提供，动画遵守系统的减少动态效果设置。正在加载的弹窗可以关闭，焦点返回原按钮。

导入失败时，重试界面会以 `cache: 'no-store'` 读取入口 HTML。发现新的同源入口时，当前标签页将目标脚本地址记入 `sessionStorage` 并刷新一次。目标入口启动后清除标记，下次升级可再次恢复。如果刷新仍拿到旧 HTML，同一目标只尝试一次。入口相同、检查失败或浏览器存储不可用时均可手动重试。

## 列表与移动端

执行记录可按站点、账号、业务日期和签到状态组合筛选。`GET /api/v1/runs` 的 `state` 接受单个任务状态，`total` 和 `items` 使用相同条件。翻页或更改筛选期间保留旧行及分页器，旧行暂时不可操作。请求失败时保留旧结果并提供重试。610px 及以下用同一组列渲染带标签的记录，筛选在底部面板中一次应用。

执行记录链接支持 `#/runs?site=…&account=…&day=2026-11-30&state=failed&page=2&size=20`。筛选、页码和每页条数用 `replaceState` 就地更新，浏览器前进、后退和刷新均从当前链接恢复。切换筛选或每页条数回到第一页，清理记录后按新的总数修正越界页码。

仪表盘读取各站点本地业务日的 `today` 和 `today_run_ids`，可直接查看需处理账号的任务、更换凭据或重新签到。账号页的状态计数随搜索条件更新。未签到且已暂停的账号只计入「全部」。列表搜索在输入法选字后提交，最多 10 条结果时隐藏分页器。

活动图的柱子按已完成、进行中、需处理、失败分段堆叠，颜色来自 `--chart-*` 变量，与状态标签的色调一致。`/overview` 的 `activity` 为每天提供 `failed` 和 `attention`，进行中是其余部分。每根柱子可以聚焦，悬停、键盘聚焦和触屏点按都会显示当天各项数量；两端的提示向内对齐，窄屏下不会超出视口。

账号表的「更多操作」包含编辑计划和删除。站点详情及账号卡片的菜单包含启停和删除，删除项始终位于分隔线后，并打开确认框。账号余额明细和准确运行时间可以点击或用键盘打开。仪表盘和账号表各共用一个 30 秒时钟，页面隐藏时暂停，重新可见时立即校时。绝对时间按站点时区和显示精度复用格式化器，遇到浏览器不支持的时区会标明 UTC。

Go 按请求的 `Accept-Encoding` 压缩静态文本和 API JSON。每个嵌入文件在首次 gzip 请求时压缩一次，JSON 按响应压缩并复用 writer。静态资源和 API 各自保留原缓存策略，协商的响应带上 `Vary: Accept-Encoding`。图片、字体、HEAD、Range 和无正文响应沿用原处理方式。

## 验证与浏览器

执行 `pnpm test` 运行状态与轮询回归测试，覆盖并发请求、错误恢复、重复操作、会话清理、轮询暂停／恢复／退避，以及旧回调不得影响新会话或新弹窗。CI 在 Linux 和 Windows 上执行这些测试。

`pnpm test` 同时检查 CSS 和组件的字号、字重、圆角及颜色，并构建两次确认依赖 chunk 的文件名不随业务代码变化。手动触发 CI 时选择 `typography`，会在 Windows、macOS、Linux 上用相同账号数据检查 1440px 表格布局和 4.5:1 的状态标签对比度，并上传截图。

修改主题或层级后，执行 `pnpm run build`，并检查桌面和移动端的登录、列表、设置、原生表单及弹窗。删除确认、清理预览、焦点返回和窄屏横向溢出是组件迁移时需要关注的交互。

安装测试浏览器后（`pnpm exec playwright install chromium`）运行 `pnpm test:ui`。脚本构建前端和 Go 程序，在临时目录启动带登录保护的隔离实例，验证登录／退出／会话过期、缓存与弹窗清理、表单必填与提交、提交期间禁止关闭、删除取消与失败重试、提示定位和移动端焦点；同时检查分包请求、慢速模块取消、加载失败重试、隐藏／离线期间请求次数、筛选防抖和任务完成后的降频。设置页额外覆盖分类按需加载、草稿保留、前进后退、真实设置保存、保存失败恢复、密钥校验与手机端通知操作。需要本机 Go 环境；如使用已有 Chromium 浏览器，可设置 `SIGNPLEX_TEST_BROWSER` 为浏览器可执行文件路径。

Tailwind CSS 4 的核心浏览器要求为 Chrome 111、Safari 16.4、Firefox 128 或更新版本，应用还需满足 Vite 构建目标与所用 Web API 的要求。参考 [Tailwind 兼容性说明](https://tailwindcss.com/docs/compatibility)。
