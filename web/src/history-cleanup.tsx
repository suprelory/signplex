import { Card } from '@/components/ui/card'
import { Skeleton } from '@/components/loading'
import { useEffect, useRef, useState } from 'react'
import { Clock3, Eraser, History, LoaderCircle } from 'lucide-react'
import { api, clock, message } from './api'
import type { SiteView } from './api'
import { Modal, PanelHead, Problem, RouteLink } from './ui'
import { useControls } from '@/stores/ui'
import { useWorkspaceStore } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { SettingsActions, SettingsDetails } from '@/components/settings-form'
import { usePolling } from '@/hooks/use-polling'

interface CleanupScope {
  site_id: string
  account_id: string
  older_than_days?: number
  before_date?: string
}
interface CleanupJob {
  id: string
  trigger: 'manual' | 'automatic'
  state: 'preview' | 'queued' | 'running' | 'succeeded' | 'failed' | 'canceled'
  scope: CleanupScope
  cutoffs: { timezone: string; before_date: string; today: string }[]
  matched: number
  eligible: number
  deleted: number
  deliveries_deleted: number
  skipped: number
  skip_reasons: Record<string, number>
  created_at: number
  started_at: number | null
  finished_at: number | null
  error_code: string
}
interface CleanupSettings {
  enabled: boolean
  retention_days: number
  revision: number
  next_run_at: number | null
  active_job: CleanupJob | null
  last_job: CleanupJob | null
}

const settingsPath = '/settings/history-cleanup'
const cleanupWarning = '含失败、需处理、待确认、过期和待重试记录。签到记录及请求、验证详情将永久删除，无法重试或核对，历史统计会随之变化。'
const pending = (job: CleanupJob | null | undefined) => job?.state === 'queued' || job?.state === 'running'
const states = { preview: '待确认', queued: '等待执行', running: '正在清理', succeeded: '清理完成', failed: '清理失败', canceled: '已停止' }
const reasons: Record<string, string> = { current_day: '当天或未来记录', running: '正在执行', unfinished: '任务尚未结束', notifications: '通知尚未处理完成', changed: '记录已删除或范围已变更' }
const localZone = Intl.DateTimeFormat().resolvedOptions().timeZone
const timeLabel = (value: number | null) => value === null ? '—' : clock(value, localZone, 'full')

function deletedCounts(job: CleanupJob) {
  return job.trigger === 'automatic'
    ? `签到 ${job.deleted} 条 · 投递 ${job.deliveries_deleted ?? 0} 条`
    : `已清理 ${job.deleted} 条`
}

function jobSummary(job: CleanupJob) {
  const skipped = job.skipped ? ` · 跳过 ${job.skipped} 条签到` : ''
  return `${states[job.state]} · ${deletedCounts(job)}${skipped}`
}

function failureMessage(job: CleanupJob) {
  return job.trigger === 'automatic'
    ? '自动清理中断，已完成的批次已保存。请查看服务日志。'
    : '清理未全部完成，已完成的批次已保存。请查看服务日志，处理后可重新预览并清理。'
}

function SkipDetails({ job }: { job: CleanupJob }) {
  return job.skipped > 0 && <p className="hint">跳过 {job.skipped} 条签到 · {Object.entries(job.skip_reasons).filter(([, count]) => count > 0).map(([reason, count]) => `${reasons[reason] ?? reason} ${count} 条`).join(' · ')}</p>
}

function JobResult({ job }: { job: CleanupJob }) {
  const remainingRuns = job.matched - job.deleted - job.skipped
  return <div className="cleanup-result" role="status">
    <strong>{pending(job) && <LoaderCircle className="spin" size={16} />} {states[job.state]} · {job.trigger === 'automatic' ? '自动清理' : '手动清理'}</strong>
    <p>{deletedCounts(job)}{pending(job) && remainingRuns > 0 && ` · 待处理签到 ${remainingRuns} 条`}</p>
    <SkipDetails job={job} />
    {job.finished_at !== null && <p className="hint">结束于 {timeLabel(job.finished_at)}</p>}
    {job.state === 'failed' && <Problem text={failureMessage(job)} />}
    {job.state === 'canceled' && <p className="hint">策略已更改，任务已停止。已完成的批次已保存。</p>}
  </div>
}

function DaysInput({ value, change, disabled }: { value: string; change: (value: string) => void; disabled?: boolean }) {
  return <div className="field">
    <label htmlFor="cleanup-days">清理多少天前的记录</label>
    <Input id="cleanup-days" type="number" min="1" max="36500" step="1" required value={value} disabled={disabled} onChange={e => change(e.target.value)} />
    <div className="head-actions cleanup-presets">
      {[7, 30, 90, 180].map(days => (
        <Button key={days} type="button" variant="outline" size="sm" disabled={disabled}
          className="aria-pressed:border-ring aria-pressed:bg-muted"
          aria-pressed={value === String(days)} onClick={() => change(String(days))}>
          {days} 天
        </Button>
      ))}
    </div>
  </div>
}

