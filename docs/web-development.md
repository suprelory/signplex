# Web 前端开发

前端基于 React、TypeScript、Vite、Tailwind CSS 4、shadcn/ui 和 Zustand 5。在 `web` 目录执行 `pnpm install --frozen-lockfile` 安装依赖，`pnpm dev` 启动开发服务（将 `/api` 代理至 `http://127.0.0.1:8080`，需同时运行 Go 服务），`pnpm run build` 执行类型检查并输出到 `web/dist`（由 Go `embed` 打入二进制）。

## 样式入口与层级

`src/main.tsx` 统一引入 `src/app.css`，层级顺序固定为 `theme → base → components → utilities`：

| 文件或层级 | 用途 |
| --- | --- |
| Tailwind `theme` 层 | 默认设计变量、间距与标准断点 |
| `src/theme.css` | 主题变量、工具类映射、字体与附加断点 |
| `src/styles.css`、`tables.css`、`components.css`、`loading.css`、`settings.css`（`components` 层） | 布局、表格与卡片、shadcn 适配、骨架屏与设置页样式 |
| Sonner 样式（`components` 层） | 操作提示定位与堆叠 |
| Tailwind `utilities` 层 | 组件工具类，可覆盖普通组件样式 |

业务样式应归入对应层，避免在入口追加未分层规则。当前有意不启用 Tailwind Preflight；弹窗统一使用 Radix Dialog。源码扫描限定 `src` 与 `index.html`，动态状态须使用完整类名映射，禁止拼接无法静态提取的类名。

## 主题与断点

- **色彩与深色模式**：采用 shadcn/ui neutral（zinc）令牌集，主题变量定义于 `src/theme.css` 的 `:root`（白色画布、浅灰 `--muted`/`--sidebar`、1px `--border`、近黑 `--primary`）。深色变量同时写在 `@media (prefers-color-scheme: dark)` 与 `:root[data-theme='dark']` 两处。`--input` 独立于 `--border`，输入框边界和关闭态开关轨道使用 `--input` 保持 ≥3:1 对比度。浅色 `--muted-foreground` 用 `#66666e` 以在 `--muted` 上保持 4.5:1。新增颜色需同时适配浅/深色并满足 4.5:1 对比度。透明深色站点图标在深色下自动加浅色底板。
- **主题切换**：默认由 CSS 和 `theme-color` 媒体查询跟随系统。首帧前，同源脚本 `public/theme-init.js` 读取 `localStorage['signplex:theme']`，应用已保存的 `data-theme="light|dark"` 并监听属性变化以同步浏览器主题色。`src/lib/theme.ts` 负责手动切换和保存偏好，选择「跟随系统」时移除属性和存储键。视口宽度 ≤800px 时使用顶栏按钮，更宽时使用侧栏选项。
- **核心语义类**：`bg-background`/`text-foreground`、`bg-card`/`bg-popover`、`bg-primary`/`bg-secondary`、`bg-muted`/`text-muted-foreground`、`text-destructive`、`border-border`/`border-input`/`outline-ring`、状态色（`success` / `warning` / `info` / `neutral`，失败使用 `bg-destructive-muted text-destructive`）与侧栏（`bg-sidebar`）。
- **字体与圆角**：`font-sans` 优先使用本地 Noto Sans SC Variable，随后回退到 Geist、苹方、微软雅黑与系统 Noto/思源字体；字号使用 `--text-xs/ui/sm/base/lg/xl/2xl`（12–30px），圆角统一由 `--radius` 推导；动效遵守 `prefers-reduced-motion`。
- **附加断点**：除 Tailwind 标准断点外，提供 `compact`（610px）、`tablet`（800px）、`desktop`（1080px）、`wide`（1500px）。

## 通用组件与 CSP 约束

- **应用图标**：使用 [mark.svg](../web/mark.svg)，另有外部展示用 [512px PNG](assets/signplex-icon.png) 与 [设计预览](assets/icon-preview.png)（源文件 [icon-preview.svg](assets/icon-preview.svg)）。
- **基础组件**：`src/components/ui` 基于 shadcn/ui New York 样式（许可见 `public/shadcn-license.txt`），更新时需审查差异。
  - `Button` 默认 `type="button"`，提交按钮须显式声明 `type="submit"`。
  - `Input` / `Textarea` / `NativeSelect` 保留原生 `FormData` 行为；`Checkbox` 按 `checked === true` 处理。
  - 业务弹窗通过 `ui.tsx` 的 `Modal`（内含 Radix Dialog）渲染，`busy` 期间禁用关闭与遮罩点击；危险操作通过 `ui.confirm` 确认，提示通过 `ui.notify`（Sonner）发出。
- **CSP 与依赖选型约束**：生产环境固定 `default-src 'self'`，禁止内联脚本、内联事件、运行时注入 `<style>` 及外部字体。
  - `web/patches/` 维护了 `sonner` 和 `react-remove-scroll-bar` 的无内联样式补丁；升级这两个依赖时须用 `pnpm test:ui` 验证 CSP 事件。
  - 不引入 CSS-in-JS / antd、recharts / VChart、framer-motion、Google Fonts 或全量中文字体分片；图表与过渡动效用纯 CSS 实现。
- **分包与压缩**：Vite 对 `react`/`react-dom` 启用 `dedupe`；Rolldown 通过 `output.codeSplitting.groups`（带 `$initial`）拆分 `vendor-react` 与 `vendor`，业务改动不影响依赖 chunk 哈希。Go 端按 `Accept-Encoding` 对静态文本与 API JSON 启用 gzip 压缩。

