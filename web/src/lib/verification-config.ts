import type { ResponseRule } from '../api'

export interface Endpoint {
  method: 'GET' | 'POST'
  path: string
  expected_http?: number
  auth: 'none' | 'bearer' | 'header' | 'json'
  key_field?: string
  query?: Record<string, string>
  headers?: Record<string, string>
  json?: Record<string, unknown>
  success?: ResponseRule
}

export interface Rules {
  create: Endpoint
  poll: Endpoint
  task_id_field: string
  status_field: string
  pending: string
  ready: string
  result_field: string
  user_agent_field?: string
  interval: number
  allow_pending_without_success?: boolean
  error_field?: string
  errors?: Record<string, string>
  balance?: { request: Endpoint; field: string }
  test: { mode: 'none' | 'balance' | 'custom'; request?: Endpoint; verify?: Endpoint }
}

export interface PlatformTemplate {
  name: string
  base_url: string
  config: Rules
}
export interface Platform extends PlatformTemplate {
  provider: string
  revision: number
  enabled: boolean
  has_api_key: boolean
  balance: string | null
  observed_at?: number
  tested_at?: number
  last_result?: string
  last_http?: number
  balance_result?: string
}

export const path = '/verification-platforms'
export const platformPath = (p: Platform) => path + '/' + encodeURIComponent(p.provider)

// Match the JSON request limit in internal/api/server.go, including UTF-8 and
// any credentials or other fields added at save time.
export const platformByteLimit = 32 * 1024
const byteLength = (text: string) => new TextEncoder().encode(text).length

export function checkPlatformSize(data: unknown) {
  if (byteLength(JSON.stringify(data)) > platformByteLimit) {
    throw new Error('平台设置超过 32 KiB，请精简后重试')
  }
}

export function authSettings({ create, poll, balance, test }: Rules) {
  return {
    quota: !!balance, mode: test.mode, verify: !!test.verify,
    auth: {
      create: create.auth, poll: poll.auth, balance: balance?.request.auth ?? 'bearer',
      health: test.request?.auth ?? 'none', verify: test.verify?.auth ?? 'bearer',
    },
  }
}

export function needsKey({ auth, quota, mode, verify }: ReturnType<typeof authSettings>) {
  return auth.create !== 'none' || auth.poll !== 'none' ||
    (quota && auth.balance !== 'none') ||
    (mode === 'custom' && (auth.health !== 'none' || verify))
}

export function missingKey(p: Platform) {
  return !p.has_api_key && needsKey(authSettings(p.config))
}

export const emptyTemplate: PlatformTemplate = {
  name: '', base_url: '',
  config: {
    create: { method: 'GET', path: '', auth: 'bearer', query: { url: '{{page_url}}', sitekey: '{{site_key}}', action: '{{action}}', cdata: '{{cdata}}' } },
    poll: { method: 'GET', path: '', auth: 'bearer', query: { id: '{{task_id}}' } },
    task_id_field: 'taskId', status_field: 'status', pending: 'processing', ready: 'ready', result_field: 'solution.token',
    user_agent_field: 'solution.userAgent', interval: 3, error_field: 'errorCode', test: { mode: 'none' },
  },
}

// Deliberately project only portable fields. Neither a copy nor a file ever
// carries identity, credentials, activation state, revisions or probe data.
export function templateOf(p: PlatformTemplate): PlatformTemplate {
  return { name: p.name, base_url: p.base_url, config: p.config }
}

export function exportPlatform(p: Platform) {
  const link = document.createElement('a')
  const template = templateOf(p)
  const pretty = JSON.stringify(template, null, 2)
  const json = byteLength(pretty) <= platformByteLimit ? pretty : JSON.stringify(template)
  link.href = URL.createObjectURL(new Blob([json], { type: 'application/json' }))
  link.download = p.name.replace(/[\\/:*?"<>|]/g, '_') + '.json'
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