export function HistoryCleanupSettings({ active = true }: { active?: boolean }) {
  const revision = useWorkspaceStore(state => state.revision)
  const ui = useControls()
  const [settings, setSettings] = useState<CleanupSettings | null>(null)
  const [draft, setDraft] = useState<{ enabled: boolean; days: string; revision: number } | null>(null)
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  usePolling(async signal => {
    const result = await api<CleanupSettings>(settingsPath, 'GET', undefined, signal)
    if (!signal.aborted) { setSettings(result); setError('') }
    return pending(result.active_job) ? 3000 : 60000
  }, [revision], { enabled: active && !saving, onError: err => setError(message(err)) })
  const enabled = draft?.enabled ?? settings?.enabled ?? false
  const days = draft?.days ?? String(settings?.retention_days ?? 30)
  const dirty = !!draft && (enabled !== settings?.enabled || days !== String(settings?.retention_days))
  function change(update: Partial<{ enabled: boolean; days: string }>) {
    if (settings) setDraft({ enabled, days, revision: draft?.revision ?? settings.revision, ...update })
  }
  return <Card asChild><section className="panel settings-card cleanup-settings">
    <PanelHead title="记录清理" icon={Eraser}>
      <Button variant="ghost" size="sm" asChild><RouteLink href="/runs">批量清理签到记录</RouteLink></Button>
    </PanelHead>
    {!settings && !error ? <Skeleton label="正在读取清理设置…" rows={4} /> : <form className="settings-form" onSubmit={async event => {
      event.preventDefault()
      if (!draft || !dirty || saving) return
      setSaving(true); setError('')
      try {
        const result = await api<CleanupSettings>(settingsPath, 'PUT', { enabled: draft.enabled, retention_days: Number(draft.days), revision: draft.revision })
        setSettings(result); setDraft(null); ui.notify('清理设置已保存')
      } catch (err) { setError(message(err)) }
      finally { setSaving(false) }
    }}>
      <div className="settings-toggle-row">
        <div><label htmlFor="cleanup-enabled">自动清理</label><p className="hint">每日清理签到记录和通知投递历史。</p></div>
        <Switch id="cleanup-enabled" aria-label="启用自动清理" checked={enabled} disabled={!settings || saving} onCheckedChange={enabled => change({ enabled })} />
      </div>
      <div className="cleanup-policy"><DaysInput value={days} change={days => change({ days })} disabled={!settings || saving} /></div>
      <p className="settings-notice">超期记录将永久删除，包括待重试的签到。待发送、发送中和等待重试的通知会保留。</p>
      {settings && <div className="settings-status-grid">
        <div className="settings-status"><Clock3 /><div><span>下次自动清理</span><strong>{settings.enabled ? settings.active_job?.trigger === 'automatic' ? '本次任务结束后安排' : timeLabel(settings.next_run_at) : '未启用'}</strong></div></div>
        <div className="settings-status"><History /><div><span>最近清理</span><strong>{settings.last_job ? jobSummary(settings.last_job) : '尚无清理记录'}</strong>{settings.last_job?.finished_at != null && <small>{timeLabel(settings.last_job.finished_at)}</small>}</div></div>
      </div>}
      {settings?.active_job && <JobResult job={settings.active_job} />}
      {settings?.last_job?.state === 'failed' && <Problem text="上次清理未全部完成，请展开清理详情查看结果。" />}
      <SettingsDetails title="清理规则与执行详情">
        <p className="hint">签到按站点业务日期计算，保留截止日当天。{cleanupWarning}执行中或通知未完成的签到会跳过。账号配置和余额快照保留。</p>
        <p className="hint">投递历史按结束时间计算，仅清理已发送、失败和已取消的记录。消息正文与发送尝试最多保留 30 天，清理后无法重投。</p>
        {settings?.last_job && <JobResult job={settings.last_job} />}
      </SettingsDetails>
      {error && <Problem text={error} />}
      <SettingsActions dirty={dirty} busy={saving} reset={() => { setDraft(null); setError('') }} label="保存清理设置" />
    </form>}
  </section></Card>
}

export function HistoryCleanup({ sites, siteID, accountID, changed }: { sites: SiteView[]; siteID: string; accountID: string; changed: () => void }) {
  const revision = useWorkspaceStore(state => state.revision)
  const [reload, setReload] = useState(0)
  const [open, setOpen] = useState(false)
  const [job, setJob] = useState<CleanupJob | null>()
  const [error, setError] = useState('')
  const changedRef = useRef(changed)
  changedRef.current = changed
  const previous = useRef<CleanupJob | null>(null)
  usePolling(async signal => {
    const result = await api<CleanupSettings>(settingsPath, 'GET', undefined, signal)
    if (signal.aborted) return false
    const next = result.active_job ?? result.last_job
    const old = previous.current
    previous.current = next; setJob(next); setError('')
    if (old && next && (old.id !== next.id || old.deleted !== next.deleted || old.state !== next.state)) changedRef.current()
    return pending(next) ? 2000 : 60000
  }, [revision, reload], { onError: err => setError(message(err)) })
  return <>
    <div className="cleanup-toolbar" aria-busy={job === undefined && !error}>
      <Button variant="destructive-outline" disabled={pending(job)} onClick={() => setOpen(true)}><Eraser />批量清理</Button>
    </div>
    {job && <details className="cleanup-details"><summary>{jobSummary(job)}</summary><JobResult job={job} /></details>}
    {error && <Problem text={error} />}
    {job?.state === 'failed' && <Problem text={failureMessage(job)} />}
    {open && <CleanupDialog sites={sites} initialSite={siteID} initialAccount={accountID} close={() => setOpen(false)} started={next => { previous.current = next; setJob(next); setOpen(false); setReload(n => n + 1); changedRef.current() }} />}
  </>
}

