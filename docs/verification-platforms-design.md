# Turnstile 验证平台配置

SignPlex 支持在签到执行器中调用自建的 Cloudflare Solver，以及 PigeonW、SolverQ 两家托管平台，求解应用级 Turnstile token。手动、站点批量与定时签到共用同一流程；连接测试、查看列表、读取余额和「只读核对」不会创建验证任务。平台仅用于 Turnstile，不处理 reCAPTCHA、`cf_clearance` 或 `acw_sc__v2`（AnyRouter 的 ACW 挑战由本地计算，见 [AnyRouter](anyrouter-design.md)）。上游协议见 [验证平台 API 参考](verification-platforms-api.md)。

## 配置与调用顺序

在「全局设置 → 验证平台」分别管理各平台的开关与加密 API Key，新库和升级后新增的平台默认关闭。仅启用一个平台时只调该平台；启用多个时按 **Cloudflare Solver → PigeonW → SolverQ** 顺序回退。每个平台总等待上限 90 秒，单次请求上限 15 秒；Cloudflare Solver 与 PigeonW 每秒轮询，SolverQ 每 3 秒轮询。三个平台都启用且依次失败时，一次验证最多等待约 270 秒。目标站拒绝已取得的 token 时，本次不再重复创建任务。

PigeonW 与 SolverQ 填写 API Key 并启用保存后，可点「测试并查询额度」查看余额或积分。Cloudflare Solver 没有额度接口，填写 API 地址与 API Key 并启用保存后，可点「测试连接」。停用保留配置；更换密钥或 API 地址会清空旧额度快照与测试结果；清除密钥同时停用平台，Cloudflare Solver 的 API 地址会保留。

| 管理 API | 说明 |
| --- | --- |
| `GET /api/v1/verification-platforms` | 按调用顺序返回 `cloudflare-solver`、`pigeonw`、`solverq` 的开关、密钥状态、API 地址、额度快照与最近测试结果 |
| `PATCH /api/v1/verification-platforms/{provider}` | 更新 `enabled`、`api_key`，Cloudflare Solver 另可更新 `base_url`，并递增版本 |
| `DELETE /api/v1/verification-platforms/{provider}/credential` | 清除密钥、额度与测试结果并停用 |
| `POST /api/v1/verification-platforms/{provider}/balance/refresh` | 查询 PigeonW 或 SolverQ 的额度 |
| `POST /api/v1/verification-platforms/cloudflare-solver/test` | 测试 Cloudflare Solver 的服务与密钥，不创建验证任务 |

响应只返回 `has_api_key`，不回显密钥。为 PigeonW 或 SolverQ 提交 `base_url` 返回 400。对 Cloudflare Solver 查询额度、对其他平台调用 `/test` 返回 404。测试或查询额度时平台未启用，或请求期间配置已被修改，返回 409。

## Cloudflare Solver

[Cloudflare Solver](https://github.com/kyuphoenix/cloudflare-solver) 需要自行部署。在 SignPlex 中填写两项配置：

- **API 地址**：SignPlex 服务端访问 Solver 的根地址，例如 `http://cloudflare-solver:3000`。支持 http、https 与反向代理路径前缀（如 `https://example.com/solver`），保存时去掉末尾的 `/`，不能包含账号密码、查询参数或片段。私网地址、localhost 与容器主机名均可使用。启用前必须填写，平台停用时才能清空。
- **API Key**：Solver 部署时设置的 `API_KEY`；配置了逗号分隔的多个轮换密钥时填写其中一个。Solver 未设置 `API_KEY` 时接受任意密钥，连接测试无法发现密钥不一致，部署时应设置强随机值。

「测试连接」先请求公开的 `/health`，此时不携带密钥；再携带密钥查询一个随机的不存在任务号。Solver 回答任务不存在，说明密钥已被接受；返回 401 说明密钥无效；返回 404 多为 API 地址的路径前缀有误。测试不调用 `/turnstile`，不占用求解槽位。

### Docker 网络

API 地址由 SignPlex 服务端访问，浏览器能打开不代表 SignPlex 能连接。SignPlex 运行在容器中时，`localhost` 与 `127.0.0.1` 指向 SignPlex 容器本身。按部署方式选择地址：

- 两个服务在同一个 Compose 项目中时，使用 Solver 的服务名，例如 `http://solver:3000`。
- 分属两个 Compose 项目时，将两个服务接入同一个外部网络，使用 Solver 的容器名，例如 `http://cloudflare-solver:3000`。
- 使用 SignPlex 容器能访问的宿主机地址与 Solver 对外端口。

外部网络示例：先运行 `docker network create signplex-solver`，再在两个项目的 `compose.yml` 中为对应服务加入该网络。

```yaml
services:
  signplex: # Solver 项目中为 solver
    networks: [default, signplex-solver]
networks:
  signplex-solver:
    external: true
```

跨主机访问建议通过 HTTPS 反向代理。SignPlex 不跟随重定向，地址发生跳转时测试结果为「平台返回重定向」。

## 各站点类型的触发方式

| 站点类型 | 验证参数来源与提交方式 |
| --- | --- |
| New API | `/api/status` 返回 `turnstile_check=true` 时取 `turnstile_site_key` 求解，通过查询参数 `turnstile` 提交；未公布开关但遇明确 Turnstile 拒绝时补取 Site Key 重试一次 |
| AnyRouter | 遇明确 Turnstile 拒绝时从 `/api/status` 取 Site Key，携带 `turnstile` 查询参数重试该步骤一次 |
| AgentRouter | 登录被明确 Turnstile 拒绝且未签发 Cookie 时，携带 `turnstile` 查询参数重试登录一次 |
| Sub2API 二开 | 需在站点 `sub2api.turnstile` 中显式配置（见下例），求解后复查状态再提交 |
| Custom | 需在站点模板中显式配置，支持查询参数、JSON 或表单，见 [Custom](custom-http.md#turnstile) |

Sub2API 配置示例（`token_location` 支持 `json` 或 `query`，默认 `json` / `turnstile_token`）：

```json
{
  "turnstile": {
    "site_key": "0x4AAAAAAA...",
    "page_path": "/checkin",
    "token_location": "json",
    "token_field": "turnstile_token",
    "action": "checkin",
    "cdata": ""
  }
}
```

## 提交边界、网络与记录

- **安全边界**：每个账号独立求解，token 仅驻留内存且限单次提交。仅明确的应用层 Turnstile 拒绝才允许清除提交标记并重提；HTML、5xx、超时或 429 不自动重提。进程中断不恢复进行中的验证任务，标记为需手动重试。
- **网络与 UA**：PigeonW 与 SolverQ 请求直连固定 HTTPS 主机，Cloudflare Solver 请求直连保存的 API 地址；均不走账号代理、不发送账号凭据、不跟随重定向。Cloudflare Solver 的密钥只放在 `Authorization` 请求头中。SolverQ 返回有效 `solution.userAgent` 时，仅提交该验证 token 的请求使用该 UA，其余请求沿用全局 UA。
- **历史与部署**：`GET /api/v1/runs/{run}` 的 `verification_tasks` 展示平台调用结果，`provider` 为 `cloudflare-solver`、`pigeonw` 或 `solverq`，不持久化或返回 taskId 与 token。手动签到采用异步批次执行，反向代理保持默认读取超时即可。
- **升级**：数据库版本 25 为平台配置增加 API 地址并加入停用的 Cloudflare Solver，已有平台的开关、密钥、额度快照与验证历史保持不变。
