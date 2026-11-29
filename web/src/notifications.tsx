import { useContext, useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { Bell, History, Pencil, Plus, Send, Trash2 } from 'lucide-react'
import { api, clock, message } from './api'
import type { SiteView } from './api'
import { FormEnd, useSave } from './editors'
import { Pagination, usePagination } from './pagination'
import { Empty, Enabled, Modal, PanelHead, Problem, ProxiesContext } from './ui'
import type { Controls } from './ui'

const kinds: Record<string, string> = { webhook: '通用 Webhook', telegram: 'Telegram Bot', feishu: '飞书群机器人', dingtalk: '钉钉群机器人', wecom: '企业微信群机器人' }
const events: Record<string, string> = { 'batch.summary': '批次汇总', 'run.alert': '异常提醒', 'run.recovered': '异常恢复', 'channel.test': '测试消息' }
const states: Record<string, string> = { pending: '待发送', sending: '发送中', sent: '已发送', retry_wait: '等待重试', failed: '失败', canceled: '已取消' }
const errors: Record<string, string> = { network: '网络连接失败', timeout: '请求超时', interrupted: '发送被中断', response_unknown: '未取得响应，接收端可能已收到', rate_limited: '平台限流', provider_unavailable: '平台暂时不可用', invalid_credentials: '凭据、签名或权限无效', provider_rejected: '平台拒绝消息，请核对接收端设置', protocol_error: '平台响应格式异常', redirect_refused: '接收端返回重定向，请使用最终地址', configuration_changed: '渠道配置已更改', dependency_failed: '对应异常提醒未送达', proxy_unavailable: '代理不可用' }
const errorText = (code: string) => errors[code] || (code ? '投递未完成，请检查服务日志' : '—')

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

export function NotificationsPanel({ sites, revision, refresh, ui }: { sites: SiteView[]; revision: number; refresh: () => Promise<void>; ui: Controls }) {
  const [channels, setChannels] = useState<Channel[]>([])
  const [loaded, setLoaded] = useState(false)
  const [editor, setEditor] = useState<Channel | 'new' | null>(null)
  const [detail, setDetail] = useState('')
  const [showHistory, setShowHistory] = useState(false)
  const [channelID, setChannelID] = useState('')
  const [state, setState] = useState('')
  const [batchID, setBatchID] = useState('')
  const [runID, setRunID] = useState('')
  const [page, setPage] = useState<DeliveryPage>({ items: [], total: 0, has_more: false })
  const paging = usePagination(page.total)
  const [change, setChange] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    const ctrl = new AbortController()
    let running = false
    async function load() {
      if (running) return
      running = true
      try {
        const next = await api<Channel[]>('/notification-channels', 'GET', undefined, ctrl.signal)
        if (!ctrl.signal.aborted) { setChannels(next); setLoaded(true) }
        if (showHistory) {
          const query = new URLSearchParams({ limit: String(paging.pageSize), offset: String(paging.offset), channel_id: channelID, state, batch_id: batchID })
          if (runID) query.set('run_id', runID)
          const history = await api<DeliveryPage>('/notification-deliveries?' + query, 'GET', undefined, ctrl.signal)
          if (!ctrl.signal.aborted) setPage(history)
        }
      } catch (err) { if (!ctrl.signal.aborted) setError(message(err)) }
      finally { running = false }
    }
    void load()
    const timer = window.setInterval(() => void load(), 5000)
    return () => { ctrl.abort(); window.clearInterval(timer) }
  }, [revision, change, showHistory, channelID, state, batchID, runID, paging.pageSize, paging.offset])
  async function act(work: () => Promise<void>) {
    if (busy) return
    setBusy(true); setError('')
    try { await work(); setChange(v => v + 1); await refresh() } catch (err) { setError(message(err)) } finally { setBusy(false) }
  }
  function filter(set: (value: string) => void, value: string) { set(value); paging.setPage(1) }
  return <section className="panel notification-panel">
    <PanelHead title="通知渠道" icon={Bell}>
      <div className="head-actions">
        <button className="secondary compact" onClick={() => setShowHistory(v => !v)}><History />投递历史</button>
        <button className="secondary compact" onClick={() => setEditor('new')}><Plus />添加渠道</button>
      </div>
    </PanelHead>
    {error && <Problem text={error} />}
    {!loaded ? <p className="notification-intro hint">正在读取通知渠道…</p> : channels.length ? <div className="table-scroll">
      <table className="notification-table"><thead><tr><th>渠道</th><th>订阅</th><th>最近投递</th><th>操作</th></tr></thead><tbody>
        {channels.map(c => <tr key={c.id}>
          <td><strong>{c.name}</strong><small>{kinds[c.kind]} · <Enabled on={c.enabled} /></small><small>{c.target_summary}</small></td>
          <td><span>{c.site_scope === 'all' ? '全部站点' : `${c.site_ids.length} 个站点`}</span><small>{c.triggers.map(t => t === 'manual' ? '手动签到' : '定时签到').join(' · ')}</small><small>{c.events.map(e => events[e]).join(' · ')}</small></td>
          <td><span>{c.last_success_at ? clock(c.last_success_at, undefined, true) : '暂无成功记录'}</span>{c.last_error_code && <small>{errorText(c.last_error_code)}</small>}</td>
          <td><div className="head-actions">
            <button className="quiet" disabled={busy} onClick={() => void act(async () => { const result = await api<{ delivery_id: string }>('/notification-channels/' + c.id + '/test', 'POST'); setDetail(result.delivery_id); ui.notify('测试消息已排入发送队列') })}><Send />测试</button>
            <button className="quiet" disabled={busy} onClick={() => void act(async () => { await api('/notification-channels/' + c.id, 'PATCH', { revision: c.revision, enabled: !c.enabled }) })}>{c.enabled ? '停用' : '启用'}</button>
            <button className="quiet" disabled={busy} onClick={() => setEditor(c)}><Pencil />编辑</button>
            <button className="quiet" disabled={busy} onClick={() => { if (window.confirm('删除通知渠道「' + c.name + '」并取消尚未完成的投递？')) void act(async () => { await api('/notification-channels/' + c.id + '?revision=' + c.revision, 'DELETE') }) }}><Trash2 />删除</button>
          </div></td>
        </tr>)}
      </tbody></table>
    </div> : <Empty icon={Bell} title="还没有通知渠道" detail="添加接收端并发送测试消息，启用后接收新签到任务的汇总和异常提醒。" />}
    {showHistory && <div className="notification-history">
      <h3>投递历史</h3>
      <div className="notification-filters">
        <label className="field">渠道<select value={channelID} onChange={e => filter(setChannelID, e.target.value)}><option value="">全部渠道（含已删除）</option>{channels.map(c => <option key={c.id} value={c.id}>{c.name}</option>)}</select></label>
        <label className="field">状态<select value={state} onChange={e => filter(setState, e.target.value)}><option value="">全部状态</option>{Object.entries(states).map(([key, text]) => <option key={key} value={key}>{text}</option>)}</select></label>
        <label className="field">批次编号<input value={batchID} onChange={e => filter(setBatchID, e.target.value.trim())} placeholder="全部批次" /></label>
        <label className="field">任务编号<input type="number" min="1" value={runID} onChange={e => filter(setRunID, e.target.value)} placeholder="全部任务" /></label>
      </div>
      {page.items.length ? <div className="table-scroll"><table className="notification-table"><thead><tr><th>消息</th><th>状态</th><th>时间</th><th>操作</th></tr></thead><tbody>{page.items.map(d => <tr key={d.id}>
        <td><strong>{d.channel_name}</strong><small>{events[d.kind]}{d.run_id && ` · 任务 #${d.run_id}`}</small></td>
        <td>{states[d.state]}<small>{d.attempts} 次尝试{d.http_status && ` · HTTP ${d.http_status}`}</small>{d.error_code && <small>{errorText(d.error_code)}</small>}</td>
        <td>{clock(d.created_at, undefined, true)}{d.state === 'retry_wait' && <small>重试：{clock(d.next_attempt_at, undefined, true)}</small>}</td>
        <td><div className="head-actions"><button className="quiet" onClick={() => setDetail(d.id)}>详情</button>{d.can_retry && <button className="quiet" disabled={busy} onClick={() => void act(async () => { await api('/notification-deliveries/' + d.id + '/retry', 'POST') })}>重投</button>}</div></td>
      </tr>)}</tbody></table></div> : <p className="hint">暂无符合条件的投递记录。</p>}
      <Pagination {...paging} />
    </div>}
    {editor && <ChannelEditor channel={editor === 'new' ? undefined : editor} sites={sites} close={() => setEditor(null)} saved={() => { setEditor(null); setChange(v => v + 1); void refresh(); ui.notify('通知渠道已保存') }} />}
    {detail && <DeliveryDetail id={detail} close={() => setDetail('')} />}
  </section>
}

