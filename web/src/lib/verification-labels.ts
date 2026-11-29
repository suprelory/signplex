export const verificationResults: Record<string, string> = {
  ok: '连接成功', key_invalid: 'API Key 无效或已过期', insufficient_balance: '平台额度不足',
  platform_busy: '平台繁忙', platform_unavailable: '平台维护中或暂不可用', account_disabled: '平台账号已禁用',
  account_expired: '平台账号已过期', forbidden: '平台拒绝访问', rate_limit: '平台限流，请稍后重试',
  business_error: '平台返回业务错误', invalid_response: '平台响应格式异常',
  processing: '验证中', unsolvable: '平台未能完成验证', task_expired: '验证任务已过期',
  invalid_task: '验证参数无效或不受支持', timeout: '验证超时', canceled: '验证已取消',
  interrupted: '服务中断，任务未继续', config_changed: '配置已改变，任务已停止',
}
