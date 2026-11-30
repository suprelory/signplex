# Web 前端优化路线

本文把一次 Web 前端分析整理成实施路线，覆盖页面性能、用户体验和页面美观度三方面，按优先级分成四个阶段。每项都写明问题和证据、改法、参考实现和验收方式，可以直接拆成任务。

## 依据与范围

- 分析日期为 2026-11-30，基于提交 `38171cf`（v0.3.1 发布前）。文中行号以该提交为准，代码变动后需要重新核对。
- SignPlex 的路径相对于仓库根目录。参考实现的路径以项目名开头，对应本机 `/home` 下的目录，例如 `new-api/web/src/main.tsx` 即 `/home/new-api/web/src/main.tsx`。另外两个参考项目是 `axonhub` 和 `oh-my-cpa`。
- 截图来自 `docs/assets/web-preview/`，下文省略这个前缀，写作 `desktop/05-accounts.png`。
- 分析只读了代码和截图，没有构建、安装、测试或启动服务。需要在浏览器里确认的结论列在[待确认事项](#待确认事项)。

## 约束

- CSP：`internal/api/server.go:108` 设置了 `default-src 'self'`，内联脚本、内联事件、运行时注入的 `<style>` 和外部字体都会被拦截。三个参考项目都没有这么严格，oh-my-cpa 的 CSP 只是 Report-Only 且允许 `'unsafe-inline'`，照搬前要逐项核对。React 的 `style={{…}}` 通过 DOM 接口设置样式，不受这条限制。
- 测试：`web/tests/ui-performance.mjs` 有三条断言：启动时不加载 editors、settings、history、proxies、accounts 这几个 chunk（`:17`）；加载中关闭的弹窗之后不会自己弹出（`:21-38`）；chunk 加载失败后可以重试（`:40-46`）。性能相关的改动不能破坏这三条。
- 文档：`docs/web-development.md` 记录了样式层级、共享状态、轮询和按需加载的约定，相关改动完成后同步更新。

## 总览

| 编号 | 改动 | 方面 | 工作量 | 依赖 | 状态 |
| --- | --- | --- | --- | --- | --- |
| P0-1 | 懒加载组件缓存已加载结果，导航悬停时预加载 | 性能 | 小 | 无 | 已实现 |
| P0-2 | Go 端对静态资源和 JSON 启用 gzip | 性能 | 小 | 无 | 已实现 |
| P0-3 | 全局操作锁改为按资源加锁，签到期间加快轮询 | 体验 | 中 | 无 | 已实现 |
| P1-1 | 账号表的名称和地址不再从中间断行 | 美观 | 小 | 无 | 已实现 |
| P1-2 | 翻页和筛选时保留旧数据 | 体验 | 小 | 无 | 已实现 |
| P1-3 | 文字加载提示换成骨架屏，加顶部进度条 | 体验 | 中 | 无 | 已实现 |
| P1-4 | 移动端执行记录、筛选、输入框和小字 | 体验 | 中 | 无 | 已实现 |
| P1-5 | 弹窗底栏、字段顺序、输入法搜索、单页分页器 | 体验 | 小 | 无 | 已实现 |
| P1-6 | 仪表盘"需处理"面板，账号页状态筛选 | 体验 | 中 | 执行记录筛选需改后端 | 已实现 |
| P1-7 | 升级后 chunk 失效时自动刷新一次 | 性能 | 小 | 与 P0-1 同改 `lazy-view.tsx` | 已实现 |
| P1-8 | 启动时并行下载当前页面代码 | 性能 | 小 | P0-1 | 已实现 |
| P2-1 | 统一颜色、字号、字重、圆角刻度 | 美观 | 中 | 无 | 已实现 |
| P2-2 | 中文字重、字距和字体栈 | 美观 | 小 | 无 | 已实现 |
| P2-3 | 删除操作收进"更多"菜单 | 体验 | 小 | 无 | 已实现 |
| P2-4 | 精简账号表 | 美观 | 小 | P2-3 | 已实现 |
| P2-5 | 失败状态单独配色 | 美观 | 小 | 无 | 已实现 |
| P2-6 | 筛选和分页写进 URL，记住每页条数 | 体验 | 小到中 | 无 | 已实现 |
| P2-7 | 计划时间改用相对时间 | 体验 | 小 | 无 | 已实现 |
| P2-8 | 页面、按钮和表格行的 CSS 动效 | 美观 | 小 | 无 | 已实现 |
| P2-9 | 后台轮询不触发刷新动画，缓存时间格式化器 | 性能 | 小 | 无 | 已实现 |
| P3-1 | 手动签到改成异步接口 | 体验 | 大 | P0-3 | 已实现 |
| P3-2 | React 等依赖单独拆包 | 性能 | 小 | 无 | 已实现 |
| P3-3 | 活动图配色和触屏提示 | 美观 | 小 | P2-5 | 已实现 |
| P3-4 | 暗色模式（如有计划） | 美观 | 大 | P2-1 | 已实现 |

## 阶段一：P0

### P0-1 懒加载组件缓存已加载结果，导航悬停时预加载

问题：`web/src/components/lazy-view.tsx:32` 在组件内部用 `useMemo(() => lazy(loader), [attempt])`，每次挂载都会新建一个 `lazy()`。即使 chunk 已经下载过，也要重新走一次异步 `import()`，Suspense 先显示 fallback。路由来自 `useSyncExternalStore`（`web/src/main.tsx:102`），这类更新总是同步渲染，fallback 会立刻提交。React 19 在 fallback 出现后至少等 300ms 才换成内容（react-dom 的 `FALLBACK_THROTTLE_MS = 300`），所以缓存命中时也会看到约 300ms 的"正在加载页面…"。

受影响的有 6 个页面（`web/src/main.tsx:35-40`）、设置页的 4 个面板（`web/src/settings.tsx:16-19`）和 6 个弹窗（`web/src/components/workspace-dialogs.tsx:10-15`）。弹窗会先弹出一个标题为"正在加载…"的弹窗（`:36`），再换成真正的弹窗。两者是不同的 Dialog 实例，`web/src/components/ui/dialog.tsx:62` 的放大动画会播两次。

改法：在 `lazyView` 的模块作用域缓存 import promise 和已加载的组件，加载失败时清空缓存。只把 `lazy()` 移到模块作用域还不够：`lazy` 的状态在 `.then` 回调里异步更新，即使预加载已经完成，第一次渲染仍会挂起一次；失败后重试也要重新创建 `lazy`。所以已加载的组件要直接渲染。示意如下，省略了类型和未改动的部分：

```tsx
export function lazyView<T extends ComponentType<any>>(loader: () => Promise<{ default: T }>) {
  let resolved: T | undefined
  let pending: Promise<{ default: T }> | undefined
  const load = () => (pending ??= loader().then(
    module => { resolved = module.default; return module },
    error => { pending = undefined; throw error },  // 失败不缓存，重试时重新 import
  ))
  function LazyView(props) {
    const [attempt, setAttempt] = useState(0)
    // 已加载的组件直接渲染；本次挂载期间组件类型不变，加载完成后不会重新挂载
    const Loaded = useMemo(() => resolved ?? lazy(load), [attempt])
    // 其余与现在相同
  }
  LazyView.preload = () => { void load().catch(() => {}) }
  return LazyView
}
```

- 侧栏和移动端导航共用 `web/src/main.tsx:129` 生成的链接。在链接的 `pointerenter` 和 `focus` 事件里调用对应页面的 `preload()`，触屏按下时也会触发 `pointerenter`。只预取代码，不发数据请求。
- 不要在空闲时预取全部页面，这会和 `ui-performance.mjs:17` 的断言抢时序。悬停预取要等指针移到链接上才触发，不影响这条启动断言。
- 可选：想让第一次进入某页也不闪，可以把路由状态改成 `useState` 加 `startTransition`，加载期间继续显示旧页面。

参考：

- `oh-my-cpa/web/src/utils/routeLoader.ts`：共享的 import promise，失败后清空。
- `oh-my-cpa/web/src/routePreload.ts:41-46`、`oh-my-cpa/web/src/components/common/AppLayout.tsx:191-207`：菜单在鼠标经过、聚焦和触摸时预取代码。
- `new-api/web/src/main.tsx:54`、`axonhub/frontend/src/main.tsx:119`：路由设置了 `defaultPreload: 'intent'`。

验收：

- 访问过的页面再次进入时不出现"正在加载页面…"；第二次打开同一个弹窗时不出现"正在加载…"。
- 网络正常时，先悬停导航链接再点击，首次进入页面也不出现加载提示。
- `web/tests/ui-performance.mjs` 的三条断言仍然通过。

### P0-2 Go 端对静态资源和 JSON 启用 gzip

问题：`internal/api/server.go:106-116` 用 `http.FileServerFS` 直接发送嵌入的 `web/dist`，`/api/v1` 的 JSON 也不压缩。`web/tests/ui-performance.mjs:19` 统计的是 gzip 之后的首屏 JS 体积，直连时实际传输的却是未压缩的文件，按常见压缩率是统计值的 3 倍以上（经验值，未实测）。

改法：

- 静态资源：每个文件第一次被请求时 gzip 一次，用 `sync.Map` 加 `sync.Once` 缓存压缩结果。保留现有的 `immutable` 缓存头，加上 `Vary: Accept-Encoding`，跳过 `.woff2` 和图片。
- JSON：用 `sync.Pool` 复用 `gzip.Writer`，只压缩 `application/json`，跳过 HEAD、Range 请求和 204/304 响应。`/overview` 每 60 秒轮询一次，每次轮询都能省流量。
- 只用 Go 标准库，不改前端构建。

参考：

- `new-api/middleware/frontend_static.go:34-108`：静态文件只压缩一次并缓存。
- `oh-my-cpa/internal/api/compression.go`：`:82-120` 是 JSON 压缩中间件；同一文件中的静态资源压缩缓存设了 8 MiB 上限。
- `oh-my-cpa/docs/performance.md:44-51`：这项改动的说明。

验收：

- 请求带 `Accept-Encoding: gzip` 时，`/assets/` 下的 JS、CSS 和 `/api/v1` 的 JSON 返回 `Content-Encoding: gzip` 和 `Vary: Accept-Encoding`。
- 不支持 gzip 的请求、HEAD、Range 和 204/304 的行为不变；`/assets/` 仍返回 `immutable`；`.woff2` 和图片不压缩。
- Go 测试覆盖以上情况，并确认同一文件只压缩一次。

### P0-3 全局操作锁改为按资源加锁，签到期间加快轮询

问题：`web/src/stores/ui.ts:63-75` 的 `act()` 同一时间只允许一个操作。`busy` 只存一个操作键，要等操作完成、`/overview` 刷新结束才清空。下面 15 处按钮的禁用条件都包含 `!!ui.busy`，只要有操作在进行就全部禁用：

- `web/src/sites.tsx` 第 136、144、170、174、202、212、237 行
- `web/src/accounts.tsx` 第 84、95、104 行
- `web/src/settings.tsx` 第 93、98 行
- `web/src/proxies.tsx:102`、`web/src/history-cleanup.tsx:127`、`web/src/verification-platforms.tsx:46`

手动签到接口是同步的：`internal/api/server.go:527` 调用 `Execute`，`internal/checkin/runs.go:455` 要等全部账号跑完才返回，单个 Turnstile 任务最长 90 秒（`internal/verification/tasks.go:16`）。一个站点在签到时，全站的签到、测试、暂停、删除和保存设置按钮都不能用，可能持续几分钟，期间账号状态最多 60 秒才刷新一次。

改法：

- `busy` 改成正在进行的操作键的集合。现有的键已经能区分资源，例如签到用站点或账号路径加 `/runs`（`web/src/sites.tsx:140`、`web/src/accounts.tsx:49`），保存设置用 `settings`。按钮只检查和自己相关的键：账号按钮看本账号和所属站点的操作，站点按钮看本站点及其下账号的操作。
- 保留同步读取 store 的检查，同一资源的两次点击仍只执行一次（`web/src/stores/ui.ts:64-65`）。
- 有签到在跑时，`/overview` 的轮询间隔从 60 秒改成 3 到 5 秒，账号状态会实时变化。判断条件是 `busy` 里有 `/runs` 键，或者有账号处于 `web/src/history.tsx:26` 列出的进行中状态。`web/src/accounts.tsx:49` 已经能识别 `checking` 和 `submitting`。
- 哪些操作仍需互斥要逐个确认，例如签到期间修改代理或验证平台设置，见[待确认事项](#待确认事项)。

参考：

- `new-api/web/src/features/keys/components/data-table-row-actions.tsx:94`：每行有自己的 loading 状态。
- `new-api/web/src/features/system-info/hooks/use-node-sync.ts:27-28,47-55`：同步时 3 秒轮询一次，平时 30 秒。

验收：

- 一个站点签到期间，其他站点和账号的按钮可用；同一账号或站点的按钮仍禁用，重复点击只执行一次。
- 签到期间账号状态在 5 秒内更新；没有签到时轮询间隔恢复 60 秒。

## 阶段二：P1

### P1-1 账号表的名称和地址不再从中间断行

问题：

- 账号名被折成两行，例如"备用账/号""个人工/作区"（`desktop/05-accounts.png`）。中文本来就能在任意两个字之间换行。表格放不下各列的完整内容时，自动布局会按比例压缩每一列，名称列（`web/src/accounts.tsx:53`）只剩三个字宽。
- 英文站点名和地址从字母中间断开，例如"AgentRoute/r 实验室""https://api.starl/ight.example"。原因是 `web/src/styles.css:71`（h1、h2、h3、strong）、`:765`（站点地址）和 `:777`（账号表单元格）设置了 `overflow-wrap: anywhere`。它允许在任意字符处断行，并把这些断点计入列的最小宽度。

改法：

- 名称列不换行；名称过长时显示省略号，用提示显示全名。
- 站点地址只显示一行，设一个固定的最大宽度，超出部分显示省略号。
- 表格里的 `anywhere` 改成 `break-word`，单词只在超出单元格时才断开。这样单词的完整宽度会计入列的最小宽度，表格整体变宽，单独改这一条反而会让名称列更窄，所以要和前两条一起改，并配合 P2-4 减少每行内容。
- `styles.css` 和 `settings.css` 里其余 10 处 `anywhere` 逐个检查是否位于表格或弹性布局中。

验收：1440px 宽度下，账号表的中文名、英文站点名和地址都不在字中间断开，表格没有横向滚动条；被省略的名称和地址能通过提示看到全文。

### P1-2 翻页和筛选时保留旧数据

问题：执行记录翻页时，`web/src/history.tsx:65` 发现查询条件变了就不再显示旧数据，表格变成一行"正在读取记录…"（`:147-150`），下面的分页器跟着上移。改筛选时 `filter()`（`:71-76`）还会清空结果，总数变成 0，分页器暂时消失。数据回来后布局才恢复。

改法：已有数据时保留旧行，变暗并禁止点击，显示一个小的加载图标；请求失败时保留旧数据并显示错误。

参考：`new-api/web/src/components/data-table/layout/data-table-page.tsx:422,451-452`，后台请求时给表格加 `opacity-60 pointer-events-none`。

验收：执行记录翻页和改筛选时表格不清空，分页器位置不变。

### P1-3 骨架屏和顶部进度条

问题：加载状态都只有一行文字，例如"正在加载页面…"（`web/src/components/lazy-view.tsx:35`）、"正在读取记录…"（`web/src/history.tsx:148`）和"正在读取工作区…"（`web/src/main.tsx:219-231`），设置、通知和验证平台面板也一样。内容出现时，区域高度从一行文字突然变成整张表格。

改法：

- 换成与最终布局形状一致的骨架。表格按每页条数画骨架行；面板保留标题，只替换内容区域。骨架本身对读屏软件隐藏，另外保留一段 `role="status"` 的文字说明。
- 页面切换时显示一条 2px 的顶部进度条，加载超过 200ms 才出现，后台轮询不触发，动画用 CSS 实现。

参考：

- `oh-my-cpa/web/src/components/common/Placeholder.tsx`：骨架块错开闪烁，遵守"减少动态效果"设置。
- `axonhub/frontend/src/components/ui/table-skeleton.tsx`：按每页条数渲染骨架行。
- `oh-my-cpa/web/src/utils/loadProgress.ts`、`oh-my-cpa/web/src/utils/progressSources.ts`：延迟出现、忽略后台轮询的进度条。

验收：

- 首次加载页面、表格和弹窗时显示骨架，内容出现时布局不跳动。
- 开启"减少动态效果"时骨架不闪烁；进度条只在加载超过 200ms 时出现。

### P1-4 移动端执行记录、筛选、输入框和小字

问题：

- 执行记录表格横向溢出，"详情"按钮在屏幕外，筛选标签被折成"业务日/期"（`mobile/06-history.png`）。账号表在 610px 以下用 CSS 改成了卡片（`web/src/styles.css:1411` 起），执行记录没有。
- 输入框字号是 13px（`web/src/components/ui/input.tsx:10`），iOS Safari 在聚焦小于 16px 的输入框时会自动放大页面。
- 手机上有 9px 和 10px 的字：`web/src/styles.css:1474` 的 `.metric small`，`:1438` 的 `.date`。

改法：

- 执行记录在窄屏改成带标签的行列表，与表格共用同一份列定义。账号表可以一并改成这种做法，也可以保留现有的 CSS 卡片。
- 手机上把筛选收成一个显示已选数量的"筛选"按钮，点开后显示底部面板，用 Radix Dialog 实现。
- 窄屏下 input、select、textarea 设为 16px；中文最小字号 12px。

参考：

- `oh-my-cpa/web/src/components/common/ResponsiveList.tsx`：640px 以上渲染表格，以下渲染带标签的行，规则写在 `oh-my-cpa/DESIGN.md:334`。
- `new-api/web/src/components/data-table/layout/mobile-card-list.tsx`：在列定义里标注 `mobileTitle`、`mobileHidden`。
- `axonhub/frontend/src/features/requests/components/data-table-toolbar.tsx:382-431`：筛选按钮打开底部面板。
- `axonhub/frontend/src/index.css:1123-1130`、`new-api/web/src/styles/index.css:132-138`：窄屏输入框设为 16px。

验收：

- 390px 宽度下执行记录没有横向滚动，"详情"可以直接点击，筛选标签不折行。
- iOS Safari 聚焦输入框时页面不放大；移动端没有小于 12px 的中文。

### P1-5 弹窗底栏、字段顺序、输入法搜索、单页分页器

以下几处互不相关，可以分开做：

- 弹窗底栏不固定。`web/src/components.css:32` 让 `.modal-head` 固定在顶部，`.modal-footer`（`web/src/styles.css:1214-1220`）没有，添加站点弹窗里的"创建站点"按钮在首屏之外（`dialogs/01-site-editor.png`）。给底栏加 `position: sticky; bottom: 0` 和背景色。
- 站点类型决定后面出现哪些字段（`web/src/editors.tsx:197-199`），却排在站点名称后面（`:156-174`）。把类型放到第一位，用分段按钮或带一句说明的选项。
- `ListSearch`（`web/src/ui.tsx:62-74`）每次 onChange 都立即过滤，拼音还没选字就开始匹配，列表会短暂显示没有匹配结果，页码也被重置（`web/src/accounts.tsx:136-139`、`web/src/sites.tsx:43`）。输入框的值照常更新，只在 compositionstart 到 compositionend 之间不触发过滤，参考 `new-api/web/src/components/data-table/hooks/use-debounced-column-filter.ts:43-95`。
- `web/src/pagination.tsx:26` 只在总数为 0 时隐藏分页器，只有 3 个账号的站点详情也显示"第 1/1 页"（`desktop/04-site-detail.png`）。总数不超过最小每页条数（10）时隐藏。

验收：

- 弹窗内容超出一屏时，提交按钮始终可见。
- 站点类型是添加站点表单的第一个字段。
- 用拼音输入法搜索时，选字之前列表不变。
- 总数不超过 10 条时不显示分页器。

### P1-6 仪表盘"需处理"面板，账号页状态筛选

问题：仪表盘的指标卡只有站点数、启用账号数和今日已签数（`web/src/dashboard.tsx:126-148`），账号页只能按名称排序和按文字搜索（`web/src/accounts.tsx:120-130`）。用户打开签到工具，最想知道的是今天有没有失败、哪些需要自己处理。

改法：

- 仪表盘加"需处理"面板，列出今日状态为 failed、needs_action、unknown、expired 的账号，也就是 `web/src/ui.tsx:100` 里标成 warning 的几种。每行直接提供"查看记录""更换凭据""重新签到"。
- 账号页加带数量的状态筛选：全部、待签到、已签到、需处理。
- 执行记录按状态筛选需要后端支持，`/runs` 目前只接受 site_id、account_id 和 day（`internal/api/server.go:550`）。

参考：`new-api/web/src/components/data-table/toolbar/faceted-filter.tsx`，每个选项显示数量。

验收：

- 仪表盘列出今日需要处理的账号，每行可以直接操作；没有这类账号时显示一句说明。
- 账号页的状态筛选显示各状态数量，可以和文字搜索叠加。

### P1-7 升级后 chunk 失效时自动刷新一次

问题：升级二进制后，旧版本带 hash 的 chunk 文件不存在了。已打开的标签页下次进入懒加载的页面或弹窗时 import 失败，`web/src/components/lazy-view.tsx:18-26` 显示错误。这时"重新加载"会再请求同一个已删除的文件，只有"刷新页面"有用。

改法：失败后直接刷新会让 `ui-performance.mjs:40-46` 失败，因为那个测试故意让 chunk 加载失败，并期望看到"重新加载"按钮。改为：

1. 失败时先请求一次 `/`（不使用缓存），比较返回页面里的入口脚本路径和当前页面的是否一致。
2. 不一致说明已经升级，自动刷新，并用 sessionStorage 标记防止反复刷新。
3. 一致就保留现在的重试界面。

参考：`axonhub/frontend/src/main.tsx:32-53`、`new-api/web/src/features/errors/general-error.tsx:48-68`，失败后自动刷新一次，用 sessionStorage 标记防止循环。

验收：

- 升级后，旧标签页进入未加载过的页面时自动刷新并正常显示；同一会话内不会反复刷新。
- `web/tests/ui-performance.mjs:40-46` 的测试里仍然显示"重新加载"按钮。

### P1-8 启动时并行下载当前页面代码

问题：现在的加载顺序是入口 JS、`GET /session`（`web/src/main.tsx:270-271`）、`Workspace` 挂载后的 `GET /overview`（`:116`），拿到数据才渲染页面（`:219-231`），这时才开始下载页面 chunk。

改法：完成 P0-1 后，在 `web/src/main.tsx` 顶层根据 `location.hash` 调用对应页面的 `preload()`，页面 chunk 就能和两个接口并行下载。

可选：new-api 启动时先用 localStorage 里的上次数据渲染（`new-api/web/src/main.tsx:82-99`）。SignPlex 的 `/overview` 包含站点地址和账号名，如果也这样做，需要在退出登录和会话失效时清掉。

验收：直接打开 `#/accounts` 时，网络面板里账号页 chunk 在 `/session` 返回之前就开始下载；打开 `#/sites` 时仍不加载 accounts 等 chunk（`ui-performance.mjs:17`）。

## 阶段三：P2

### P2-1 统一颜色、字号、字重、圆角刻度

问题：`web/src/theme.css` 已经定义了 token，但三份旧样式文件里还有很多零散取值：

| 类别 | `styles.css`、`components.css`、`settings.css` 合计 |
| --- | --- |
| 颜色 | 84 处字面量，81 个不同值 |
| 字重 | 14 种（100 到 690） |
| 字号 | 17 种 px 值（9 到 37px） |
| 圆角 | 11 种（2 到 30px） |

改法：

- 在 `web/src/theme.css` 定好刻度，旧样式只引用 token。字号用 12/13/14/16/20/24/30 这样的刻度，字重用 400/500/600/700，圆角从一个 `--radius` 推导出几档，颜色全部用语义 token。
- 在 CI 里加检查，拦截刻度以外的新取值。

参考：

- `oh-my-cpa/DESIGN.md:354-368`：圆角和字号刻度。
- `oh-my-cpa/scripts/check-style-tokens.mjs`：拦截刻度以外取值的检查脚本。
- `axonhub/frontend/src/index.css:1089-1092`：由一个 `--radius` 推导出 sm、md、lg、xl。

验收：颜色字面量只出现在 `theme.css`；字号、字重、圆角都在刻度内；CI 检查能拦截新增的散值。

### P2-2 中文字重、字距和字体栈

问题：

- Geist 字体只加载了拉丁字符子集（`web/src/styles.css:2-6`），中文回退到系统字体。微软雅黑在 400 以上只有 700，Noto Sans CJK 没有 600，所以 540 到 690 的中文在 Windows 和 Linux 上都显示成 700，macOS 的苹方显示成 600，同一行的英文和数字却按指定的字重显示。结果是中文偏粗，中英文粗细不一致。
- `h1`（`web/src/styles.css:296-301`，-1.35px）和 `h2`（`:75`，-0.45px）设了负字距。负字距适合英文大标题，用在中文上字会挤在一起。
- 字体栈（`web/src/theme.css:2`）缺少 Linux 上常见的中文字体。

改法：字重只用 400、500、600、700 四档，不再用 540、690 这类中间值。改字重时要注意各平台的中文映射：微软雅黑没有 500 和 600，分别显示为 400 和 700；Noto Sans CJK 没有 600，显示为 700；苹方没有 700，显示为 600。中文需要明显加粗时用 600 或 700。负字距只保留给品牌名和数字（例如 `.metric-value`，`:425`），中文标题设为 0。字体栈补上 `'Noto Sans SC', 'Source Han Sans SC', 'Noto Sans CJK SC'`。可以和 P2-1 一起做。

验收：样式中只有 400、500、600、700 四种字重；中文标题字距为 0；在 Windows、macOS、Linux 上截图对比，中文不再普遍偏粗，字符之间不粘连。

### P2-3 删除操作收进"更多"菜单

问题：每个账号行（`web/src/accounts.tsx:102-109`）和每张账号卡片（`web/src/sites.tsx:174`）上都有红色的"删除"按钮，"删除站点"和主按钮并排（`web/src/sites.tsx:202`）。在 `desktop/05-accounts.png` 里，红色按钮是表格中最醒目的元素。

改法：常用操作保留为按钮或图标按钮，删除放到"更多"菜单的最后，用分隔线隔开，仍然需要确认。项目里已经有 Radix 的下拉菜单组件，通知渠道的启停就放在菜单里（`web/src/notifications.tsx:110`）。

参考：`new-api/web/src/features/keys/components/data-table-row-actions.tsx`，启停和编辑是图标按钮，删除在"更多"菜单末尾。

验收：账号行、账号卡片和站点详情页不再有常驻的红色删除按钮；删除仍需确认；菜单支持键盘操作。

### P2-4 精简账号表

问题：几列内容把行撑得很高。余额单元格最多三行，分别是金额、读取时间和换算比例来源（`web/src/accounts.tsx:25-29`）；下次运行时间单元格里还有一个计划按钮（`:73-90`）；操作列有两个按钮（`:91-111`）。

改法：余额列只显示金额，读取时间和比例来源放进提示，触屏上点击查看；计划作为次要文字显示；操作列保留一个主按钮，其余放进 P2-3 的"更多"菜单。

验收：1440px 宽度下账号表每行最多两行文字，原有信息都还能查看。

### P2-5 失败状态单独配色

问题：`StateTag`（`web/src/ui.tsx:97-111`）把 failed、needs_action、unknown、expired 都显示成同一种 warning 颜色，"失败"和"需要处理"看不出区别。

改法：失败用 destructive 颜色。每档状态分别定义文字色和填充色，文字色在小字下的对比度至少 4.5:1，填充色用于活动图的柱子（P3-3）。

参考：`axonhub/frontend/src/index.css:56-69`，每档状态有单独的文字色和填充色。

验收：failed 和 needs_action 的颜色不同；状态标签文字的对比度不低于 4.5:1。

### P2-6 筛选和分页写进 URL，记住每页条数

问题：执行记录的筛选（`web/src/history.tsx:54-56`）和分页（`web/src/pagination.tsx:9-10`，默认每页 10 条）只存在组件状态里，`web/src` 里完全没有用 localStorage。刷新页面，或者去别的页面再回来，筛选条件就没了。

改法：

- 先改路由解析：`web/src/main.tsx:53` 的 `getRoute` 返回整个 hash，`:232-243` 拿整个 hash 做全等比较和正则匹配，带上查询串就匹配不上，要先把路径和查询串分开。
- hash 里带查询串，例如 `#/runs?site=…&day=…&page=2`，用 `history.replaceState` 写入，不产生多余的后退记录。`replaceState` 不会触发 `hashchange`，`web/src/main.tsx:49-52` 的订阅要相应调整。
- 每页条数存进 localStorage。

参考：`new-api/web/src/hooks/use-table-url-state.ts`，筛选变化时回到第 1 页，页码越界时拉回有效页（`:240`），每页条数存在 localStorage。

验收：刷新和前进后退后筛选、页码保留；改筛选不产生新的后退记录；每页条数在新会话里保留；清理记录后页码自动落回有效范围。

### P2-7 计划时间改用相对时间

问题：计划时间按各站点时区显示绝对时间（`web/src/dashboard.tsx:168`、`web/src/accounts.tsx:34-41`）。仪表盘在账号名下方写了时区；账号页只在副标题里说明按各站点时区显示，具体时区写在 `title` 里（`:37`）。用户和站点不在同一时区时，"08:00"很容易看错。

改法：主文字显示"2 小时后""3 分钟前"这样的相对时间，绝对时间和时区放进提示。整张表共用一个每 30 秒更新一次的当前时间，页面隐藏时停止更新。

参考：

- `new-api/web/src/components/activity-time-cell.tsx`、`new-api/web/src/lib/format.ts:200-232`：用 `Intl.RelativeTimeFormat` 显示相对时间。
- `new-api/web/src/features/keys/components/api-keys-table.tsx:221-230`：整张表共用一个定时更新的当前时间。
- `oh-my-cpa/web/src/hooks/useVisibleNow.ts`：只在页面可见时更新。

验收：仪表盘"即将执行"和账号页的时间显示为相对时间，提示里能看到绝对时间和站点时区；页面隐藏时不触发重新渲染。

### P2-8 CSS 动效

问题：页面切换没有过渡；弹窗动画会播两次，这一点由 P0-1 解决。

改法：

- 页面内容 180ms 淡入并上移 3px；按钮按下时 `scale(.98)`；表格各行依次出现，总延迟不超过 250ms。
- 全部写在 `prefers-reduced-motion: no-preference` 里，只用 CSS 的 transition 和 keyframes。现有的 `web/src/styles.css:1600-1606` 只把 animation 时长压到 0.01ms，不处理 transition 和 animation-delay，不能靠它关闭新动效。

参考：`oh-my-cpa/web/src/index.css:1451-1457`（页面淡入，`:1712` 在减少动态效果时关闭）、`oh-my-cpa/web/src/components/common/AppLayout.tsx:316`、`new-api/web/src/styles/index.css:560-633`。

验收：开启"减少动态效果"时新增的动效都不播放；没有引入动画库。

### P2-9 后台轮询不触发刷新动画，缓存时间格式化器

问题：

- 后台轮询也会把 `loading` 设为 true（`web/src/stores/workspace.ts:38`），刷新按钮每 60 秒转一圈并短暂禁用（`web/src/main.tsx:200-203`），整个布局重新渲染两次。
- `clock()`（`web/src/api.ts:359-376`）每次调用 `toLocaleTimeString` 都会新建一个格式化器。账号表每行最多调用 3 次（`web/src/accounts.tsx:27`、`:38`），每页 100 行时一次渲染要创建约 300 个，搜索时每次按键都会重新渲染。

改法：后台刷新用单独的状态，不驱动刷新按钮；按时区和选项缓存 `Intl.DateTimeFormat`，保留不支持的时区回退到 UTC 的处理（`web/src/api.ts:371-374`）。

参考：`oh-my-cpa/web/src/utils/progressSources.ts`（进度条忽略后台轮询）、`oh-my-cpa/web/src/utils/dateTimeFormat.ts`（缓存格式化器）。

验收：后台轮询时刷新按钮不转动、不禁用，手动刷新时照常转动；同一时区和选项只创建一个格式化器。

## 阶段四：P3

### P3-1 手动签到改成异步接口

问题：即使完成 P0-3，同步接口仍要求反向代理把超时调到 300 秒（`docs/verification-platforms-design.md:76`）。签到使用请求的 context（`internal/api/server.go:527`），请求断开后剩余账号不再执行（`internal/checkin/runs.go:494`），已被验证平台接受的任务仍可能计费。

改法：手动签到接口立即返回批次和任务 ID，任务在服务端独立运行；前端沿用 P0-3 的快速轮询，结果弹窗逐条显示进度。完成后更新 `docs/verification-platforms-design.md` 里的超时建议。

验收：手动签到接口立即返回；结果弹窗逐条显示进度；关闭页面或代理超时不影响签到完成。

### P3-2 React 等依赖单独拆包

问题：`web/vite.config.ts` 的 `build.rolldownOptions` 只配置了 `onwarn`，没有 chunk 分组，React 等依赖都在入口 chunk 里，每次发版用户都要重新下载。

改法：把 React、Radix 等依赖拆进单独的 chunk。Vite 8 使用 Rolldown，分组的配置项名称需要查文档确认。自托管升级不频繁，所以优先级低。

参考：`new-api/web/rsbuild.config.ts:29-54`，分出 `vendor-react`、`vendor-ui-primitives` 等组。

验收：只改业务代码的两次构建之间，依赖 chunk 的文件名不变。

### P3-3 活动图配色和触屏提示

问题：活动图（`web/src/dashboard.tsx:50-104`）的数值提示靠原生 `title`（`:77`），柱子不能聚焦，触屏和键盘都看不到。

改法：保留现在的 CSS 实现。柱子颜色改用 token，配合 P2-5 的填充色；只画水平虚线网格；数值提示改成悬停和聚焦时都能显示的 CSS 提示。

参考：`axonhub/frontend/src/features/dashboard/components/daily-requests-stats.tsx:89-104`（只参考样式，不引入 recharts）、`new-api/web/src/features/dashboard/components/ui/stat-card.tsx:91-206`（用 flex 和 SVG 画迷你趋势图，可用于指标卡）。

验收：柱子颜色来自 token；触屏和键盘都能查看每天的数值。

### P3-4 暗色模式（如有计划）

问题：`web/src/theme.css` 有 `.dark` 变量，但界面固定为浅色，`docs/web-development.md` 也这样说明。旧样式里的 81 个不同的硬编码颜色不清理，暗色模式就做不出来。

改法：先完成 P2-1。CSP 禁止内联脚本，不能照搬 `new-api/web/index.html:20-33` 那种在首帧前执行的内联脚本。可选方案：

- 在 `<head>` 里同步加载一个同源的 `/theme-init.js`。
- 只跟随系统的 `prefers-color-scheme`。
- 由 Go 根据 cookie 给 `<html>` 加 class。

验收：首帧没有浅色闪烁；没有放宽 CSP。

## 不建议照搬

- oh-my-cpa 的 antd 和 CSS-in-JS：运行时注入样式，会被 CSP 拦截。
- axonhub 的 Google Fonts：用内联 onload 加载外部字体，内联事件和外部字体都会被拦截。
- oh-my-cpa 的中文字体分片（`oh-my-cpa/scripts/font-shards.mjs`）：全套约 13 MB，系统自带的中文字体就够用。
- 图表库（VChart、recharts）：7 根柱子不值得引入。recharts 的 shadcn 封装会注入 `<style>`（`new-api/web/src/components/ui/chart.tsx:100-111`），`oh-my-cpa/web/src/charts/chartTooltip.ts:20` 拼接带 `style=` 的 HTML，都会被 CSP 拦截。
- framer-motion（现名 motion）：axonhub 用的 `AnimatePresence mode='popLayout'` 依据上游源码会在运行时插入 `<style>`，本机没有可查的 node_modules，未核实；axonhub 的用法也不遵守"减少动态效果"设置。页面动效用 CSS 即可。
- TanStack Router 迁移、cmdk 命令面板、driver.js 新手引导、dnd-kit 列拖拽排序、嵌套筛选器：6 个页面的规模用不上。
- vaul 抽屉组件：没有确认它是否在运行时注入 CSS，底部面板用 Radix Dialog 实现。

## 待确认事项

- 300ms 节流：在本机另一个项目的 react-dom 19.2.1 源码里确认了 `FALLBACK_THROTTLE_MS = 300`。SignPlex 用的是 19.3.1，本机没有这个版本的源码，需要在浏览器 Performance 面板里录制几次页面切换确认。
- 首屏体积现在由 Chromium 回归用例通过 Resource Timing 记录。CI 日志同时输出站点列表首屏 JS 的实际编码字节数和解码字节数，可用于比较后续批次。
- P0-3 的站点、账号和共享配置互斥范围见[共享状态](web-development.md#共享状态)。
- P1-6 已为 `GET /api/v1/runs` 增加可选 `state` 条件。P1-8 在启动时按路由预加载代码，工作区快照继续使用内存缓存。
- P3-1 的批次进度保存在服务端内存中，结束后保留 30 分钟。服务重启后进度接口返回 404，签到结果仍以执行记录为准，进行中的任务由定时扫描继续。
- P3-2 使用 Rolldown 1.3 的 `output.codeSplitting.groups`，旧名 `advancedChunks` 已弃用。分组加 `$initial` 标签，只拆出首屏依赖。
- P3-3 的活动图按已完成、进行中、需处理、失败四色堆叠，`/overview` 的 `activity` 新增 `failed` 和 `attention` 两个字段。
- P3-4 只跟随系统的 `prefers-color-scheme`，没有手动切换入口。
