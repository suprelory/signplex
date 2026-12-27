import { Table, TableHeader, TableRow, TableHead, TableBody, TableCell } from '@/components/ui/table'
import { Card } from '@/components/ui/card'
import { Skeleton } from '@/components/loading'
import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { ArrowLeft, Bell, History, MoreHorizontal, Pencil, Plus, Send, Trash2 } from 'lucide-react'
import { api, APIError, clock, message } from './api'
import type { SiteView } from './api'
import { FormEnd, useSave } from '@/components/form'
import { Pagination, usePagination } from './pagination'
import { Empty, Modal, PanelHead, Problem } from './ui'
import { resourceBusy, useControls } from '@/stores/ui'
import { useProxies, useSites, useWorkspaceStore } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Checkbox } from '@/components/ui/checkbox'
import { Switch } from '@/components/ui/switch'
import { DropdownMenu, DropdownMenuTrigger, DropdownMenuContent, DropdownMenuItem } from '@/components/ui/dropdown-menu'
import { usePolling } from '@/hooks/use-polling'
import { useDebouncedValue } from '@/hooks/use-debounced-value'

const kinds: Record<string, string> = { webhook: '通用 Webhook', telegram: 'Telegram Bot', feishu: '飞书群机器人', dingtalk: '钉钉群机器人', wecom: '企业微信群机器人' }
const events: Record<string, string> = { 'batch.summary': '批次汇总', 'run.alert': '异常提醒', 'run.recovered': '异常恢复', 'channel.test': '测试消息' }
const states: Record<string, string> = { pending: '待发送', sending: '发送中', sent: '已发送', retry_wait: '等待重试', failed: '失败', canceled: '已取消' }
const errors: Record<string, string> = { network: '网络连接失败', timeout: '请求超时', interrupted: '发送被中断', response_unknown: '未取得响应，接收端可能已收到', rate_limited: '平台限流', provider_unavailable: '平台暂时不可用', invalid_credentials: '凭据、签名或权限无效', provider_rejected: '平台拒绝消息，请核对接收端设置', protocol_error: '平台响应格式异常', redirect_refused: '接收端返回重定向，请使用最终地址', configuration_changed: '渠道配置已更改', dependency_failed: '对应异常提醒未送达', proxy_unavailable: '代理不可用' }
const errorText = (code: string) => errors[code] || (code ? '投递未完成，请检查服务日志' : '—')
const delivering = (state: string) => ['pending', 'sending', 'retry_wait'].includes(state)
const removable = (state: string) => ['sent', 'failed', 'canceled'].includes(state)

interface Channel {
  id: string; kind: string; name: string; enabled: boolean; revision: number; proxy_id: string
  site_scope: string; site_ids: string[]; triggers: string[]; events: string[]; hide_account: boolean
  target_summary: string; has_url: boolean; has_bot_token: boolean; has_chat_id: boolean; has_bearer: boolean; has_secret: boolean
  message_thread_id: number; keyword: string; allow_http: boolean; last_success_at: number | null; last_error_code: string
}
interface EventRun { id: number; site: string; account: string; target_day: string; remote_day?: string; timezone: string; state: string }
interface EventMessage {
  type: string; occurred_at: string; counts?: Record<string, number>; new_reward_usd: string | null; run?: EventRun
  sites?: { site: string; target_day: string; timezone: string; counts: Record<string, number> }[]
}
interface Delivery {
  id: string; channel_id: string; channel_name: string; kind: string; batch_id: string | null; run_id: number | null
  state: string; attempts: number; next_attempt_at: number; http_status: number | null; error_code: string
  created_at: number; sent_at: number | null; can_retry: boolean; payload?: EventMessage
  history?: { attempt_no: number; started_at: number; finished_at: number | null; http_status: number | null; error_code: string; provider_message_id?: string }[]
}
interface DeliveryPage { items: Delivery[]; total: number; has_more: boolean }
const removableIDs = (page: DeliveryPage) => page.items.filter(d => removable(d.state)).map(d => d.id)

