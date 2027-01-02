import { Table, TableHeader, TableRow, TableHead, TableBody, TableCell } from '@/components/ui/table'
import { Card } from '@/components/ui/card'
import { useEffect, useMemo, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { LoaderCircle, Network, Pencil, Play, Plus, RefreshCw, Trash2 } from 'lucide-react'
import { api, APIError, effectiveProxyID, label, message, sitePath } from './api'
import type { Account, ProxyConfig, ProxyTestResult, SiteView } from './api'
import { FormEnd, useSave } from '@/components/form'
import { LocationValue, useProxyLocations } from './proxy-locations'
import { Empty, Modal, PanelHead, RouteLink, TextLink } from './ui'
import { resourceBusy, useControls } from '@/stores/ui'
import { useProxies, useSites, useWorkspaceStore } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'

interface Usage {
  accounts: number
  defaults: number
  groups: { site: SiteView; accounts: Account[] }[]
}

function proxyUsage(sites: SiteView[]) {
  const index = new Map<string, Usage>()
  for (const site of sites) {
    const groups = new Map<string, Account[]>()
    if (site.proxy_id) groups.set(site.proxy_id, [])
    for (const account of site.accounts) {
      const id = effectiveProxyID(site, account)
      if (!id) continue
      if (!groups.has(id)) groups.set(id, [])
      groups.get(id)!.push(account)
    }
    for (const [id, accounts] of groups) {
      const usage = index.get(id) ?? { accounts: 0, defaults: 0, groups: [] }
      usage.accounts += accounts.length
      if (site.proxy_id === id) usage.defaults++
      usage.groups.push({ site, accounts })
      index.set(id, usage)
    }
  }
  return index
}

export function ProxiesPanel({ active = true }: { active?: boolean }) {
  const sites = useSites()
  const proxies = useProxies()
  const asOf = useWorkspaceStore(state => state.data?.as_of ?? 0)
  const refresh = useWorkspaceStore(state => state.refresh)
  const ui = useControls()
  const usage = useMemo(() => proxyUsage(sites), [sites])
  const [referenceID, setReferenceID] = useState('')
  const selected = proxies.find(p => p.proxy_id === referenceID)
  const { readings, load } = useProxyLocations(proxies, asOf, active)
  useEffect(() => { if (!active) setReferenceID('') }, [active])
  function remove(proxy: ProxyConfig) {
    if (usage.has(proxy.proxy_id) || proxy.notification_channels > 0) {
      setReferenceID(proxy.proxy_id)
      ui.notify('请先更改引用此代理的站点、账号或通知渠道设置')
      return
    }
    ui.confirm({ resource: '/proxies/' + proxy.proxy_id, title: '删除代理', description: '删除代理「' + proxy.name + '」及其认证信息？此操作无法撤销。', actionLabel: '确认删除代理', work: async () => {
      try {
        await api('/proxies/' + proxy.proxy_id, 'DELETE')
      } catch (err) {
        if (err instanceof APIError && err.status === 409) {
          await refresh()
        }
        throw err
      }
      ui.notify('代理已删除')
    } })
  }
  return (
    <Card asChild><section className="panel proxy-panel">
      <PanelHead title="代理配置" sub="管理站点、账号与通知渠道使用的代理" icon={Network}>
        <Button variant="outline" size="sm" onClick={() => ui.open({ kind: 'proxy' })}>
          <Plus /> 添加代理
        </Button>
      </PanelHead>
      {proxies.length ? (
        <div className="table-scroll">
          <Table className="proxy-table">
            <TableHeader><TableRow><TableHead>代理</TableHead><TableHead>出口地理位置</TableHead><TableHead column="count">引用账号</TableHead><TableHead column="actions">操作</TableHead></TableRow></TableHeader>
            <TableBody>{proxies.map(proxy => {
              const references = usage.get(proxy.proxy_id)
              const busy = resourceBusy(ui.busy, '/proxies/' + proxy.proxy_id)
              const reading = readings[proxy.proxy_id]
              const locating = reading?.revision === proxy.revision && reading.pending
              return (
                <TableRow key={proxy.proxy_id}>
                  <TableCell><strong>{proxy.name}</strong><small className="font-mono">{proxy.address}</small>
                    <small>{proxy.authenticated ? '已配置认证' : '未配置认证'}</small></TableCell>
                  <TableCell data-label="出口地理位置">
                    <div className="proxy-location"><LocationValue proxy={proxy} reading={reading} compact /></div>
                  </TableCell>
                  <TableCell column="count" data-label="引用账号">
                    <Button variant="link" size="inline" className="px-0 border-x-0" onClick={() => setReferenceID(proxy.proxy_id)}>{references?.accounts ?? 0} 个账号</Button>
                    <small>{references?.defaults ?? 0} 个默认站点 · {proxy.notification_channels} 个通知渠道</small>
                  </TableCell>
                  <TableCell column="actions"><div className="row-actions">
                    <Button variant="ghost" size="inline" disabled={locating} onClick={() => void load(proxy, true)}>
                      <RefreshCw className={locating ? 'spin' : ''} />{locating ? '正在定位' : '刷新位置'}
                    </Button>
                    <Button variant="ghost" size="inline" disabled={busy} onClick={() => ui.open({ kind: 'proxy', proxy })}><Pencil /> 编辑</Button>
                    <Button variant="ghost" size="inline" disabled={busy} onClick={() => remove(proxy)}><Trash2 /> 删除</Button>
                  </div></TableCell>
                </TableRow>
              )
            })}</TableBody>
          </Table>
        </div>
      ) : <Empty icon={Network} title="还没有代理配置" detail="添加代理后，可在站点和账号设置中选择。" />}
      {selected && active && (
        <Modal title="代理引用明细" sub={selected.name} close={() => setReferenceID('')}>
          <div className="form-body proxy-references">
            {(usage.get(selected.proxy_id)?.groups ?? []).map(({ site, accounts }) => (
              <section key={site.site_id}>
                <h3><TextLink href={sitePath(site)}>{site.name}</TextLink></h3>
                {(site.proxy_id === selected.proxy_id || !site.enabled) && (
                  <small>{[site.proxy_id === selected.proxy_id && '站点默认代理', !site.enabled && '站点已暂停'].filter(Boolean).join(' · ')}</small>
                )}
                {accounts.length ? <ul>{accounts.map(account => (
                  <li key={account.account_id}><strong>{account.name}</strong>
                    <span>{account.proxy_id ? '账号指定' : '继承站点'}{!account.enabled && ' · 已暂停'}</span></li>
                ))}</ul> : <p className="hint">此站点下暂无使用该代理的账号。</p>}
              </section>
            ))}
            {selected.notification_channels > 0 && <p className="hint">另有 {selected.notification_channels} 个通知渠道引用此代理，可前往<RouteLink href="/settings/notifications">消息通知</RouteLink>修改发送代理。</p>}
            {!usage.has(selected.proxy_id) && selected.notification_channels === 0 && <p className="hint">暂无站点、账号或通知渠道引用此代理。</p>}
          </div>
        </Modal>
      )}
    </section></Card>
  )
}

export function ProxyEditor({ proxy, close, saved }: {
  proxy?: ProxyConfig
  close: () => void
  saved: (text: string) => void
}) {
  const form = useSave(close, proxy ? '/proxies/' + proxy.proxy_id : 'new-proxy')
  const [address, setAddress] = useState('')
  const [target, setTarget] = useState('https://www.cloudflare.com/cdn-cgi/trace')
  const [testing, setTesting] = useState(false)
  const [feedback, setFeedback] = useState('')
  const testDisabled = testing || form.busy || (!proxy && !address.trim())
  const request = useRef<AbortController | null>(null)
  useEffect(() => () => request.current?.abort(), [])
  function clearTest() {
    request.current?.abort()
    setTesting(false)
    setFeedback('')
  }
  async function test() {
    clearTest()
    const controller = new AbortController()
    request.current = controller
    setTesting(true)
    try {
      const node = address.trim() ? { proxy_url: address.trim() } : { proxy_id: proxy?.proxy_id, revision: proxy?.revision }
      const result = await api<ProxyTestResult>('/proxies/test', 'POST', { ...node, target_url: target.trim() }, controller.signal)
      if (controller.signal.aborted) return
      const status = result.http_status
      const outcome = result.outcome === 'responded'
        ? (status && status >= 200 && status < 300 ? '目标可访问' : '已收到响应')
        : label(result.outcome)
      setFeedback([outcome, status && 'HTTP ' + status, result.duration_ms + ' ms'].filter(Boolean).join(' · '))
    } catch (err) {
      if (!controller.signal.aborted) setFeedback(message(err))
    } finally {
      if (!controller.signal.aborted) setTesting(false)
    }
  }
  function submit(event: FormEvent<HTMLFormElement>) {
    const fields = new FormData(event.currentTarget)
    void form.submit(event, async () => {
      const url = String(fields.get('url') ?? '').trim()
      await api(proxy ? '/proxies/' + proxy.proxy_id : '/proxies', proxy ? 'PUT' : 'POST', {
        name: fields.get('name'), url: url || undefined, revision: proxy?.revision,
      })
      saved(proxy ? '代理已保存' : '代理已创建')
    })
  }
  return (
    <Modal title={proxy ? '编辑代理' : '添加代理'} close={form.close} busy={form.busy}>
      <form onSubmit={submit}>
        <div className="form-body">
          <label className="field">代理名称
            <Input required autoFocus name="name" maxLength={120} defaultValue={proxy?.name} />
          </label>
          <label className="field">代理地址
            <Input className="font-mono" name="url" type="url" required={!proxy} autoComplete="off" value={address}
              onChange={e => { setAddress(e.target.value); clearTest() }}
              autoCapitalize="none" spellCheck={false} placeholder={proxy?.address ?? 'socks5h://user:password@proxy.example.com:1080'} />
            <small>支持 HTTP、HTTPS、SOCKS5 和 SOCKS5H。{proxy ? '留空沿用已保存的地址和认证信息，替换时请填写完整地址。' : '需要认证时，请在地址中填写用户名和密码。'}</small>
          </label>
          <div className="proxy-test">
            <label className="field">测试目标 URL
              <Input className="font-mono" type="text" inputMode="url" autoComplete="off" spellCheck={false}
                value={target} onChange={e => { setTarget(e.target.value); clearTest() }}
                onKeyDown={e => {
                  if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                    e.preventDefault()
                    if (!testDisabled) void test()
                  }
                }} />
            </label>
            <Button type="button" variant="outline" size="sm" disabled={testDisabled}
              onClick={() => void test()}>{testing ? <LoaderCircle className="spin" /> : <Play />}{testing ? '测试中…' : '测试代理'}</Button>
            {feedback && <p className="hint" role="status">{feedback}</p>}
          </div>
        </div>
        <FormEnd {...form} action={proxy ? '保存代理' : '创建代理'} />
      </form>
    </Modal>
  )
}