## 共享状态

`src/stores` 使用 Zustand 管理跨组件状态，页面按需通过 selector 或 `useSites()` / `useProxies()` / `useBalances()` / `useControls()` 订阅：

| Store | 职责 |
| --- | --- |
| `session.ts` | 会话检查、登录/退出、活动续期（12h 空闲 / 7d 上限）及多标签页 `BroadcastChannel` 同步 |
| `workspace.ts` | `/overview` 快照、站点/账号/代理/余额、刷新版本与请求取消 |
| `update.ts` | `/system/update` 版本快照、手动检查更新与忽略版本偏好（`localStorage` 跨标签同步） |
| `ui.ts` | 共享弹窗（`WorkspaceDialogs`）、删除确认、按资源键加锁（`ui.act`）、提示与手动签到批次跟踪 |

关键约定：
- 写操作通过 `ui.act(resource, work)` 按资源键互斥（站点与其账号互斥，同站不同账号可并行）；手动签到提交后立即返回，由 `ui.follow` 轮询批次进度（前景 2s / 后台 10s）。
- 登出或 401 时清空工作区与弹窗并作废旧会话请求，避免迟到回调影响新会话。
- 站内链接使用 `RouteLink`，程序跳转使用 [navigate](../web/src/lib/route.ts)。页面切换通过 `pushState` 写入历史，浏览器前进后退通过 `popstate` 同步。新增页面时同步更新 [Go 页面路径](../internal/api/server.go)，确保直接访问和刷新都能加载前端入口。
- 账号状态、执行记录筛选与分页通过 `replaceState` 更新查询参数。每页条数偏好存于 `localStorage`（`signplex:page-size`），凭据与草稿不写入地址或本地存储。

## 轮询与按需加载

定时刷新统一走 `usePolling`（`lib/polling.ts`）：请求必须传递 `AbortSignal`，隐藏/离线/卸载自动取消，失败按 5→10→20→40→60 秒退避。

| 数据 | 可见页刷新间隔 |
| --- | --- |
| 工作区 | 手动签到或有进行中任务 4s，否则 60s |
| 手动签到批次 | 进行中 2s（隐藏 10s），结束后停止 |
| User-Agent、验证平台 | 60s |
| 清理状态 | 执行中 2s（记录页）/ 3s（设置页），空闲 60s |
| 签到记录 / 详情 | 进行中 5s（详情 3s，等待重试 30s），空闲 60s（详情结束后停止） |
| 通知渠道 / 投递历史与详情 | 渠道 30s；投递未完成 5s，空闲 30s（详情结束后停止） |
| 版本更新检查 | 1 小时（依据后端缓存 `next_check_at` 动态调度，关闭自动检查时停止） |

- **按需加载**：路由页面、设置面板与共享弹窗均使用 `lazyView` 缓存模块导入并在导航悬停/聚焦时预加载；超过 200ms 显示骨架与顶部进度条。部署升级导致旧 chunk 失效时，自动以 `cache: 'no-store'` 检测新入口并刷新一次。
- **设置分类**：访问过的设置 Tab 使用 `TabsContent forceMount` 保留草稿，隐藏 Tab 通过 `active` 暂停轮询。

## 验证与浏览器

- `pnpm test`：运行 Vitest 状态/轮询单测、样式 token 检查（`check-style-tokens.mjs`）以及依赖 chunk 稳定性校验（`check-vendor-chunks.mjs`）。
- `pnpm test:ui`：构建前端与 Go 服务并运行 Playwright 端到端回归（需本机 Go 环境与 Chromium，可用 `SIGNPLEX_TEST_BROWSER` 指定浏览器路径），覆盖会话、弹窗、深色对比度、分包、轮询降频与设置页交互。内含 [行列对齐回归](../web/tests/ui-alignment.mjs)，按 12 种视口宽度验证 8 种表格，另测侧栏切换、键盘顺序和同排卡片。
- 浏览器要求遵循 Tailwind CSS 4 基线（Chrome 111+、Safari 16.4+、Firefox 128+）。

## 表格与同排卡片

为同一列的 `TableHead` 和 `TableCell` 指定相同的 `column`。需要区分同类列时给表头添加稳定的 `data-field`。多按钮操作放进 `.row-actions`，常用入口固定在末端。

[tables.css](../web/src/tables.css) 依据 `.table-scroll` 的内容宽度切换布局。站点和执行记录小于 720px、账号总览小于 900px 时使用 `table-list`，每行由对应表格的网格区域排列。代理和通知小于 880px、站内账号小于 900px 时使用 `table-cards`，属性单元格由 `data-label` 提供可见标签。两种布局都保留原生表头与 `scope="col"`。

账号卡片和验证平台使用 `subgrid` 共享同排字段高度。新增公共字段时同步调整跨行数和布局测试。可选信息放在各自的可变区域中。

修改布局后，在 `web/` 执行 `pnpm test:ui`，按以下标准检查[表格与卡片](../web/tests/ui-alignment.mjs)。

- 桌面表格的金额、计数和末列操作对齐右缘，开关居中，状态徽标对齐左缘。同列偏差不超过 1 CSS 像素。
- 窄屏账号总览的余额靠左，与下次执行时间、操作垂直居中。长名称、重试提示或进行中的操作无需横向滚动。[列表回归](../web/tests/ui-lists.mjs) 在 390 × 844 视口检查首屏完整行数和详情浮层边界。
- 同排卡片的公共字段、详情入口和主操作对齐。展开详情或显示诊断信息后，检查相邻卡片的布局和键盘操作顺序。
