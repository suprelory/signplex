# SignPlex 文档

安装、Docker 部署和快速上手见 [项目 README](../README.md)。

## 使用指南

| 文档 | 说明 |
| --- | --- |
| [账号、计划与执行记录](usage.md) | 签到计划、手动批次、删除与清理、New API 凭据、全局设置与运维说明 |
| [签到结果通知](notifications.md) | Webhook、Telegram、飞书、钉钉、企业微信配置、投递规则与管理 API |
| [代理配置](proxy-management-design.md) | 代理节点管理、连通性测试、出口地理位置与引用明细 |
| [验证平台配置](verification-platforms-design.md) | Cloudflare Solver / PigeonW / SolverQ Turnstile 验证配置、调用顺序与提交边界 |
| [Web 页面预览](assets/web-preview/README.md) | 桌面端、移动端及常用弹窗界面截图 |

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
| [Web 前端开发](web-development.md) | 样式层级、主题变量、通用组件、状态管理、轮询与测试规范 |
| [Web 行列对齐优化方案](web-alignment.md) | 表格、手机布局与并排卡片的实测偏差、对照图和验收标准 |
| [验证平台 API 参考](verification-platforms-api.md) | Cloudflare Solver、PigeonW 与 SolverQ 上游接口、错误码与计费参考 |
| [数据库迁移](../internal/store/migrations) | SQLite 表结构演进记录 |