function CleanupDialog({ sites, initialSite, initialAccount, close, started }: {
  sites: SiteView[]; initialSite: string; initialAccount: string; close: () => void; started: (job: CleanupJob) => void
}) {
  const [site, setSite] = useState(sites.some(s => s.site_id === initialSite) ? initialSite : '')
  const [account, setAccount] = useState(sites.find(s => s.site_id === initialSite)?.accounts.some(a => a.account_id === initialAccount) ? initialAccount : '')
  const [mode, setMode] = useState('days')
  const [days, setDays] = useState('30')
  const [before, setBefore] = useState('')
  const [preview, setPreview] = useState<CleanupJob | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const editedDays = useRef(false)
  useEffect(() => {
    const ctrl = new AbortController()
    api<CleanupSettings>(settingsPath, 'GET', undefined, ctrl.signal)
      .then(result => { if (!ctrl.signal.aborted && !editedDays.current) setDays(String(result.retention_days)) })
      .catch(() => { /* The manual default remains usable if settings cannot be read. */ })
    return () => ctrl.abort()
  }, [])
  const selected = sites.find(s => s.site_id === site)
  const scopeName = selected ? selected.name + (account ? ' / ' + (selected.accounts.find(a => a.account_id === account)?.name ?? account) : ' / 全部账号') : '全部站点 / 全部账号'
  return <Modal title="批量清理签到记录" busy={busy} close={() => { if (!busy) close() }}>
    <form className="form-body" onSubmit={async event => {
      event.preventDefault()
      if (busy) return
      setBusy(true); setError('')
      try {
        if (preview) started(await api<CleanupJob>('/runs/cleanup', 'POST', { preview_id: preview.id }))
        else setPreview(await api<CleanupJob>('/runs/cleanup/preview', 'POST', { site_id: site, account_id: account, ...(mode === 'days' ? { older_than_days: Number(days) } : { before_date: before }) }))
      } catch (err) { setError(message(err)) }
      finally { setBusy(false) }
    }}>
      {!preview ? <>
        <div className="form-grid">
          <label className="field">站点<NativeSelect value={site} disabled={busy} onChange={e => { setSite(e.target.value); setAccount('') }}><option value="">全部站点</option>{sites.map(s => <option key={s.site_id} value={s.site_id}>{s.name}</option>)}</NativeSelect></label>
          <label className="field">账号<NativeSelect value={account} disabled={busy || !selected} onChange={e => setAccount(e.target.value)}><option value="">全部账号</option>{selected?.accounts.map(a => <option key={a.account_id} value={a.account_id}>{a.name}</option>)}</NativeSelect></label>
        </div>
        <label className="field">清理范围<NativeSelect value={mode} disabled={busy} onChange={e => setMode(e.target.value)}><option value="days">清理 N 天前的记录</option><option value="date">清理指定日期之前的记录</option></NativeSelect></label>
        {mode === 'days' ? <DaysInput value={days} change={value => { editedDays.current = true; setDays(value) }} disabled={busy} /> : <label className="field">截止日期<Input type="date" required value={before} disabled={busy} onChange={e => setBefore(e.target.value)} /><small>严格早于此日期，当天和未来记录始终保留。</small></label>}
        <p className="hint">按业务日期清理全部分页。保留账号配置、余额快照和通知投递历史。</p>
      </> : <>
        <p><strong>清理范围：{scopeName}</strong></p>
        <div className="cleanup-cutoffs">{preview.cutoffs.map(c => <p key={c.timezone}>{c.timezone}：清理 {c.before_date} 之前的记录（不含当天）</p>)}</div>
        <p className="cleanup-count">匹配 {preview.matched} 条 · 可清理 <strong>{preview.eligible}</strong> 条</p>
        <SkipDetails job={preview} />
        <p className="hint">{cleanupWarning}</p>
        <p className="hint">预览 15 分钟内有效。执行前重新检查，数量可能减少。关闭页面后清理继续。</p>
      </>}
      {error && <Problem text={error} />}
      <footer className="modal-footer">
        <Button variant="outline" type="button" disabled={busy} onClick={close}>取消</Button>
        {preview && <Button variant="outline" type="button" disabled={busy} onClick={() => { setPreview(null); setError('') }}>重新选择</Button>}
        <Button type="submit" variant={preview ? 'destructive' : 'default'} disabled={busy || !!preview && preview.eligible === 0}>{busy && <LoaderCircle className="spin" />}{busy ? '处理中…' : preview ? '确认清理' : '预览清理范围'}</Button>
      </footer>
    </form>
  </Modal>
}
