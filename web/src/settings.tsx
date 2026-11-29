import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { api, message } from './api'
import type { SiteView } from './api'
import { PageHead, Problem } from './ui'
import type { Controls } from './ui'
import { ProxiesPanel } from './proxies'
import { VerificationPlatformsPanel } from './verification-platforms'
import { NotificationsPanel } from './notifications'
import { HistoryCleanupSettings } from './history-cleanup'

type Settings = { user_agent: string }

export function GlobalSettings({ revision, sites, asOf, refresh, ui }: {
  revision: number; sites: SiteView[]; asOf: number; refresh: () => Promise<void>; ui: Controls
}) {
  const [current, setCurrent] = useState<string | null>(null)
  const [draft, setDraft] = useState<string | null>(null)
  const [error, setError] = useState('')
  const saving = ui.busy === 'settings'
  useEffect(() => {
    if (saving) return
    const ctrl = new AbortController()
    api<Settings>('/settings', 'GET', undefined, ctrl.signal)
      .then((settings) => {
        if (!ctrl.signal.aborted) {
          setCurrent(settings.user_agent)
          setError('')
        }
      })
      .catch((err) => {
        if (!ctrl.signal.aborted) setError(message(err))
      })
    return () => ctrl.abort()
  }, [revision, saving])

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
      <form className="panel form-body" onSubmit={save}>
        <div className="field">
          <label htmlFor="user-agent">User-Agent</label>
          <textarea
            id="user-agent"
            className="mono"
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
          <button className="primary" disabled={!!ui.busy || draft === null || draft === current}>
            {saving ? '保存中…' : '保存设置'}
          </button>
        </div>
      </form>
      <HistoryCleanupSettings revision={revision} ui={ui} />
      <VerificationPlatformsPanel revision={revision} ui={ui} />
      <NotificationsPanel sites={sites} revision={revision} refresh={refresh} ui={ui} />
      <ProxiesPanel sites={sites} asOf={asOf} refresh={refresh} ui={ui} />
    </>
  )
}
