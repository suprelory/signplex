import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { Bell, Eraser, Globe2, ShieldCheck } from 'lucide-react'
import { api, message } from './api'
import { PageHead, PanelHead, Problem } from './ui'
import { useControls } from '@/stores/ui'
import { useWorkspaceStore } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Textarea } from '@/components/ui/textarea'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { SettingsActions } from '@/components/settings-form'
import { lazyView } from '@/components/lazy-view'
import { usePolling } from '@/hooks/use-polling'
import { navigate } from '@/lib/route'

const ProxiesPanel = lazyView(() => import('./proxies').then(module => ({ default: module.ProxiesPanel })))
const HistoryCleanupSettings = lazyView(() => import('./history-cleanup').then(module => ({ default: module.HistoryCleanupSettings })))
const VerificationPlatformsPanel = lazyView(() => import('./verification-platforms').then(module => ({ default: module.VerificationPlatformsPanel })))
const NotificationsPanel = lazyView(() => import('./notifications').then(module => ({ default: module.NotificationsPanel })))
const sections = [
  { id: 'network', label: '网络设置', short: '网络', icon: Globe2 },
  { id: 'cleanup', label: '记录清理', short: '清理', icon: Eraser },
  { id: 'verification', label: '验证平台', short: '验证', icon: ShieldCheck },
  { id: 'notifications', label: '消息通知', short: '通知', icon: Bell },
]

export function GlobalSettings({ section = 'network' }: { section?: string }) {
  const selected = sections.some(item => item.id === section) ? section : 'network'
  const [visited, setVisited] = useState(() => new Set([selected]))
  useEffect(() => { setVisited(previous => previous.has(selected) ? previous : new Set([...previous, selected])) }, [selected])
  return <div className="settings-page">
    <PageHead title="全局设置" sub="配置请求网络、自动清理、验证服务与消息通知" />
    <Tabs value={selected} onValueChange={value => navigate('/settings/' + value)}>
      <TabsList className="settings-tabs grid w-full grid-cols-4 border border-solid border-border p-1.5" aria-label="设置分类">
        {sections.map(({ id, label, short, icon: Icon }) => <TabsTrigger key={id} value={id} aria-label={label} className="data-[state=active]:shadow-xs">
          <Icon /><span className="settings-tab-label">{label}</span><span className="settings-tab-short">{short}</span>
        </TabsTrigger>)}
      </TabsList>
      {sections.map(({ id }) => (visited.has(id) || id === selected) && <TabsContent key={id} value={id} forceMount hidden={id !== selected} className="settings-section">
        {id === 'network' && <><RequestSettings active={selected === id} /><ProxiesPanel active={selected === id} /></>}
        {id === 'cleanup' && <HistoryCleanupSettings active={selected === id} />}
        {id === 'verification' && <VerificationPlatformsPanel active={selected === id} />}
        {id === 'notifications' && <NotificationsPanel active={selected === id} />}
      </TabsContent>)}
    </Tabs>
  </div>
}

type Settings = { user_agent: string }

function RequestSettings({ active }: { active: boolean }) {
  const revision = useWorkspaceStore(state => state.revision)
  const ui = useControls()
  const [current, setCurrent] = useState<string | null>(null)
  const [draft, setDraft] = useState<string | null>(null)
  const [error, setError] = useState('')
  const saving = ui.busy.has('settings')
  const loading = current === null && !error
  const dirty = draft !== null && draft !== current
  usePolling(async signal => {
    const settings = await api<Settings>('/settings', 'GET', undefined, signal)
    if (!signal.aborted) { setCurrent(settings.user_agent); setError('') }
    return 60000
  }, [revision], { enabled: active && !saving, onError: err => setError(message(err)) })

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!dirty) return
    void ui.act('settings', async () => {
      const settings = await api<Settings>('/settings', 'PUT', { user_agent: draft })
      setCurrent(settings.user_agent)
      setDraft(null)
      setError('')
      ui.notify('User-Agent 已保存')
    })
  }

  return <Card asChild><section className="panel settings-card">
    <PanelHead title="请求配置" sub="统一配置所有站点与账号的请求标识" icon={Globe2} />
    {loading && <span className="sr-only" role="status">正在读取设置…</span>}
    <form className="settings-form" onSubmit={save} aria-busy={loading}>
      <div className="field">
        <label htmlFor="user-agent">User-Agent</label>
        <Textarea
          id="user-agent"
          className="font-mono"
          aria-describedby="user-agent-hint"
          placeholder={loading ? '正在读取设置…' : undefined}
          rows={3}
          spellCheck={false}
          disabled={current === null || saving}
          value={draft ?? current ?? ''}
          onChange={(event) => setDraft(event.target.value)}
        />
        <div className="settings-field-hint"><small id="user-agent-hint">所有站点和账号共用此值。清空后保存将恢复默认值。</small>
          <Button variant="link" size="inline" disabled={current === null || saving} onClick={() => setDraft('')}>使用默认值</Button>
        </div>
      </div>
      {error && <Problem text={error} />}
      <SettingsActions dirty={dirty} busy={saving} reset={() => setDraft(null)} label="保存设置" />
    </form>
  </section></Card>
}
