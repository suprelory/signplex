# AnyRouter

AnyRouter 使用个人设置中生成的 **Access Token** 和同一账号的数字用户 ID。签到协议采用 New API 的 `/api/user/checkin`，站点类型为 `anyrouter`。

## 账号配置

创建站点时选择 AnyRouter，填写地址、时区和签到计划。添加账号时填写 Access Token 与正整数用户 ID；用户 ID 可从站点请求的 `New-Api-User` 请求头中获取。令牌可带 `Bearer ` 前缀，保存时会规范化。

管理 API 的账号凭据字段为 `access_token`，用户 ID 使用字符串以保留整数精度：

```json
{"name":"主账号","access_token":"个人设置中的令牌","remote_user_id":"71"}
```

「更换凭据」使用同一账号的新令牌，保留已核实的用户 ID 和每日去重记录。令牌按站点、账号和用途加密保存，不通过管理 API 返回。账号卡片展示 `session_status`、`credential_updated_at` 和已核实的用户 ID。

## 固定请求协议

所有私有请求使用账号生效代理、全局 User-Agent、`Authorization: Bearer …` 和 `New-Api-User`，保留站点部署子路径。

| 用途 | 请求 | 读取字段 |
| --- | --- | --- |
| 核实账号 | `GET /api/user/self` | 数字 `data.id`，可选 `data.quota` |
| 查询目标日 | `GET /api/user/checkin?month=YYYY-MM` | `data.stats.checked_in_today` 与 `data.stats.records` |
| 签到 | `POST /api/user/checkin`，空请求体 | `data.checkin_date` 与整数 `data.quota_awarded` |
| 公共元数据 | `GET /api/status` | 额度换算比例、Turnstile Site Key；不携带账号凭据 |

业务响应必须包含布尔值 `success`。月记录通过 `checkin_date` 匹配目标日；当日标记为已签却缺少对应记录时停止提交。重复签到和鉴权错误使用上游稳定的 `message_key` 识别。

测试连接只核实资料、查询签到状态，不提交签到或更新余额缓存。签到流程先查询目标日记录，已签时直接结束。未签时在事务中复核启停、日期、凭据版本和账号租约，再登记提交并发送 POST。资料返回的 ID 必须与配置及已绑定身份一致。

提交后读取月记录核对目标日。有效且日期一致的成功回执与对应记录共同确认新签；回执丢失时由月记录确认完成。错误日期、通用成功消息、余额上涨或 HTTP 200 均不能独立确认新签。

## 防护与恢复

`/api/status` 可能返回 `acw_sc__v2` HTML 防护页。客户端仅解析已知挑战参数，不执行服务端 JavaScript。实际 API GET 遇到此挑战时最多重试两次；挑战重试使用固定 User-Agent 和代理，仅接受 `acw_tc`、`cdn_sec_tc`、`acw_sc__v2` 防护 Cookie。防护 Cookie 仅存于内存，不接收认证会话 Cookie。

POST 收到防护页、超时、断连或服务端错误时保留提交标记，之后只查询月记录，不再次提交。重启和跨月恢复使用任务原始目标日及其月份。明确的应用层 Turnstile 拒绝可通过已启用的验证平台安全重试一次，详见[验证平台设计](verification-platforms-design.md)；只读核对不创建验证任务。

执行记录保存固定接口路径、实际方法、HTTP 状态、结果码和挑战类型，不保存令牌、完整响应或防护 Cookie。

## 余额与奖励

签到奖励读取目标日记录中的整数 `quota_awarded`；记录缺少奖励时，可使用同一凭据版本、日期一致的成功回执补充。原始 quota 单独保存，核实目标日完成后按 `USD = quota_awarded / quota_per_unit` 换算，比例来自公共 `/api/status`。缺失有效比例时使用 500,000 quota/USD，与余额换算一致。换算使用精确十进制运算，保留显式零；没有奖励数据时保持未知。

USD 金额在任务完成时保存为 `quota_usd`，执行记录和通知直接展示美元金额，后续比例变化不会重算已保存的奖励。只有新签奖励计入批次 USD 汇总，已签和无成功回执的确认结果不重复累计。

仅在签到完成后刷新资料余额，复用本次奖励的换算比例；余额使用默认比例时标明来源。账号总览及余额接口读取本地缓存。

## 数据库升级

v0.3.2 将数据库升级到 v23，删除 AnyRouter 的自定义签到配置表及认证模式列，不转换旧 Cookie 凭据或任务，也不保留旧签到路径。

升级前请备份数据目录及主密钥，并在旧版中删除旧 AnyRouter 站点及其账号、签到记录。升级后重新创建 AnyRouter 站点，使用个人设置中的 Access Token 与同一账号的用户 ID 添加账号。其他站点类型可沿用原数据目录和主密钥正常升级。
