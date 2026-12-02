# SignPlex 文档

安装、Docker 部署和第一次签到见[项目 README](../README.md)。

| 文档 | 状态与适用版本 | 可查内容 |
| --- | --- | --- |
| [账号、计划与执行记录](usage.md) | 使用指南，v0.3.0 增加删除和历史清理 | New API 凭据、签到时间、回执日期、余额和奖励、删除站点与账号、自动及手动清理记录 |
| [Web 前端开发](web-development.md) | v0.3.1 接入 Tailwind CSS 4、shadcn/ui 和 Zustand | 主题变量、组件、共享状态、分类设置、轮询与按需加载 |
| [Web 页面预览](assets/web-preview/README.md) | v0.3.1 实际界面，使用虚构演示数据 | 桌面端、移动端与常用弹窗 |
| [自定义 HTTP](custom-http.md) | 数据库 v19 引入，v24 增加完整流程重试 | 请求模板、静态凭据、响应匹配、失败重试和管理 API 示例 |
| [Sub2API 二开](sub2api-design.md) | 已实现，数据库 v9 引入 | 站点自有签到接口、账号会话和令牌刷新 |
| [AnyRouter](anyrouter-design.md) | v0.3.2 改用 Access Token，数据库 v23 清理旧配置 | 账号配置、月记录核验、ACW 防护与 USD 奖励 |
| [AgentRouter](agentrouter-design.md) | 已实现，数据库 v11 引入 | 密码登录签到、会话、日志和余额 |
| [代理配置](proxy-management-design.md) | 已实现，出口位置由数据库 v12 引入 | 测试节点、查询出口位置、查看站点和账号引用 |
| [验证平台配置](verification-platforms-design.md) | 已实现，配置和任务记录分别由数据库 v17、v18 引入 | 启用平台、查询额度、查看任务结果 |
| [验证平台 API 参考](verification-platforms-api.md) | 上游协议参考 | 请求、响应、错误码和计费 |
| [初版详细设计](design-v1.md) | 历史设计 | New API 每日任务、调度和初始数据模型。字段变化见[数据库迁移](../internal/store/migrations) |
| [签到结果多渠道通知](notifications.md) · [设计](notifications-design.md) | SignPlex v0.3.0 起可用，数据库 v20 引入 | 五种渠道配置、批次汇总、异常与恢复提醒、投递历史和重试 |