export function NotificationsPanel({ active = true }: { active?: boolean }) {
  const sites = useSites()
  const revision = useWorkspaceStore(state => state.revision)
  const refresh = useWorkspaceStore(state => state.refresh)
  const ui = useControls()
  const [channels, setChannels] = useState<Channel[]>([])
  const [loaded, setLoaded] = useState(false)
  const [editor, setEditor] = useState<Channel | 'new' | null>(null)
  const [detail, setDetail] = useState('')
  const [showHistory, setShowHistory] = useState(false)
  const [menuID, setMenuID] = useState('')
  useEffect(() => { if (!active) { setEditor(null); setDetail(''); setMenuID('') } }, [active])
  const [channelID, setChannelID] = useState('')
  const [state, setState] = useState('')
  const [batchID, setBatchID] = useState('')
  const [runID, setRunID] = useState('')
  const [result, setResult] = useState<{ query: string; data: DeliveryPage } | null>(null)
  const [selected, setSelected] = useState<string[]>([])
  const [historyVersion, setHistoryVersion] = useState(0)
  const historyRef = useRef<HTMLDivElement>(null)
  const paging = usePagination(result?.data.total)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [channelError, setChannelError] = useState('')
  const [historyError, setHistoryError] = useState('')
  const settledBatch = useDebouncedValue(batchID)
  const settledRun = useDebouncedValue(runID)
  const query = new URLSearchParams({ limit: String(paging.pageSize), offset: String(paging.offset), channel_id: channelID, state, batch_id: settledBatch, ...(settledRun ? { run_id: settledRun } : {}) }).toString()
  const filtering = settledBatch !== batchID || settledRun !== runID
  const page = !filtering && result?.query === query ? result.data : null
  const selectable = page ? removableIDs(page) : []
  const historyBusy = busy || resourceBusy(ui.busy, '/notification-deliveries')
  useEffect(() => { setSelected([]) }, [active, showHistory, query, filtering])
  usePolling(async signal => {
    const next = await api<Channel[]>('/notification-channels', 'GET', undefined, signal)
    if (!signal.aborted) { setChannels(next); setLoaded(true); setChannelError('') }
    return 30000
  }, [revision], { enabled: active && !busy, onError: err => setChannelError(message(err)) })
  usePolling(async signal => {
    const data = await api<DeliveryPage>('/notification-deliveries?' + query, 'GET', undefined, signal)
    if (!signal.aborted) {
      setResult({ query, data })
      setHistoryError('')
      // Polls can move rows off this page or put a failed delivery back in the queue.
      const available = new Set(removableIDs(data))
      setSelected(previous => previous.filter(id => available.has(id)))
    }
    return data.items.some(item => delivering(item.state)) ? 5000 : 30000
  }, [revision, query, historyVersion], { enabled: active && showHistory && !historyBusy && !filtering, onError: err => setHistoryError(message(err)) })
  async function act(work: () => Promise<void>) {
    if (busy) return
    setBusy(true); setError('')
    try { await work(); await refresh() } catch (err) { setError(message(err)) } finally { setBusy(false) }
  }
  function filter(set: (value: string) => void, value: string) { set(value); setResult(null); setHistoryError(''); paging.setPage(1) }
  function reloadHistory() {
    setResult(null)
    setSelected([])
    setHistoryVersion(version => version + 1)
  }
  function removeDeliveries(id?: string) {
    const ids = id ? [id] : selected.filter(id => selectable.includes(id))
    if (historyBusy || !ids.length) return
    const resource = id ? '/notification-deliveries/' + encodeURIComponent(id) : '/notification-deliveries'
    ui.confirm({
      resource,
      title: id ? '删除投递记录' : '批量删除投递记录',
      description: '确认删除' + (id ? '这条' : '选中的 ' + ids.length + ' 条') + '投递记录及其消息正文和发送尝试详情？删除后无法恢复。',
      actionLabel: '确认删除',
      restoreFocus: event => {
        if (!historyRef.current) return
        event.preventDefault()
        historyRef.current.focus()
      },
      work: async () => {
        try {
          if (id) await api(resource, 'DELETE')
          else await api(resource + '/batch-delete', 'POST', { ids })
        } catch (err) {
          if (!id && err instanceof APIError && (err.status === 404 || err.status === 409)) {
            setHistoryVersion(version => version + 1)
            throw new Error('所选记录已发生变化，本次未删除任何记录。请取消后重新选择。')
          }
          throw err
        }
        reloadHistory()
        ui.notify(id ? '投递记录已删除' : '已删除 ' + ids.length + ' 条投递记录')
      },
    })
  }
  return <Card asChild><section className="panel notification-panel">
    <PanelHead title={showHistory ? '通知投递历史' : '通知渠道'} sub={showHistory ? '查询消息投递结果、失败原因与重试进度' : '接收签到汇总、异常提醒与恢复通知'} icon={showHistory ? History : Bell}>
      <div className="head-actions">
        <Button variant="outline" size="sm" onClick={() => setShowHistory(v => !v)}>{showHistory ? <ArrowLeft /> : <History />}{showHistory ? '返回渠道' : '投递历史'}</Button>
        {!showHistory && <Button size="sm" onClick={() => setEditor('new')}><Plus />添加渠道</Button>}
      </div>
    </PanelHead>
    {error && <Problem text={error} />}
    {channelError && <Problem text={channelError} />}
    {!showHistory && (!loaded ? !channelError && <Skeleton label="正在读取通知渠道…" shape="table" rows={3} /> : channels.length ? <div className="table-scroll">
      <Table className="notification-table channel-table"><TableHeader><TableRow><TableHead>渠道</TableHead><TableHead data-field="subscription">订阅</TableHead><TableHead column="time">最近投递</TableHead><TableHead column="actions">操作</TableHead></TableRow></TableHeader><TableBody>
        {channels.map(c => <TableRow key={c.id}>
          <TableCell><strong>{c.name}</strong><small>{kinds[c.kind]}</small><small>{c.target_summary}</small></TableCell>
          <TableCell data-label="订阅">
            <span>{c.site_scope === 'all' ? '全部站点' : `${c.site_ids.length} 个站点`}</span>
            <dl className="channel-subscription-details">
              <div><dt>触发方式</dt><dd>{c.triggers.map(t => t === 'manual' ? '手动签到' : '定时签到').join(' · ')}</dd></div>
              <div><dt>消息类别</dt><dd>{c.events.map(e => events[e]).join(' · ')}</dd></div>
            </dl>
          </TableCell>
          <TableCell column="time" data-label="最近投递"><span>{c.last_success_at ? clock(c.last_success_at, undefined, true) : '暂无成功记录'}</span>{c.last_error_code && <small>{errorText(c.last_error_code)}</small>}</TableCell>
          <TableCell column="actions"><div className="row-actions">
            <Switch
              checked={c.enabled}
              disabled={busy}
              aria-label={'启用渠道 ' + c.name}
              title={(c.enabled ? '停用' : '启用') + '渠道 ' + c.name}
              onCheckedChange={enabled => void act(async () => {
                const saved = await api<Channel>('/notification-channels/' + c.id, 'PATCH', { revision: c.revision, enabled })
                setChannels(current => current.map(channel => channel.id === c.id ? saved : channel))
              })}
            />
            <Button variant="ghost" size="inline" disabled={busy} onClick={() => void act(async () => { const result = await api<{ delivery_id: string }>('/notification-channels/' + c.id + '/test', 'POST'); setDetail(result.delivery_id); ui.notify('测试消息已排入发送队列') })}><Send />测试</Button>
            <Button variant="ghost" size="inline" disabled={busy} onClick={() => setEditor(c)}><Pencil />编辑</Button>
            <DropdownMenu open={active && menuID === c.id} onOpenChange={open => setMenuID(open ? c.id : '')}><DropdownMenuTrigger asChild><Button variant="ghost" size="icon-sm" disabled={busy} aria-label={'更多操作：' + c.name}><MoreHorizontal /></Button></DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem variant="destructive" onSelect={() => ui.confirm({ resource: '/notification-channels/' + c.id, title: '删除通知渠道', description: '删除通知渠道「' + c.name + '」并取消尚未完成的投递？', actionLabel: '确认删除渠道', work: async () => { await api('/notification-channels/' + c.id + '?revision=' + c.revision, 'DELETE'); ui.notify('通知渠道已删除') } })}><Trash2 />删除渠道</DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div></TableCell>
        </TableRow>)}
      </TableBody></Table>
    </div> : <Empty icon={Bell} title="还没有通知渠道" detail="添加接收端并发送测试消息，启用后接收新签到任务的汇总和异常提醒。" />)}
    {showHistory && <div className="notification-history" ref={historyRef} role="region" aria-label="通知投递历史记录" tabIndex={-1}>
      <div className="notification-filters">
        <label className="field">渠道<NativeSelect value={channelID} onChange={e => filter(setChannelID, e.target.value)}><option value="">全部渠道（含已删除）</option>{channels.map(c => <option key={c.id} value={c.id}>{c.name}</option>)}</NativeSelect></label>
        <label className="field">状态<NativeSelect aria-label="状态" value={state} onChange={e => filter(setState, e.target.value)}><option value="">全部状态</option>{Object.entries(states).map(([key, text]) => <option key={key} value={key}>{text}</option>)}</NativeSelect></label>
        <label className="field">批次编号<Input value={batchID} onChange={e => filter(setBatchID, e.target.value.trim())} placeholder="全部批次" /></label>
        <label className="field">任务编号<Input type="number" min="1" value={runID} onChange={e => filter(setRunID, e.target.value)} placeholder="全部任务" /></label>
      </div>
      {historyError && <Problem text={historyError} />}
      {!page ? !historyError && <Skeleton label="正在读取投递记录…" shape="table" rows={paging.pageSize} /> : page.items.length ? <>
        <div className="delivery-selection">
          <label className="check" title="仅选择本页已发送、失败或已取消的记录">
            <Checkbox
              aria-label="全选本页"
              checked={!selected.length ? false : selected.length === selectable.length ? true : 'indeterminate'}
              disabled={historyBusy || !selectable.length}
              onCheckedChange={checked => setSelected(checked === true ? selectable : [])}
            />全选本页
          </label>
          <span aria-live="polite">已选 {selected.length} 条</span>
          <Button variant="destructive-outline" size="sm" disabled={historyBusy || !selected.length} onClick={() => removeDeliveries()}>
            <Trash2 />批量删除
          </Button>
        </div>
        <div className="table-scroll"><Table className="notification-table"><TableHeader><TableRow><TableHead>消息</TableHead><TableHead column="status">状态</TableHead><TableHead column="time">时间</TableHead><TableHead column="actions">操作</TableHead></TableRow></TableHeader><TableBody>{page.items.map(d => <TableRow key={d.id} data-state={selected.includes(d.id) ? 'selected' : undefined}>
        <TableCell>
          <label className="delivery-message">
            <Checkbox
              aria-label={'选择投递记录 ' + d.channel_name + ' ' + events[d.kind] + ' ' + clock(d.created_at, undefined, true)}
              disabled={historyBusy || !removable(d.state)}
              checked={selected.includes(d.id)}
              onCheckedChange={checked => setSelected(current => checked === true ? [...current, d.id] : current.filter(id => id !== d.id))}
            />
            <span><strong>{d.channel_name}</strong><small>{events[d.kind]}{d.run_id && ` · 任务 #${d.run_id}`}</small></span>
          </label>
        </TableCell>
        <TableCell column="status" data-label="状态">{states[d.state]}<small>{d.attempts} 次尝试{d.http_status && ` · HTTP ${d.http_status}`}</small>{d.error_code && <small>{errorText(d.error_code)}</small>}</TableCell>
        <TableCell column="time" data-label="时间">{clock(d.created_at, undefined, true)}{d.state === 'retry_wait' && <small>重试：{clock(d.next_attempt_at, undefined, true)}</small>}</TableCell>
        <TableCell column="actions"><div className="row-actions">
          {d.can_retry && <Button variant="ghost" size="inline" disabled={historyBusy} onClick={() => void act(async () => { await api('/notification-deliveries/' + d.id + '/retry', 'POST'); reloadHistory() })}>重投</Button>}
          <Button variant="ghost" size="inline" onClick={() => setDetail(d.id)}>详情</Button>
          {removable(d.state) && <Button variant="ghost" size="inline" disabled={historyBusy} onClick={() => removeDeliveries(d.id)}><Trash2 />删除</Button>}
        </div></TableCell>
      </TableRow>)}</TableBody></Table></div></> : <p className="hint">暂无符合条件的投递记录。</p>}
      <Pagination {...paging} />
    </div>}
    {editor && active && <ChannelEditor channel={editor === 'new' ? undefined : editor} sites={sites} close={() => setEditor(null)} saved={() => { setEditor(null); void refresh(); ui.notify('通知渠道已保存') }} />}
    {detail && active && <DeliveryDetail key={detail} id={detail} close={() => setDetail('')} />}
  </section></Card>
}