function ChannelEditor({ channel, sites, close, saved }: { channel?: Channel; sites: SiteView[]; close: () => void; saved: () => void }) {
  const form = useSave(close)
  const proxies = useContext(ProxiesContext)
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
  return <Modal title={channel ? '编辑通知渠道' : '添加通知渠道'} close={form.close}>
    <form onSubmit={submit}><fieldset className="form-body notification-fields" disabled={form.busy}>
      <label className="field">名称<input name="name" required maxLength={100} defaultValue={channel?.name} placeholder="例如：运维群" /></label>
      <label className="field">渠道类型<select value={kind} disabled={!!channel} onChange={e => setKind(e.target.value)}>{Object.entries(kinds).map(([key, text]) => <option key={key} value={key}>{text}</option>)}</select></label>
      <div key={kind} className="notification-destination">
        {kind === 'telegram' ? <>
          <label className="field">Bot Token<input name="bot_token" type="password" autoComplete="new-password" required={!channel} placeholder={savedHint} /></label>
          <label className="field">聊天 ID<input name="chat_id" type="password" autoComplete="new-password" required={!channel} placeholder={channel ? savedHint : '群组 ID 可为负数'} /></label>
          <label className="field">话题 ID（可选）<input name="message_thread_id" type="number" min="0" step="1" defaultValue={channel?.message_thread_id || ''} /></label>
        </> : <label className="field">Webhook URL<input name="url" type="password" autoComplete="new-password" required={!channel} placeholder={channel ? savedHint : 'https://…'} /></label>}
        {kind === 'webhook' && <>
          <label className="field">Bearer Token（可选）<input name="bearer" type="password" autoComplete="new-password" placeholder={channel?.has_bearer ? savedHint : ''} /></label>
          {channel?.has_bearer && <label className="check"><input type="checkbox" name="clear_bearer" />清除已保存的 Bearer Token</label>}
          <label className="check"><input type="checkbox" name="allow_http" defaultChecked={channel?.allow_http} />允许内网接收端使用明文 HTTP</label>
        </>}
        {['webhook', 'feishu', 'dingtalk'].includes(kind) && <>
          <label className="field">{kind === 'webhook' ? 'HMAC 密钥' : '签名密钥'}（可选）<input name="secret" type="password" autoComplete="new-password" placeholder={channel?.has_secret ? savedHint : ''} /></label>
          {channel?.has_secret && <label className="check"><input type="checkbox" name="clear_secret" />清除已保存的签名密钥</label>}
        </>}
        {['feishu', 'dingtalk'].includes(kind) && <label className="field">安全关键词（可选）<input name="keyword" maxLength={50} defaultValue={channel?.keyword} /><small>与机器人后台的关键词设置保持一致。</small></label>}
      </div>
      <label className="field">发送代理<select name="proxy_id" defaultValue={channel?.proxy_id ?? ''}><option value="">服务端默认网络</option>{proxies.map(p => <option key={p.proxy_id} value={p.proxy_id}>{p.name}</option>)}</select></label>
      <label className="field">订阅站点<select value={scope} onChange={e => setScope(e.target.value)}><option value="all">全部站点</option><option value="selected">指定站点</option></select></label>
      {scope === 'selected' && <div className="notification-options">{sites.length ? sites.map(s => <label className="check" key={s.site_id}><input type="checkbox" checked={selectedSites.includes(s.site_id)} onChange={e => setSelectedSites(toggle(selectedSites, s.site_id, e.target.checked))} />{s.name}</label>) : <p className="hint">请先添加站点。</p>}</div>}
      <div className="field"><span>触发方式</span><div className="notification-options">{[['manual', '手动签到'], ['scheduled', '定时签到']].map(([key, text]) => <label className="check" key={key}><input type="checkbox" checked={triggers.includes(key)} onChange={e => setTriggers(toggle(triggers, key, e.target.checked))} />{text}</label>)}</div></div>
      <div className="field"><span>消息类别</span><div className="notification-options">{Object.entries(events).filter(([key]) => key !== 'channel.test').map(([key, text]) => <label className="check" key={key}><input type="checkbox" checked={selectedEvents.includes(key)} disabled={key === 'run.recovered' && !selectedEvents.includes('run.alert')} onChange={e => { let next = toggle(selectedEvents, key, e.target.checked); if (key === 'run.alert' && !e.target.checked) next = next.filter(v => v !== 'run.recovered'); setSelectedEvents(next) }} />{text}</label>)}</div></div>
      <label className="check"><input type="checkbox" checked={hideAccount} onChange={e => setHideAccount(e.target.checked)} />使用任务编号代替账号显示名</label>
      <label className="check"><input type="checkbox" name="enabled" defaultChecked={channel?.enabled ?? false} />启用正式通知</label>
      <p className="hint">保存后可先发送测试消息。正式通知仅订阅启用后新建的签到任务。</p>
      <details><summary>消息样例</summary><pre className="notification-preview">{`SignPlex · 签到汇总\n示例站 · 2026-11-29（Asia/Shanghai）\n4 个账号 · 新签 1 · 此前已签 1 · 已核实 1 · 待确认 1\n本批新领奖励 $0.25\n${hideAccount ? '#812' : '工作账号'} · 目标日仍待核对`}</pre></details>
    </fieldset><FormEnd {...form} action="保存渠道" /></form>
  </Modal>
}

