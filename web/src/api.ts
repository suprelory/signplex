export interface Account {
  custom_credential_fields?: string[]
  session_status?: string
  last_login_at?: number
  last_login_result?: string
  verified_user_id?: string
  credential_updated_at?: number
  has_refresh_token?: boolean
  needs_credentials?: boolean
  token_expires_at?: number
  last_refresh_at?: number
  refresh_result?: string
  account_id: string
  site_id: string
  proxy_id: string
  name: string
  remote_user_id?: string
  cron_override?: string
  enabled: boolean
  credential_version: number
  next_due_at: number | null
  last_run_at: number | null
}
export interface AccountBalance {
  rate_source?: 'site' | 'anyrouter_default' | 'agentrouter_default' | 'custom'
  balance_at?: number
  stale?: boolean
  credential_version: number
  quota: string | null
  balance_usd: string | null
  reason?: string
}
export const siteKindLabels = {
  'new-api': 'New API',
  sub2api: 'Sub2API',
  anyrouter: 'AnyRouter',
  agentrouter: 'AgentRouter',
  'custom-http': 'Custom',
} as const

export interface Site {
  kind: keyof typeof siteKindLabels
  sub2api?: Sub2APIConfig
  custom_http?: CustomHTTPConfig
  site_id: string
  proxy_id: string
  name: string
  base_url: string
  timezone: string
  default_cron: string
  random_delay_minutes: number
  enabled: boolean
}
export type Scalar = string | number | boolean
export interface ResponseRule { field: string; value?: Scalar }
export interface HTTPRequestConfig {
  method: 'GET' | 'POST'
  path: string
  headers?: Record<string, string>
  query?: Record<string, string>
  body_type?: 'none' | 'json' | 'form'
  json?: Record<string, unknown>
  form?: Record<string, string>
}
export interface AmountFormat { unit: 'raw' | 'usd' | 'quota'; quota_per_usd?: string }
export interface CustomHTTPConfig {
  credential_fields: { name: string; label?: string; required: boolean }[]
  headers?: Record<string, string>
  status?: { request: HTTPRequestConfig; success?: ResponseRule; rule: Sub2APIConfig['status_rule']; date_field?: string; reward_field?: string }
  submit: { request: HTTPRequestConfig; success: ResponseRule; duplicate?: ResponseRule; date_field?: string; reward_field?: string }
  reward: AmountFormat
  balance?: { request: HTTPRequestConfig; success: ResponseRule; field: string } & AmountFormat
  turnstile?: { site_key: string; page_path?: string; token_location: 'query' | 'json' | 'form'; token_field: string; action?: string; cdata?: string }
}
export interface Sub2APIConfig {
	turnstile?: { site_key: string; page_path?: string; token_location: 'json' | 'query'; token_field: string; action?: string; cdata?: string }
  status_path: string
  submit_path: string
  status_rule: { field: string; signed_value: Scalar; unsigned_value: Scalar }
  status_success?: ResponseRule
  submit_success?: ResponseRule
  duplicate_rule?: ResponseRule
  date_field?: string
  reward_field?: string
  status_reward_field?: string
  empty_json?: boolean
}
export interface AccountTest {
  detail?: string
  endpoint?: string
  challenge?: string
  session_valid?: boolean
  has_status_query?: boolean
  verified_user_id?: string
  status: string
  http_status?: number
  field?: string
  value?: Scalar
  day?: string
}
export interface SiteView extends Site {
  accounts: Account[]
  today: Record<string, string>
  today_run_ids?: Record<string, number>
  today_retries?: Record<string, number>
}
export interface DayActivity {
  total: number
  completed: number
  failed?: number
  attention?: number
}
export interface SystemInfo {
  version: string
  raw_version: string
  started_at: number
}
export interface SystemRelease {
  tag_name: string
  name?: string
  body?: string
  published_at?: number
  prerelease: boolean
  html_url: string
}
export interface SystemUpdateStatus {
  current_version: string
  raw_version: string
  started_at: number
  repository_url: string
  auto_check: boolean
  comparison: 'outdated' | 'up_to_date' | 'ahead' | 'unknown'
  has_update: boolean
  last_checked_at: number
  last_attempt_at: number
  next_check_at: number
  error_code?: string
  release: SystemRelease | null
}
export interface Overview {
  system?: SystemInfo
  balances: Record<string, AccountBalance>
  proxies: ProxyConfig[]
  as_of: number
  sites: SiteView[]
  activity: DayActivity[]
}
export interface ProxyConfig {
  notification_channels: number
  proxy_id: string
  name: string
  revision: number
  address: string
  authenticated: boolean
  location: ProxyLocation | null
}
export interface ProxyLocation {
  exit_ip?: string
  country_code?: string
  region?: string
  city?: string
  source?: string
  observed_at?: number
  attempted_at: number
  refresh_at: number
  error_code?: string
}
export interface ProxyTestResult {
  outcome: string
  http_status?: number
  duration_ms: number
}
export interface Attempt {
  execution_no?: number
  trigger_mode?: string
  config_revision?: number
  network_cause?: string
  method: string
  detail?: string
  challenge?: string
  endpoint?: string
  step: string
  credential_version: number
  started_at: number
  finished_at: number | null
  http_status: number | null
  result_code?: string
}
export interface Run {
  reward_source?: 'receipt' | 'status' | 'quota_usd' | 'current_rate_usd' | 'quota' | 'custom_raw' | 'custom_usd' | 'log_usd' | 'sub2api_raw' | 'sub2api_usd'
  receipt_only?: boolean
  submit_attempted?: boolean
  execution_count?: number
  retry_count?: number
  retry_not_before?: number
  site_kind: Site['kind']
  reward_value: string | null
  run_id: number
  site_id: string
  account_id: string
  account_name: string
  target_day: string
  timezone: string
  first_trigger: string
  state: string
  reason?: string
  challenge?: string
  reward_quota: number | null
  next_try_at: number | null
  remote_day?: string
  new_api_day?: {
    waiting?: boolean
    last_signed_at?: number
    first_unsigned_at?: number
    record_only?: boolean
    later_day?: string
  }
  attempts?: Attempt[]
  verification_tasks?: { provider: string; platform_name: string; started_at: number; finished_at?: number; result_code: string; http_status?: number }[]
}
// Manual check-ins run on the server after the request returns. Accounts that
// the batch has not finished yet carry their current run state.
export interface Batch {
  batch_id: string
  running: boolean
  error?: string
  total: number
  completed: number
  newly_signed: number
  new_quota: number
  new_reward_usd: string | null
  accounts: Run[]
}
export interface Session {
  authenticated: boolean
  protected: boolean
  server_time?: number
  expires_at?: number
  absolute_expires_at?: number
  renew_after_seconds?: number
}
export interface Page {
  items: Run[]
  total: number
  has_more: boolean
}

