// Listed in the order a Turnstile challenge tries the enabled platforms.
export const verificationPlatforms = {
  'cloudflare-solver': 'Cloudflare Solver', pigeonw: 'PigeonW', solverq: 'SolverQ',
} as const
export type VerificationProvider = keyof typeof verificationPlatforms
export const platformName = (provider: string) => verificationPlatforms[provider as VerificationProvider] ?? provider

export const verificationResults: Record<string, string> = {
  ok: '连接成功', key_invalid: 'API Key 无效或已过期', insufficient_balance: '平台额度不足',
  daily_limit: '已达到每日额度上限', rpm_limit: '已达到每分钟请求上限', concurrency_limit: '已达到并发任务上限',
  site_failure_limit: '该站点当日验证失败次数过多，北京时间次日 00:00 恢复',
  platform_busy: '平台繁忙', platform_unavailable: '平台维护中或暂不可用', account_disabled: '平台账号已禁用',
  account_expired: '平台账号已过期', forbidden: '平台拒绝访问', rate_limit: '平台限流，请稍后重试',
  business_error: '平台返回业务错误', invalid_response: '平台响应格式异常',
  network: '无法连接平台', redirect: '平台返回重定向', endpoint_not_found: '未找到 Solver 接口，请检查 API 地址',
  invalid_url: 'API 地址无效',
  processing: '验证中', unsolvable: '平台未能完成验证', task_expired: '验证任务不存在或已过期',
  task_not_found: '验证任务不存在或不属于当前平台账号', invalid_task: '验证参数无效或不受支持',
  proxy_required: '暂不支持整页 Cloudflare 验证', clearance_failed: '前置 Cloudflare 验证失败',
  platform_timeout: '平台验证超时', timeout: '本地等待验证超时', canceled: '验证已取消',
  interrupted: '服务中断，任务未继续', config_changed: '配置已改变，任务已停止',
}