function ChannelEditor({ channel, sites, close, saved }: { channel?: Channel; sites: SiteView[]; close: () => void; saved: () => void }) {
  const form = useSave(close, channel ? '/notification-channels/' + channel.id : 'new-channel')
  const proxies = useProxies()
  const [kind, setKind] = useState(channel?.kind ?? 'webhook')
  const [scope, setScope] = useState(channel?.site_scope ?? 'all')
  const [selectedSites, setSelectedSites] = useState(channel?.site_ids ?? [])
  const [selectedEvents, setSelectedEvents] = useState(channel?.events ?? ['batch.summary', 'run.alert'])
  const [triggers, setTriggers] = useState(channel?.triggers ?? ['manual', 'scheduled'])
  const [hideAccount, setHideAccount] = useState(channel?.hide_account ?? false)
  const toggle = (values: string[], key: string, on: boolean) => on ? [...values, key] : values.filter(v => v !== key)
  function submit(event: FormEvent<HTMLFormElement>) {
    const data = new FormData(event.currentTarget)
    void form.submit(event, async () => {
      const destination: Record<string, unknown> = {}
      for (const field of ['url', 'bot_token', 'chat_id', 'bearer', 'secret']) {
        const raw = String(data.get(field) ?? '').trim()
        if (data.get('clear_' + field)) destination[field] = ''
        else if (raw) destination[field] = raw
      }
      if (kind === 'telegram') destination.message_thread_id = Number(data.get('message_thread_id') || 0)
      if (kind === 'feishu' || kind === 'dingtalk') destination.keyword = String(data.get('keyword') ?? '')
      if (kind === 'webhook') destination.allow_http = data.get('allow_http') === 'on'
      await api(channel ? '/notification-channels/' + channel.id : '/notification-channels', channel ? 'PATCH' : 'POST', {
        kind, name: data.get('name'), enabled: data.get('enabled') === 'on', revision: channel?.revision,
        proxy_id: data.get('proxy_id'), site_scope: scope, site_ids: selectedSites, triggers, events: selectedEvents, hide_account: hideAccount, destination,
      })
      saved()
    })
  }
  const savedHint = channel ? '已保存，留空保留原值' : ''
  return <Modal title={channel ? '编辑通知渠道' : '添加通知渠道'} close={form.close} busy={form.busy}>
    <form onSubmit={submit}><fieldset className="form-body notification-fields" disabled={form.busy}>
      <label className="field">名称<Input name="name" required maxLength={100} defaultValue={channel?.name} placeholder="例如：运维群" /></label>
      <label className="field">渠道类型<NativeSelect value={kind} disabled={!!channel} onChange={e => setKind(e.target.value)}>{Object.entries(kinds).map(([key, text]) => <option key={key} value={key}>{text}</option>)}</NativeSelect></label>
      <div key={kind} className="notification-destination">
        {kind === 'telegram' ? <>
          <label className="field">Bot Token<Input name="bot_token" type="password" autoComplete="new-password" required={!channel} placeholder={savedHint} /></label>
          <label className="field">聊天 ID<Input name="chat_id" type="password" autoComplete="new-password" required={!channel} placeholder={channel ? savedHint : '群组 ID 可为负数'} /></label>
          <label className="field">话题 ID（可选）<Input name="message_thread_id" type="number" min="0" step="1" defaultValue={channel?.message_thread_id || ''} /></label>
        </> : <label className="field">Webhook URL<Input name="url" type="password" autoComplete="new-password" required={!channel} placeholder={channel ? savedHint : 'https://…'} /></label>}
        {kind === 'webhook' && <>
          <label className="field">Bearer Token（可选）<Input name="bearer" type="password" autoComplete="new-password" placeholder={channel?.has_bearer ? savedHint : ''} /></label>
          {channel?.has_bearer && <label className="check"><Checkbox name="clear_bearer" />清除已保存的 Bearer Token</label>}
          <label className="check"><Checkbox name="allow_http" defaultChecked={channel?.allow_http} />允许内网接收端使用明文 HTTP</label>
        </>}
        {['webhook', 'feishu', 'dingtalk'].includes(kind) && <>
          <label className="field">{kind === 'webhook' ? 'HMAC 密钥' : '签名密钥'}（可选）<Input name="secret" type="password" autoComplete="new-password" placeholder={channel?.has_secret ? savedHint : ''} /></label>
          {channel?.has_secret && <label className="check"><Checkbox name="clear_secret" />清除已保存的签名密钥</label>}
        </>}
        {['feishu', 'dingtalk'].includes(kind) && <label className="field">安全关键词（可选）<Input name="keyword" maxLength={50} defaultValue={channel?.keyword} /><small>与机器人后台的关键词设置保持一致。</small></label>}
      </div>
      <label className="field">发送代理<NativeSelect name="proxy_id" defaultValue={channel?.proxy_id ?? ''}><option value="">服务端默认网络</option>{proxies.map(p => <option key={p.proxy_id} value={p.proxy_id}>{p.name}</option>)}</NativeSelect></label>
      <label className="field">订阅站点<NativeSelect value={scope} onChange={e => setScope(e.target.value)}><option value="all">全部站点</option><option value="selected">指定站点</option></NativeSelect></label>
      {scope === 'selected' && <div className="notification-options">{sites.length ? sites.map(s => <label className="check" key={s.site_id}><Checkbox checked={selectedSites.includes(s.site_id)} onCheckedChange={checked => setSelectedSites(toggle(selectedSites, s.site_id, checked === true))} />{s.name}</label>) : <p className="hint">请先添加站点。</p>}</div>}
      <div className="field"><span>触发方式</span><div className="notification-options">{[['manual', '手动签到'], ['scheduled', '定时签到']].map(([key, text]) => <label className="check" key={key}><Checkbox checked={triggers.includes(key)} onCheckedChange={checked => setTriggers(toggle(triggers, key, checked === true))} />{text}</label>)}</div></div>
      <div className="field"><span>消息类别</span><div className="notification-options">{Object.entries(events).filter(([key]) => key !== 'channel.test').map(([key, text]) => <label className="check" key={key}><Checkbox checked={selectedEvents.includes(key)} disabled={key === 'run.recovered' && !selectedEvents.includes('run.alert')} onCheckedChange={checked => { let next = toggle(selectedEvents, key, checked === true); if (key === 'run.alert' && checked !== true) next = next.filter(v => v !== 'run.recovered'); setSelectedEvents(next) }} />{text}</label>)}</div></div>
      <label className="check"><Checkbox checked={hideAccount} onCheckedChange={checked => setHideAccount(checked === true)} />使用任务编号代替账号显示名</label>
      <label className="check"><Checkbox name="enabled" defaultChecked={channel?.enabled ?? false} />启用正式通知</label>
      <p className="hint">保存后可先发送测试消息。正式通知仅订阅启用后新建的签到任务。</p>
      <details>
        <summary>消息样例</summary>
        {kind === 'webhook' && <p className="hint">以下为聊天渠道的汇总样例。通用 Webhook 接收结构化 JSON。</p>}
        <pre className="notification-preview">{summaryExample(hideAccount)}</pre>
      </details>
    </fieldset><FormEnd {...form} action="保存渠道" /></form>
  </Modal>
}