function DeliveryDetail({ id, close }: { id: string; close: () => void }) {
  const [delivery, setDelivery] = useState<Delivery | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    const ctrl = new AbortController()
    let running = false
    async function load() {
      if (running) return
      running = true
      try { const result = await api<Delivery>('/notification-deliveries/' + id, 'GET', undefined, ctrl.signal); if (!ctrl.signal.aborted) { setDelivery(result); setError('') } }
      catch (err) { if (!ctrl.signal.aborted) setError(message(err)) }
      finally { running = false }
    }
    void load(); const timer = window.setInterval(() => void load(), 5000)
    return () => { ctrl.abort(); window.clearInterval(timer) }
  }, [id])
  const payload = delivery?.payload
  return <Modal title="通知投递详情" close={close}><div className="form-body">
    {error && <Problem text={error} />}
    {delivery ? <>
      <p><strong>{delivery.channel_name}</strong> · {events[delivery.kind]} · {states[delivery.state]}</p>
      <dl className="notification-meta"><dt>投递编号</dt><dd className="mono">{delivery.id}</dd>{delivery.batch_id && <><dt>批次编号</dt><dd className="mono">{delivery.batch_id}</dd></>}<dt>创建时间</dt><dd>{clock(delivery.created_at, undefined, true)}</dd>{delivery.sent_at && <><dt>送达时间</dt><dd>{clock(delivery.sent_at, undefined, true)}</dd></>}{delivery.state === 'retry_wait' && <><dt>下次重试</dt><dd>{clock(delivery.next_attempt_at, undefined, true)}</dd></>}</dl>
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
    </> : !error && <p className="hint">正在读取…</p>}
  </div></Modal>
}
