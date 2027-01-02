# SignPlex 文档

安装、Docker 部署和快速上手见 [项目 README](../README.md)。

## 使用指南

| 文档 | 说明 |
| --- | --- |
| [账号、计划与执行记录](usage.md) | 签到计划、手动批次、删除与清理、New API 凭据、全局设置与运维说明 |
| [签到结果通知](notifications.md) | Webhook、Telegram、飞书、钉钉、企业微信配置、投递规则与管理 API |
| [代理配置](proxy-management-design.md) | 代理节点管理、连通性测试、出口地理位置与引用明细 |
| [验证平台配置](verification-platforms-design.md) | 自定义平台、接口规则、配额、连接测试与配置导入导出 |

## 站点接入

| 文档 | 说明 |
| --- | --- |
| [Custom](custom-http.md) | 请求模板、静态凭据、响应判定、重试恢复与管理 API 示例 |
| [Sub2API 二开](sub2api-design.md) | 二开签到接口配置、面板会话与令牌自动刷新 |
| [AnyRouter](anyrouter-design.md) | Access Token 配置、月记录核验、ACW 防护与 USD 奖励 |
| [AgentRouter](agentrouter-design.md) | 密码登录签到、会话隔离、日志核对与余额换算 |

## 开发参考

| 文档 | 说明 |
| --- | --- |
| [Web 前端开发](web-development.md) | 主题与组件、状态管理、轮询、[表格与卡片对齐](web-development.md#表格与同排卡片)及测试规范 |
| [验证平台 API 参考](verification-platforms-api.md) | Cloudflare Solver、PigeonW 与 SolverQ 的 [JSON 模板](verification-platforms-api.md#配置模板)、错误码与计费规则 |
| [数据库迁移](../internal/store/migrations) | SQLite 表结构演进记录 |

## 按需优化

- **OPT-13 中文字体**　需要缩小发布包时，比较内置中文字体和系统字体的首屏传输量、前端产物、二进制及镜像大小。用[跨平台字体测试](../web/tests/ui-typography.mjs)检查缺字和金额对齐。
- **OPT-07 SQLite 空间回收**　保留[当前持久性设置](../internal/store/store.go)。写入延迟或空间占用出现瓶颈时，先观察 WAL 大小和空闲页比例，再用数据库副本比较性能、内存和空间，验证断电恢复、任务一致性与备份回退。
- **OPT-15 按职责拆分大文件**　随功能迭代拆分[执行记录](../internal/checkin/runs.go)的历史查询与金额换算，再按资源拆分 [API 处理器](../internal/api/server.go)。将文件移动与行为改动分开，保持接口和[签到事务边界](../internal/checkin/worker.go)不变。