function summaryExample(hideAccount: boolean) {
  return `⚠️ SignPlex · 签到汇总（1 项异常 / 共 4 个）
方式：定时签到
目标日：2026-12-26
时区：Asia/Shanghai
完成：新签 1 · 已签 1 · 已核实 1
异常：需处理 1
本批新领：$0.25

站点：星河 API
${hideAccount ? '任务：#812' : '账号：工作账号'}
状态：⚠️ 需处理
原因：凭据无效${hideAccount ? '' : '\n任务：#812'}

${hideAccount ? '任务：#809' : '账号：主账号'}
状态：✅ 新签
奖励：$0.25

站点：云帆服务
${hideAccount ? '任务：#811' : '账号：日常账号'}
状态：✅ 已核实

${hideAccount ? '任务：#810' : '账号：备用账号'}
状态：☑️ 已签`
}

function DeliveryDetail({ id, close }: { id: string; close: () => void }) {
  const [delivery, setDelivery] = useState<Delivery | null>(null)
  const [error, setError] = useState('')
  usePolling(async signal => {
    const result = await api<Delivery>('/notification-deliveries/' + id, 'GET', undefined, signal)
    if (!signal.aborted) { setDelivery(result); setError('') }
    return delivering(result.state) ? 5000 : false
  }, [id], { onError: err => setError(message(err)) })
  const payload = delivery?.payload
  return <Modal title="通知投递详情" close={close}><div className="form-body">
    {error && <Problem text={error} />}
    {delivery ? <>
      <p><strong>{delivery.channel_name}</strong> · {events[delivery.kind]} · {states[delivery.state]}</p>
      <dl className="notification-meta"><dt>投递编号</dt><dd className="font-mono">{delivery.id}</dd>{delivery.batch_id && <><dt>批次编号</dt><dd className="font-mono">{delivery.batch_id}</dd></>}<dt>创建时间</dt><dd>{clock(delivery.created_at, undefined, true)}</dd>{delivery.sent_at && <><dt>送达时间</dt><dd>{clock(delivery.sent_at, undefined, true)}</dd></>}{delivery.state === 'retry_wait' && <><dt>下次重试</dt><dd>{clock(delivery.next_attempt_at, undefined, true)}</dd></>}</dl>
      {delivery.error_code && <p className="hint">{errorText(delivery.error_code)}</p>}
      {payload ? <div className="notification-preview">
        <strong>{events[payload.type]}</strong>
        {payload.counts && <p>{payload.counts.total} 个账号 · 新签 {payload.counts.signed} · 此前已签 {payload.counts.already_signed} · 已核实 {payload.counts.confirmed}<br />本批新领奖励 {payload.new_reward_usd === null ? '金额未知' : '$' + payload.new_reward_usd}</p>}
        {payload.sites?.map((s, i) => <p key={i}>{s.site} · {s.target_day}（{s.timezone}）· {s.counts.total} 个账号</p>)}
        {payload.run && <p>{payload.run.site} / {payload.run.account}<br />任务 #{payload.run.id} · 目标 {payload.run.target_day}（{payload.run.timezone}）{payload.run.remote_day && <><br />原站回执日期：{payload.run.remote_day}</>}</p>}
        {payload.type === 'channel.test' && <p>这是一条测试消息，接收端配置已生效。</p>}
      </div> : <p className="hint">消息正文已超过保留期限，无法重投。</p>}
      <h3>发送尝试</h3>
      {delivery.history?.length ? <ol className="notification-attempts">{delivery.history.map(a => <li key={a.attempt_no}><strong>第 {a.attempt_no} 次 · {clock(a.started_at, undefined, true)}</strong><small>{a.finished_at ? a.error_code ? errorText(a.error_code) : '成功' : '发送中'}{a.http_status && ` · HTTP ${a.http_status}`}{a.provider_message_id && ` · 平台消息 ${a.provider_message_id}`}</small></li>)}</ol> : <p className="hint">等待后台发送。</p>}
    </> : !error && <Skeleton label="正在读取投递详情…" shape="detail" rows={5} />}
  </div></Modal>
}
