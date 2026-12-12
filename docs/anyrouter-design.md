# AnyRouter

AnyRouter 使用个人设置中的 **Access Token** 与数字用户 ID，固定通过 `/api/user/checkin` 执行查询与签到，站点类型为 `anyrouter`。

## 账号配置

创建站点选择 AnyRouter，添加账号时填写 Access Token（可带 `Bearer ` 前缀，保存时自动规范化）与正整数用户 ID（对应站点 `New-Api-User` 请求头）。管理 API 示例：

```json
{"name":"主账号","access_token":"个人设置中的令牌","remote_user_id":"71"}
```

「更换凭据」替换同一账号的新令牌，保留已核实用户 ID 与每日去重记录。令牌加密保存，管理接口不回显。

## 固定请求协议

私有请求使用账号生效代理、全局 User-Agent、`Authorization: Bearer …` 与 `New-Api-User`，保留站点部署子路径：

| 用途 | 请求 | 读取字段 |
| --- | --- | --- |
| 核实账号 | `GET /api/user/self` | `data.id`、可选 `data.quota` |
| 查询目标日 | `GET /api/user/checkin?month=YYYY-MM` | `data.stats.checked_in_today`、`data.stats.records` |
| 执行签到 | `POST /api/user/checkin`（空请求体） | `data.checkin_date`、`data.quota_awarded` |
| 公共元数据 | `GET /api/status` | 额度换算比例、Turnstile Site Key（不携带账号凭据） |

- **测试与提交**：测试连接只核实资料与查询状态，不提交签到或刷新余额。仅当月记录确认目标日未签且资料 ID 与绑定一致时才登记提交；提交后读取月记录核对，日期一致的回执与记录共同确认新签，回执丢失时以月记录确认完成。
- **防护与恢复**：客户端本地解析 `acw_sc__v2` 防护挑战（不执行远端 JS），GET 最多重试 2 次，防护 Cookie 仅存内存。POST 遇防护页、超时或 5xx 时保留提交标记，后续仅做只读月记录核对。明确的 Turnstile 拒绝可通过已启用的验证平台重试一次，详见 [验证平台配置](verification-platforms-design.md)。
- **余额与奖励**：奖励优先取月记录中的 `quota_awarded`（缺失时用同版本、同日期回执补录），按 `/api/status` 的 `quota_per_unit` 换算为 USD（缺失比例时默认 `500,000 quota/USD`）并在完成时持久化，仅新签奖励计入批次总额。签到完成后刷新余额快照。

## 数据库升级

从旧版 Cookie 模式的 AnyRouter 升级时，升级前请备份数据目录与主密钥并删除旧 AnyRouter 站点，升级后使用个人设置中的 Access Token 与用户 ID 重新添加。其他站点类型可直接沿用原数据升级。
