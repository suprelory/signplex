import { Card } from '@/components/ui/card'
import { Skeleton } from '@/components/loading'
import { useId, useState } from 'react'
import type { FormEvent } from 'react'
import { KeyRound, ShieldCheck } from 'lucide-react'
import { api, clock, label, message } from './api'
import { Problem } from './ui'
import { resourceBusy, useControls, useUIStore } from '@/stores/ui'
import { useWorkspaceStore } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'
import { Badge } from '@/components/ui/badge'
import { SettingsActions, SettingsDetails } from '@/components/settings-form'
import { usePolling } from '@/hooks/use-polling'
import { verificationPlatforms as names, verificationResults } from '@/lib/verification-labels'
import type { VerificationProvider } from '@/lib/verification-labels'

const path = '/verification-platforms'
const limits: Record<string, string> = {
  quota_total: '总额度', quota_used: '已用额度', daily_limit: '日限额', daily_used: '当日用量',
  rpm_limit: '每分钟请求上限', concurrency_limit: '并发上限', in_flight: '当前在途数',
}
interface Platform {
  provider: VerificationProvider
  enabled: boolean
  has_api_key: boolean
  base_url?: string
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
  const id = useId()
  const [enabledDraft, setEnabledDraft] = useState<boolean | null>(null)
  const [addressDraft, setAddressDraft] = useState<string | null>(null)
  const [key, setKey] = useState('')
  const [testing, setTesting] = useState(false)
  const [configuring, setConfiguring] = useState(!p.has_api_key)
  const name = names[p.provider]
  const url = path + '/' + p.provider
  // The self-hosted platform has a saved address and a connection test instead of a balance.
  const selfHosted = p.provider === 'cloudflare-solver'
  const enabled = enabledDraft ?? p.enabled
  const address = addressDraft ?? p.base_url ?? ''
  const addressChanged = selfHosted && address.trim() !== (p.base_url ?? '')
  const dirty = key.trim() !== '' || enabled !== p.enabled || addressChanged
  const busy = resourceBusy(ui.busy, url)
  function discard() {
    setEnabledDraft(null)
    setAddressDraft(null)
    setKey('')
  }
  function save(event: FormEvent) {
    event.preventDefault()
    if (!dirty || testing) return
    ui.act(url, async () => {
      updated(await api<Platform>(url, 'PATCH', {
        enabled: enabled !== p.enabled ? enabled : undefined,
        base_url: addressChanged ? address.trim() : undefined,
        api_key: key.trim() || undefined,
      }))
      discard()
      setConfiguring(false)
      ui.notify(name + ' 设置已保存')
    })
  }
  function clear() {
    const records = selfHosted ? '连接测试记录' : '额度记录'
    ui.confirm({ resource: url, title: '清除验证平台密钥', description: '清除 ' + name + ' 的 API Key 和' + records + '，并停用该平台？' + (selfHosted ? 'API 地址会保留。' : ''), actionLabel: '确认清除密钥', work: async () => {
      updated(await api<Platform>(url + '/credential', 'DELETE'))
      discard()
      setConfiguring(true)
      ui.notify(name + ' 密钥已清除')
    } })
  }
  async function test() {
    setTesting(true)
    try {
      await api<Platform>(url + (selfHosted ? '/test' : '/balance/refresh'), 'POST')
    } catch (err) {
      ui.notify(message(err), true)
    } finally {
      setTesting(false)
      reload()
    }
  }
  const snapshot = p.snapshot
  return (
    <Card asChild><form className="platform-form" onSubmit={save} aria-label={name}>
      <div className="platform-heading">
        <div className="platform-identity">
          <span className="platform-icon" aria-hidden="true">{name[0]}</span>
          <div><h3>{name}</h3>{enabled !== p.enabled && <small>待保存</small>}</div>
        </div>
        <Switch aria-label={'启用 ' + name} checked={enabled} disabled={busy || testing} onCheckedChange={setEnabledDraft} />
      </div>
      <div className="platform-connection">
        <span className="shrink-0">最近测试</span>
        <Badge variant={p.last_result === 'ok' ? 'success' : p.last_result ? 'warning' : 'neutral'}
          className="shrink whitespace-normal text-center text-balance">
          {p.last_result ? verificationResults[p.last_result] ?? label(p.last_result) : '尚未测试'}
        </Badge>
      </div>
      <div className="platform-fields">
        {!selfHosted && <div className="platform-balance">
          <span>{p.provider === 'solverq' ? '剩余积分' : '剩余额度'}</span>
          <strong className="numeric">{snapshot?.balance ?? '尚无读数'}</strong>
          <small>{p.observed_at != null ? '更新于 ' + clock(p.observed_at, undefined, 'full') : '测试连接后获取最新额度'}</small>
        </div>}
        {selfHosted && <div className="field">
          <label htmlFor={id + 'url'}>API 地址</label>
          <Input id={id + 'url'} className="font-mono" type="url" autoComplete="off" autoCapitalize="none" spellCheck={false}
            value={address} disabled={busy} placeholder="http://cloudflare-solver:3000" required={enabled}
            aria-describedby={id + 'url-hint'} onChange={e => setAddressDraft(e.target.value)} />
          <small id={id + 'url-hint'}>由 SignPlex 服务端直接访问，浏览器能打开不代表服务端可以连接。跨主机访问建议使用 HTTPS。</small>
        </div>}
        {p.has_api_key && <div className="platform-credential"><span><KeyRound size={16} />密钥已配置</span><Button variant="link" size="inline" onClick={() => setConfiguring(v => !v)}>{configuring ? '收起' : '更换密钥'}</Button></div>}
        {(configuring || !p.has_api_key) && <div className="field">
          <label htmlFor={id + 'key'}>API Key</label>
          <Input id={id + 'key'} type="password" autoComplete="new-password" spellCheck={false} value={key} disabled={busy}
            placeholder={p.has_api_key ? '已配置，留空保留原密钥' : '填写 ' + name + ' 的 API Key'}
            required={enabled && !p.has_api_key} aria-describedby={selfHosted ? id + 'key-hint' : undefined} onChange={e => setKey(e.target.value)} />
          {selfHosted && <small id={id + 'key-hint'}>填写 Solver 部署时设置的 API_KEY。Solver 未设置 API_KEY 时会接受任意密钥。</small>}
        </div>}
      </div>
      <div className="head-actions">
        <Button type="button" variant="outline" disabled={ui.busy.has(url) || testing || !p.enabled || dirty} onClick={() => void test()}>
          {selfHosted ? (testing ? '正在测试…' : '测试连接') : (testing ? '正在查询…' : '测试并查询额度')}
        </Button>
      </div>
      <div className="platform-footer">
        <SettingsDetails title={selfHosted ? '连接详情' : '额度明细与连接详情'}>
          <dl className="detail-list">
            {p.last_http != null && <div><dt>HTTP 状态</dt><dd>{p.last_http}</dd></div>}
            {p.tested_at != null && <div><dt>测试时间</dt><dd>{clock(p.tested_at, undefined, 'full')}</dd></div>}
            {Object.entries(snapshot?.limits ?? {}).map(([field, value]) => (
              <div key={field}><dt>{limits[field] ?? field}</dt><dd>{value}</dd></div>
            ))}
            {snapshot?.expires_at && <div><dt>有效期至</dt><dd>{clock(Date.parse(snapshot.expires_at) / 1000, undefined, 'full')}</dd></div>}
          </dl>
          {!snapshot && !p.last_result && <p className="hint">{selfHosted ? '暂无连接记录。' : '暂无连接和额度记录。'}</p>}
          {p.has_api_key && <Button type="button" variant="destructive-ghost" size="inline" disabled={busy || testing} onClick={clear}>清除密钥并停用</Button>}
        </SettingsDetails>
        <SettingsActions dirty={dirty} busy={busy || testing} reset={() => { discard(); setConfiguring(!p.has_api_key) }} />
      </div>
    </form></Card>
  )
}