export class APIError extends Error {
  constructor(readonly status: number, text: string) { super(text) }
}

let sessionVersion = 0
export function invalidateSessionRequests() {
  sessionVersion++
}

export async function api<T>(
  path: string,
  method = 'GET',
  body?: unknown,
  signal?: AbortSignal,
): Promise<T> {
  const version = sessionVersion
  const response = await fetch('/api/v1' + path, {
    method,
    signal,
    credentials: 'same-origin',
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const result = response.status === 204 ? undefined : await response.json().catch(() => ({}))
  signal?.throwIfAborted()
  // Even uncancelled writes from an earlier session must not affect a new one.
  if (version !== sessionVersion) throw new DOMException('会话已变化，请重新操作', 'AbortError')
  if (response.status === 204) return undefined as T
  if (!response.ok) {
    // The session store handles its own 401s, including activity renewals.
    if (response.status === 401 && path !== '/session' && path !== '/session/activity') {
      window.dispatchEvent(new Event('signplex:login'))
    }
    throw new APIError(response.status, result?.error || `请求失败（HTTP ${response.status}）`)
  }
  return result as T
}
export const sitePath = (site: Site) => '/sites/' + encodeURIComponent(site.site_id)
export const effectiveProxyID = (site: Site, account: Account) => account.proxy_id || site.proxy_id
export const accountPath = (site: Site, account: Account) =>
  sitePath(site) + '/accounts/' + encodeURIComponent(account.account_id)
export const completed = (state?: string) =>
  ['signed', 'already_signed', 'confirmed'].includes(state ?? '')
export const needsAttention = (state?: string) =>
  state === 'failed' || state === 'needs_action' || state === 'unknown' || state === 'expired'
export const running = (state?: string) =>
  state === 'pending' || state === 'checking' || state === 'submitting' || state === 'verifying'
// Keep the API's verifying state for filtering. Only a scheduled rollover
// check is idle. Claiming it clears next_try_at until the worker finishes.
export const todayState = (site: SiteView, id: string) =>
  site.kind === 'new-api' && site.today[id] === 'verifying' && site.today_retries?.[id] != null
    ? 'waiting_day' : site.today[id]
export const siteRunning = (site: SiteView) => Object.keys(site.today).some(id => running(todayState(site, id)))
export const runState = (run: Run) =>
  run.new_api_day?.waiting && run.state === 'verifying' && run.next_try_at != null ? 'waiting_day' : run.state
export const retrying = (run: Run) => run.site_kind === 'custom-http' && run.state === 'failed' && run.next_try_at != null
export const canRetry = (run: Run, now = Date.now()) => run.site_kind === 'custom-http' && !completed(run.state) && !running(run.state) &&
  new Intl.DateTimeFormat('en-CA', { timeZone: run.timezone, year: 'numeric', month: '2-digit', day: '2-digit' }).format(new Date(now)) === run.target_day
export const networkCauses: Record<string, string> = {
  timeout: '请求超时', dns_error: 'DNS 解析失败', tls_error: 'TLS 握手或证书校验失败',
  connect_error: '无法建立连接', connection_closed: '连接提前关闭', canceled: '请求已取消', proxy_auth: '代理认证失败', network: '网络传输失败',
}
export function eligible(site: SiteView) {
  return site.accounts.filter((a) => site.enabled && a.enabled)
}
export function nextDue(site: SiteView, account: Account) {
  if (!site.enabled || !account.enabled) return null
  return site.today_retries?.[account.account_id] ?? account.next_due_at
}
export function upcoming(sites: SiteView[]) {
  return sites
    .flatMap((site) =>
      site.accounts.flatMap((account) => {
        const at = nextDue(site, account)
        return at == null ? [] : [{ site, account, at }]
      }),
    )
    .sort((a, b) => a.at - b.at)
}

const labels: Record<string, string> = {
  session_scope: '现有会话仅适用于其他接口',
  session_missing: '首次签到后可测试会话',
  session_unavailable_after_login: '暂无可用会话，下次签到时重新登录',
  session_expired: '会话已过期，下次签到时重新登录',
  identity_unverified: '尚未核实远端账号身份',
  password_rejected: '站点拒绝登录，请更新账号密码',
  login_ready: '已准备登录',
  login_receipt: '登录回执确认当日已签',
  checked_in_false: '登录成功，签到标志为 false',
  checked_in_missing: '登录回执缺少签到标志 checked_in',
  checked_in_invalid: '登录回执的 checked_in 类型异常',
  checkin_log: '本人签到日志已确认',
  status_mapping: '响应内容与签到规则不匹配',
  submit_unconfirmed: '提交回执待核对',
  endpoint_missing: '接口路径不存在',
  refresh_invalid: '刷新令牌已失效，请更换凭据',
  session_binding: '会话绑定的 IP 或 User-Agent 不匹配，请重新授权',
  session_revoked: '会话已撤销或远端账号已停用',
  identity_changed: '会话属于其他账号，请更换凭据',
  credential_unreadable: '凭据无法解密',
  session_busy: '账号会话正在使用',
  session_valid: '会话有效',
  unverified: '待验证',
  receipt_only: '该站点仅提供签到回执',
  session_unavailable: '暂时无法保存或读取账号会话',
  session_invalid: '站点返回的 Cookie 超过容量限制',
  protection_invalid: '站点返回的防护 Cookie 超过容量限制',
  accepted: '已收到成功回执',
  refreshed: '刷新成功',
  config_changed: '签到配置已修改，等待重新查询',
  signed: '签到成功',
  already_signed: '已签到',
  confirmed: '已核实',
  pending: '等待执行',
  checking: '查询中',
  submitting: '提交中',
  verifying: '核对中',
  waiting_day: '等待换日核对',
  needs_action: '需处理',
  failed: '失败',
  unknown: '待确认',
  expired: '已过期',
  ready: '连接正常',
  custom_config_valid: '配置检查通过，未配置状态查询，尚未验证远端连接',
  custom_request_invalid: '自定义请求配置或凭据不完整',
  custom_response_conflict: '成功与重复签到条件同时命中，请检查响应规则',
  auth_invalid: '凭据无效',
  proxy_unavailable: '通过代理连接站点失败',
  proxy_auth: '代理认证失败',
  timeout: '连接超时',
  tls_error: 'TLS 握手或证书校验失败',
  geo_unavailable: '定位服务暂不可用',
  invalid_url: '请求地址无效',
  remote_user_id_required: '请在账号设置中填写站点用户 ID',
  remote_user_id_invalid: '请核对站点用户 ID 是否与账号凭据匹配',
  scope_denied: '权限不足',
  quota_rate_unavailable: '美元换算比例不可用',
  feature_disabled: '站点未开启签到',
  interaction_required: '需要交互验证',
  verification_failed: 'Turnstile 验证失败，请查看平台任务详情',
  verification_config_changed: '验证期间配置已变化，请重新签到',
  verification_canceled: '验证已取消，可重新签到',
  verification_interrupted: '验证中断，请手动重试签到',
  turnstile_sitekey_missing: '无法获取站点 Turnstile Site Key',
  turnstile_config_required: '请配置本站签到接口的 Turnstile 参数',
  rate_limit: '站点限流',
  remote_unavailable: '站点暂不可用',
  settings_unavailable: '无法读取全局设置',
  network: '网络连接失败',
  date_mismatch: '站点日期不一致',
  invalid_response: '响应格式异常',
  business_error: '站点返回业务错误',
  redirect: '站点返回重定向',
  forbidden: '站点拒绝访问',
  http_error: '请求失败',
  paused: '已暂停',
  interrupted: '执行中断',
  no_record: '未找到对应日期记录',
  credential_changed: '凭据已更新',
  duplicate: '当日已签到',
  past_day: '目标日期已过',
  response_too_large: '站点响应过大',
}
export const label = (value?: string) => (value ? (labels[value] ?? value) : '—')
export const challengeKinds: Record<string, string> = {
  cloudflare: 'Cloudflare', turnstile: 'Turnstile', acw_sc__v2: 'acw_sc__v2', captcha: 'CAPTCHA',
}
export function resultLabel(code?: string, challenge?: string, siteKind?: Site['kind']) {
  if (code === 'no_record' && siteKind === 'custom-http') return '状态查询显示未签到'
  if (code === 'business_error' && siteKind === 'custom-http') return '签到回执未满足成功条件'
  if (code === 'interaction_required' && challenge === 'turnstile') return '需要交互验证（Turnstile）'
  return code === 'interaction_required' && challenge && challengeKinds[challenge]
    ? label(code) + '（' + challengeKinds[challenge] + ' 验证特征）'
    : label(code)
}
export const message = (error: unknown) => (error instanceof Error ? error.message : '操作失败，请重试')
export function updateErrorMessage(code?: string) {
  switch (code) {
    case 'rate_limit':
      return 'GitHub 接口请求频率受限，请稍后再试'
    case 'timeout':
      return '检查更新超时，请稍后重试'
    case 'payload':
      return '发行版信息格式异常'
    case 'network':
      return '无法连接 GitHub 检查更新，请检查网络或代理设置'
    default:
      return '检查更新失败，请稍后重试'
  }
}
export const number = (value: number) => value.toLocaleString('zh-CN')
export function formatDecimal(amount: string) {
  const match = /^(-?)(\d+)(?:\.(\d+))?$/.exec(amount)
  if (!match) return amount
  const [, sign, whole, fraction = ''] = match
  const meaningful = fraction.replace(/0+$/, '')
  if (meaningful.length <= 2) return (sign ? '-' : '') + whole + (meaningful ? '.' + meaningful : '')

  let scaled = BigInt(whole) * 100n + BigInt(fraction.slice(0, 2).padEnd(2, '0'))
  if (fraction[2] >= '5') scaled++
  const roundedWhole = scaled / 100n
  const roundedFraction = (scaled % 100n).toString().padStart(2, '0').replace(/0+$/, '')
  const negative = sign === '-' && scaled !== 0n
  return (negative ? '-' : '') + roundedWhole + (roundedFraction ? '.' + roundedFraction : '')
}

export function formatUSDExact(amount: string) {
  return amount.startsWith('-') ? '-$' + amount.slice(1) : '$' + amount
}

export function formatUSD(amount: string) {
  const rounded = formatDecimal(amount)
  const negative = rounded.startsWith('-')
  const [whole, fraction = ''] = (negative ? rounded.slice(1) : rounded).split('.')
  const decimals = fraction.padEnd(2, '0')
  return (negative ? '-$' : '$') + BigInt(whole).toLocaleString('en-US') + '.' + decimals
}

type DateDetail = boolean | 'full'
type ClockFormat = { formatter: Intl.DateTimeFormat; suffix: string }
const clockFormats = new Map<string, ClockFormat>()

function clockFormat(zone: string | undefined, withDate: DateDetail): ClockFormat {
  const key = JSON.stringify([zone, withDate])
  const cached = clockFormats.get(key)
  if (cached) return cached
  const options: Intl.DateTimeFormatOptions = {
    timeZone: zone,
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
    ...(withDate ? { month: '2-digit', day: '2-digit' } as const : {}),
    ...(withDate === 'full' ? { year: 'numeric' } as const : {}),
  }
  let format: ClockFormat
  try {
    format = { formatter: new Intl.DateTimeFormat('zh-CN', options), suffix: '' }
  } catch (err) {
    // Browsers and the embedded Go timezone database may support different IANA aliases.
    if (!(err instanceof RangeError)) throw err
    format = { formatter: clockFormat('UTC', withDate).formatter, suffix: ' UTC' }
  }
  clockFormats.set(key, format)
  return format
}

export function clock(at: number, zone?: string, withDate: DateDetail = false) {
  const date = new Date(at * 1000)
  if (Number.isNaN(date.getTime())) return date.toString()
  const { formatter, suffix } = clockFormat(zone, withDate)
  return formatter.format(date) + suffix
}
export function dailyTime(cron: string) {
  const match = /^(\d{1,2})\s+(\d{1,2})\s+\*\s+\*\s+\*$/.exec(cron.trim())
  return match && Number(match[1]) < 60 && Number(match[2]) < 24
    ? match[2].padStart(2, '0') + ':' + match[1].padStart(2, '0')
    : ''
}
export function planLabel(expr: string, delayMinutes = 0) {
  const time = dailyTime(expr)
  const base = time ? '每天 ' + time : expr
  return delayMinutes > 0 ? `${base} · 随机延迟 0–${delayMinutes} 分钟` : base
}
