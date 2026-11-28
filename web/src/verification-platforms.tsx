import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { ShieldCheck } from 'lucide-react'
import { api, clock, label, message } from './api'
import { PanelHead, Problem } from './ui'
import type { Controls } from './ui'

const path = '/verification-platforms'
const names = { pigeonw: 'PigeonW', solverq: 'SolverQ' }
const limits: Record<string, string> = {
  quota_total: '总额度', quota_used: '已用额度', daily_limit: '日限额', daily_used: '当日用量',
  rpm_limit: '每分钟请求上限', concurrency_limit: '并发上限', in_flight: '当前在途数',
}
export const verificationResults: Record<string, string> = {
  ok: '连接成功', key_invalid: 'API Key 无效或已过期', insufficient_balance: '平台额度不足',
  platform_busy: '平台繁忙', platform_unavailable: '平台维护中或暂不可用', account_disabled: '平台账号已禁用',
  account_expired: '平台账号已过期', forbidden: '平台拒绝访问', rate_limit: '平台限流，请稍后重试',
  business_error: '平台返回业务错误', invalid_response: '平台响应格式异常',
  processing: '验证中', unsolvable: '平台未能完成验证', task_expired: '验证任务已过期',
  invalid_task: '验证参数无效或不受支持', timeout: '验证超时', canceled: '验证已取消',
  interrupted: '服务中断，任务未继续', config_changed: '配置已改变，任务已停止',
}
interface Platform {
  provider: keyof typeof names
  enabled: boolean
  has_api_key: boolean
  snapshot: { balance: string; limits?: Record<string, string>; expires_at?: string } | null
  observed_at?: number
  tested_at?: number
  last_result?: string
  last_http?: number
}

function PlatformForm({ platform: p, updated, reload, ui }: {
  platform: Platform; updated: (p: Platform) => void; reload: () => void; ui: Controls
}) {
  const [enabledDraft, setEnabledDraft] = useState<boolean | null>(null)
  const [key, setKey] = useState('')
  const [testing, setTesting] = useState(false)
  const name = names[p.provider]
  const url = path + '/' + p.provider
  const enabled = enabledDraft ?? p.enabled
  const dirty = key.trim() !== '' || enabled !== p.enabled
  const busy = !!ui.busy
  function save(event: FormEvent) {
    event.preventDefault()
    if (!dirty) return
    ui.act('verification-save-' + p.provider, async () => {
      updated(await api<Platform>(url, 'PATCH', {
        enabled: enabled !== p.enabled ? enabled : undefined,
        api_key: key.trim() || undefined,
      }))
      setEnabledDraft(null)
      setKey('')
      ui.notify(name + ' 设置已保存')
    })
  }
  function clear() {
    if (!window.confirm('清除 ' + name + ' 的 API Key 和额度记录，并停用该平台？')) return
    ui.act('verification-clear-' + p.provider, async () => {
      updated(await api<Platform>(url + '/credential', 'DELETE'))
      setEnabledDraft(null)
      setKey('')
      ui.notify(name + ' 密钥已清除')
    })
  }
  async function test() {
    setTesting(true)
    try {
      await api<Platform>(url + '/balance/refresh', 'POST')
    } catch (err) {
      ui.notify(message(err), true)
    } finally {
      setTesting(false)
      reload()
    }
  }
  const snapshot = p.snapshot
  return (
    <form className="form-body verification-form" onSubmit={save} aria-label={name}>
      <div className="verification-heading">
        <h3>{name}</h3>
        <label className="check-field">
          <input type="checkbox" aria-label={'启用 ' + name} checked={enabled} disabled={busy}
            onChange={e => setEnabledDraft(e.target.checked)} />启用
        </label>
      </div>
      <label className="field">
        API Key
        <input type="password" autoComplete="new-password" spellCheck={false} value={key} disabled={busy}
          placeholder={p.has_api_key ? '已配置，留空保留原密钥' : '填写 ' + name + ' 的 API Key'}
          required={enabled && !p.has_api_key} onChange={e => setKey(e.target.value)} />
      </label>
      <div className="head-actions">
        <button className="primary compact" disabled={busy || !dirty}>保存</button>
        <button type="button" className="secondary compact" disabled={busy || testing || !p.enabled || dirty} onClick={() => void test()}>
          {testing ? '正在查询…' : '测试连接并查询额度'}
        </button>
        {p.has_api_key && <button type="button" className="quiet" disabled={busy} onClick={clear}>清除密钥</button>}
      </div>
      <dl className="detail-list" aria-live="polite">
        <div><dt>{p.provider === 'solverq' ? '剩余积分' : '剩余额度'}</dt>
          <dd className="numeric">{snapshot?.balance ?? '尚无读数'}</dd></div>
        {p.observed_at != null && <div><dt>额度读取时间</dt><dd>{clock(p.observed_at, undefined, 'full')}</dd></div>}
        {p.last_result && <div><dt>最近测试</dt><dd>{verificationResults[p.last_result] ?? label(p.last_result)}
          {p.last_http ? ' · HTTP ' + p.last_http : ''}
          {p.tested_at != null && <small>{clock(p.tested_at, undefined, 'full')}</small>}</dd></div>}
      </dl>
      {snapshot && (snapshot.limits || snapshot.expires_at) && (
        <details className="checkin-rules"><summary>额度明细</summary>
          <dl className="detail-list">
            {Object.entries(snapshot.limits ?? {}).map(([field, value]) => (
              <div key={field}><dt>{limits[field]}</dt><dd>{value}</dd></div>
            ))}
            {snapshot.expires_at && <div><dt>有效期至</dt><dd>{clock(Date.parse(snapshot.expires_at) / 1000, undefined, 'full')}</dd></div>}
          </dl>
        </details>
      )}
    </form>
  )
}

export function VerificationPlatformsPanel({ revision, ui }: { revision: number; ui: Controls }) {
  const [platforms, setPlatforms] = useState<Platform[] | null>(null)
  const [error, setError] = useState('')
  const [balanceRevision, setBalanceRevision] = useState(0)
  const writing = ui.busy.startsWith('verification-')
  useEffect(() => {
    if (writing) return
    const ctrl = new AbortController()
    api<Platform[]>(path, 'GET', undefined, ctrl.signal)
      .then(data => {
        if (!ctrl.signal.aborted) { setPlatforms(data); setError('') }
      })
      .catch(err => { if (!ctrl.signal.aborted) setError(message(err)) })
    return () => ctrl.abort()
  }, [revision, balanceRevision, writing])
  function updated(next: Platform) {
    setPlatforms(current => current && current.map(p => p.provider === next.provider ? next : p))
  }
  return (
    <section className="panel verification-panel">
      <PanelHead title="验证平台" icon={ShieldCheck} />
      <p className="hint">启用并保存 API Key 后，签到遇到可处理的 Turnstile 时会自动创建验证任务。两家同时启用时先使用 PigeonW，失败后尝试 SolverQ；额度以平台实际计费为准。</p>
      {error && <Problem text={error} />}
      {!platforms && !error && <p className="loading" role="status">正在读取验证平台设置…</p>}
      <div className="verification-grid">
        {platforms?.map(p => <PlatformForm key={p.provider} platform={p} updated={updated}
          reload={() => setBalanceRevision(n => n + 1)} ui={ui} />)}
      </div>
    </section>
  )
}