export function VerificationPlatformsPanel({ active = true }: { active?: boolean }) {
  const revision = useWorkspaceStore(state => state.revision)
  const writing = useUIStore(state => Array.from(state.busy.keys()).some(key => key.startsWith(path + '/')))
  const [platforms, setPlatforms] = useState<Platform[] | null>(null)
  const [error, setError] = useState('')
  const [balanceRevision, setBalanceRevision] = useState(0)
  usePolling(async signal => {
    const data = await api<Platform[]>(path, 'GET', undefined, signal)
    if (!signal.aborted) { setPlatforms(data); setError('') }
    return 60000
  }, [revision, balanceRevision], { enabled: active && !writing, onError: err => setError(message(err)) })
  function updated(next: Platform) {
    setPlatforms(current => current && current.map(p => p.provider === next.provider ? next : p))
  }
  return (
    <section className="verification-settings">
      <div className="settings-section-intro"><h2><ShieldCheck size={19} />验证平台</h2><p>自动处理签到过程中支持的 Turnstile 验证。启用多个平台时依次尝试 Cloudflare Solver、PigeonW 和 SolverQ，前一个失败后再使用下一个。</p></div>
      {error && <Problem text={error} />}
      {!platforms && !error && <div className="platform-grid">{Object.values(names).map(name => <div className="panel" key={name}>
        <h3 className="panel-note">{name}</h3><Skeleton label={`正在读取 ${name} 设置…`} rows={4} />
      </div>)}</div>}
      <div className="platform-grid">
        {platforms?.map(p => <PlatformForm key={p.provider} platform={p} updated={updated}
          reload={() => setBalanceRevision(n => n + 1)} />)}
      </div>
      <p className="settings-caption">额度以平台实际计费为准。修改启用状态、API 地址或密钥后，请保存设置。</p>
    </section>
  )
}
