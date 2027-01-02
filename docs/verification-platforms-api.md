# 验证平台 API 参考

数据库版本 28 起，SignPlex 按每个实例保存的[接口规则](verification-platforms-design.md#接口规则)发送请求。平台的地址、鉴权、轮询间隔、配额查询和连接测试均可配置。面板自身的管理接口见[管理 API](verification-platforms-design.md#管理-api)。

## 配置模板

下表列出仓库中的示例配置。导入只会打开新平台表单，保存后仍可单独调整。导出的 JSON 不包含独立保存的 API Key。分享文件前请检查自定义请求头、参数和请求体中是否含有敏感信息。

| 模板 | 配额 | 连接测试 | 上游参考 |
| --- | --- | --- | --- |
| [PigeonW](verification-platforms/pigeonw.json) | 额度 | 复用配额查询 | [接口文档](https://cloudflare.pigeonw.com/docs) |
| [SolverQ](verification-platforms/solverq.json) | 积分 | 复用配额查询 | [使用文档](https://solver.000.moe/#docs) |
| [Cloudflare Solver](verification-platforms/cloudflare-solver.json) | 无配额接口 | 独立测试 | [接口文档（固定版本）](https://github.com/kyuphoenix/cloudflare-solver/blob/1c0a38bb16c567232ec2503d7816c376e0fbd8c7/docs/api.md) |

平台配额与站点账号余额、签到奖励分别记录。配额为 `0` 表示已读到零值，查询失败时保留上次成功读数及时间。未配置查询时显示 `∞`。

## 计费和结果保留

下表依据 2026-12-20 核对的 PigeonW、SolverQ 文档和 2026-12-24 核对的 Cloudflare Solver 版本整理。实际费用和保留时间以上游现行规则为准。

| 平台 | 计费与退费 | 结果保留 |
| --- | --- | --- |
| PigeonW | 进行中的任务预占额度。普通任务成功扣 1 次，组合任务成功扣 2 次。平台判定失败或超时不扣费 | 文档未注明 |
| SolverQ | 成功扣 1 积分。失败、超时或 10 分钟内未领取结果时退还积分 | 5 分钟 |
| Cloudflare Solver | 自建服务无平台扣费 | 10 分钟，按 API Key 隔离 |

本地停止等待时，上游任务可能仍在进行。结算状态请以上游记录为准。

## 平台错误码

每份模板的 `config.errors` 列出了上游错误码与 SignPlex 结果码的对应关系。部分规则同时匹配 HTTP 状态。查看执行记录时，按当时使用的实例配置核对。

| 情况 | 模板中的处理 |
| --- | --- |
| 额度不足 | `ERROR_ZERO_BALANCE` 在 PigeonW 和 SolverQ 模板中都对应 `insufficient_balance`，前者还要求 HTTP 402 |
| 平台繁忙 | `ERROR_NO_SLOT_AVAILABLE` 对应 `platform_busy`。PigeonW 模板要求 HTTP 503，Cloudflare Solver 模板要求 HTTP 200 |
| 平台不可用 | PigeonW 使用 `ERROR_SERVICE_UNAVAILABLE`，SolverQ 使用 `ERROR_SERVICE_UNAVALIABLE`，保留各自拼写 |
| 限流 | PigeonW 区分每日额度、每分钟请求和并发限制。SolverQ 的 `ERROR_TOO_MUCH_REQUESTS` 在 HTTP 200 或 429 下对应 `site_failure_limit` |
| 任务不存在或已过期 | HTTP 200 下的 `ERROR_WRONG_CAPTCHA_ID` 在 PigeonW 模板中对应 `task_not_found`，在 Cloudflare Solver 模板中对应 `task_expired` |

错误描述可能包含请求参数，排查时请避免将上游原始响应写入日志。详见[错误与测试](verification-platforms-design.md#错误与测试)。
