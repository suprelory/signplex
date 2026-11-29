import { Card } from '@/components/ui/card'
import { useState } from 'react'
import type { FormEvent } from 'react'
import { api, message } from './api'
import { PageHead, Problem } from './ui'
import { useControls } from '@/stores/ui'
import { useWorkspaceStore } from '@/stores/workspace'
import { ProxiesPanel } from './proxies'
import { VerificationPlatformsPanel } from './verification-platforms'
import { NotificationsPanel } from './notifications'
import { HistoryCleanupSettings } from './history-cleanup'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import { usePolling } from '@/hooks/use-polling'

type Settings = { user_agent: string }

export function GlobalSettings() {
  const revision = useWorkspaceStore(state => state.revision)
  const ui = useControls()
  const [current, setCurrent] = useState<string | null>(null)
  const [draft, setDraft] = useState<string | null>(null)
  const [error, setError] = useState('')
  const saving = ui.busy === 'settings'
  usePolling(async signal => {
    const settings = await api<Settings>('/settings', 'GET', undefined, signal)
    if (!signal.aborted) { setCurrent(settings.user_agent); setError('') }
    return 60000
  }, [revision], { enabled: !saving, onError: err => setError(message(err)) })

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (draft === null || draft === current) return
    ui.act('settings', async () => {
      const settings = await api<Settings>('/settings', 'PUT', { user_agent: draft })
      setCurrent(settings.user_agent)
      setDraft(null)
      setError('')
      ui.notify('User-Agent 已保存')
    })
  }

  return (
    <>
      <PageHead title="全局设置" />
      <Card asChild><form className="panel form-body" onSubmit={save}>
        <div className="field">
          <label htmlFor="user-agent">User-Agent</label>
          <Textarea
            id="user-agent"
            className="font-mono"
            aria-describedby="user-agent-hint"
            rows={3}
            spellCheck={false}
            disabled={current === null || saving}
            value={draft ?? current ?? ''}
            onChange={(event) => setDraft(event.target.value)}
          />
          <small id="user-agent-hint">
            所有站点和账号的请求共用此值。清空后保存可恢复桌面版 Chrome 的默认值。
          </small>
        </div>
        {error && <Problem text={error} />}
        {current === null && !error && <p className="hint" role="status">正在读取设置…</p>}
        <div className="head-actions">
          <Button type="submit" variant="default" disabled={!!ui.busy || draft === null || draft === current}>
            {saving ? '保存中…' : '保存设置'}
          </Button>
        </div>
      </form></Card>
      <HistoryCleanupSettings />
      <VerificationPlatformsPanel />
      <NotificationsPanel />
      <ProxiesPanel />
    </>
  )
}
