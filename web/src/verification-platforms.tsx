import { Card } from '@/components/ui/card'
import { useState } from 'react'
import type { FormEvent } from 'react'
import { ShieldCheck } from 'lucide-react'
import { api, clock, label, message } from './api'
import { PanelHead, Problem } from './ui'
import { useControls, useUIStore } from '@/stores/ui'
import { useWorkspaceStore } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Checkbox } from '@/components/ui/checkbox'
import { usePolling } from '@/hooks/use-polling'
import { verificationResults } from '@/lib/verification-labels'

const path = '/verification-platforms'
const names = { pigeonw: 'PigeonW', solverq: 'SolverQ' }
const limits: Record<string, string> = {
  quota_total: '总额度', quota_used: '已用额度', daily_limit: '日限额', daily_used: '当日用量',
  rpm_limit: '每分钟请求上限', concurrency_limit: '并发上限', in_flight: '当前在途数',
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

function PlatformForm({ platform: p, updated, reload }: {
  platform: Platform; updated: (p: Platform) => void; reload: () => void
}) {
  const ui = useControls()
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
    ui.confirm({ title: '清除验证平台密钥', description: '清除 ' + name + ' 的 API Key 和额度记录，并停用该平台？', actionLabel: '确认清除密钥', work: async () => {
      updated(await api<Platform>(url + '/credential', 'DELETE'))
      setEnabledDraft(null)
      setKey('')
      ui.notify(name + ' 密钥已清除')
    } })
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
          <Checkbox aria-label={'启用 ' + name} checked={enabled} disabled={busy}
            onCheckedChange={checked => setEnabledDraft(checked === true)} />启用
        </label>
      </div>
      <label className="field">
        API Key
        <Input type="password" autoComplete="new-password" spellCheck={false} value={key} disabled={busy}
          placeholder={p.has_api_key ? '已配置，留空保留原密钥' : '填写 ' + name + ' 的 API Key'}
          required={enabled && !p.has_api_key} onChange={e => setKey(e.target.value)} />
      </label>
      <div className="head-actions">
        <Button type="submit" variant="default" size="sm" disabled={busy || !dirty}>保存</Button>
        <Button type="button" variant="outline" size="sm" disabled={busy || testing || !p.enabled || dirty} onClick={() => void test()}>
          {testing ? '正在查询…' : '测试连接并查询额度'}
        </Button>
        {p.has_api_key && <Button type="button" variant="ghost" size="inline" disabled={busy} onClick={clear}>清除密钥</Button>}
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

export function VerificationPlatformsPanel() {
  const revision = useWorkspaceStore(state => state.revision)
  const writing = useUIStore(state => state.busy.startsWith('verification-'))
  const [platforms, setPlatforms] = useState<Platform[] | null>(null)
  const [error, setError] = useState('')
  const [balanceRevision, setBalanceRevision] = useState(0)
  usePolling(async signal => {
    const data = await api<Platform[]>(path, 'GET', undefined, signal)
    if (!signal.aborted) { setPlatforms(data); setError('') }
    return 60000
  }, [revision, balanceRevision], { enabled: !writing, onError: err => setError(message(err)) })
  function updated(next: Platform) {
    setPlatforms(current => current && current.map(p => p.provider === next.provider ? next : p))
  }
  return (
    <Card asChild><section className="panel verification-panel">
      <PanelHead title="验证平台" icon={ShieldCheck} />
      <p className="hint">启用并保存 API Key 后，签到遇到可处理的 Turnstile 时会自动创建验证任务。两家同时启用时先使用 PigeonW，失败后尝试 SolverQ；额度以平台实际计费为准。</p>
      {error && <Problem text={error} />}
      {!platforms && !error && <p className="loading" role="status">正在读取验证平台设置…</p>}
      <div className="verification-grid">
        {platforms?.map(p => <PlatformForm key={p.provider} platform={p} updated={updated}
          reload={() => setBalanceRevision(n => n + 1)} />)}
      </div>
    </section></Card>
  )
}
