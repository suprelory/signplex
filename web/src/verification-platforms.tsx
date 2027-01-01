import { useReducer, useRef, useState } from 'react'
import { ArrowDown, ArrowUp, Copy, Download, Ellipsis, GripVertical, KeyRound, Plus, ShieldCheck, Trash2, Upload } from 'lucide-react'
import { Card } from '@/components/ui/card'
import { Skeleton } from '@/components/loading'
import { api, APIError, clock, label, message } from './api'
import { Empty, Problem } from './ui'
import { resourceBusy, useControls } from '@/stores/ui'
import { useWorkspaceStore } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import { Badge } from '@/components/ui/badge'
import { DropdownMenu, DropdownMenuTrigger, DropdownMenuContent, DropdownMenuItem } from '@/components/ui/dropdown-menu'
import { SettingsDetails } from '@/components/settings-form'
import { usePolling } from '@/hooks/use-polling'
import { verificationResults } from '@/lib/verification-labels'
import { readObject } from '@/lib/http-form'
import { checkPlatformSize, emptyTemplate, exportPlatform, missingKey, path, platformByteLimit, platformPath, templateOf } from '@/lib/verification-config'
import type { Platform, PlatformTemplate } from '@/lib/verification-config'
import { PlatformEditor } from './verification-editor'
import type { Editor } from './verification-editor'

function Result({ code, health }: { code?: string; health?: boolean }) {
  return <Badge variant={code === 'ok' ? 'success' : code ? 'warning' : 'neutral'} className="shrink whitespace-normal text-center text-balance">
    {code === 'ok' && health ? '服务可达' : code ? verificationResults[code] ?? label(code) : '尚未测试'}
  </Badge>
}

function Details({ platform: p }: { platform: Platform }) {
  return <SettingsDetails title="连接详情">
    <dl className="detail-list">
      <div><dt>API 地址</dt><dd>{p.base_url || '未填写'}</dd></div>
      <div><dt>API Key</dt><dd>{p.has_api_key ? '密钥已配置' : missingKey(p) ? '未配置' : '不需要'}</dd></div>
      {p.tested_at != null && <div><dt>测试时间</dt><dd>{clock(p.tested_at, undefined, 'full')}</dd></div>}
      {p.last_http != null && <div><dt>HTTP 状态</dt><dd>{p.last_http}</dd></div>}
      {p.observed_at != null && <div><dt>配额更新时间</dt><dd>{clock(p.observed_at, undefined, 'full')}</dd></div>}
    </dl>
  </SettingsDetails>
}

export function VerificationPlatformsPanel({ active = true }: { active?: boolean }) {
  const ui = useControls()
  const revision = useWorkspaceStore(state => state.revision)
  const [reload, refresh] = useReducer(n => n + 1, 0)
  const pendingList = useRef<Map<string, Platform | null> | null>(null)
  const [platforms, setPlatforms] = useState<Platform[] | null>(null)
  const [error, setError] = useState('')
  const [editor, setEditor] = useState<Editor | null>(null)
  const editing = editor && 'platform' in editor ? editor.platform : undefined
  const latest = editing && platforms?.find(p => p.provider === editing.provider)
  const [menu, setMenu] = useState('')
  const file = useRef<HTMLInputElement>(null)
  const drag = useRef<Platform | null>(null)
  const [target, setTarget] = useState('')
  usePolling(async signal => {
    // Keep the server's order and overlay only rows written during this read.
    const changes = new Map<string, Platform | null>()
    pendingList.current = changes
    try {
      const data = await api<Platform[]>(path, 'GET', undefined, signal)
      if (!signal.aborted && pendingList.current === changes) {
        const rows = new Map(data.map(p => [p.provider, p]))
        for (const [id, next] of changes) {
          if (next) rows.set(id, next)
          else rows.delete(id)
        }
        setPlatforms([...rows.values()])
        setError('')
      }
      return 60000
    } finally {
      if (pendingList.current === changes) pendingList.current = null
    }
  }, [revision, reload], { enabled: active, onError: err => setError(message(err)) })
  async function write<T>(url: string, method: string, body?: unknown) {
    try {
      return await api<T>(url, method, body)
    } catch (err) {
      if (err instanceof APIError && (err.status === 404 || err.status === 409)) refresh()
      throw err
    }
  }
  async function update(url: string, method: string, body?: unknown) {
    const next = await write<Platform>(url, method, body)
    pendingList.current?.set(next.provider, next)
    if (!platforms) refresh()
    setPlatforms(current => current?.some(p => p.provider === next.provider)
      ? current.map(p => p.provider === next.provider ? next : p) : [...current ?? [], next])
  }
  function act(resource: string, work: () => Promise<void>) {
    void ui.withLock(resource, work).catch(err => ui.notify(message(err), true))
  }
  function edit(p: Platform, enable?: boolean) {
    setEditor({ platform: p, enable })
  }
  function toggle(p: Platform, enabled: boolean) {
    if (enabled && (!p.base_url || missingKey(p))) { edit(p, true); return }
    const url = platformPath(p)
    act(url, () => update(url, 'PATCH', { enabled, revision: p.revision }))
  }
  function move(p: Platform, dest: Platform) {
    if (!dest || p.provider === dest.provider) return
    act(path, async () => {
      await write(platformPath(p) + '/move', 'POST', { target: dest.provider })
      pendingList.current = null
      refresh()
    })
  }
  function remove(p: Platform, clearKey = false) {
    const resource = platformPath(p)
    ui.confirm({
      resource, refreshWorkspace: false, title: clearKey ? '清除密钥并停用' : '删除验证平台',
      description: clearKey ? '清除「' + p.name + '」的密钥和测试记录，并停用该平台？' : '删除「' + p.name + '」和密钥？执行历史会保留。',
      actionLabel: clearKey ? '确认清除密钥' : '确认删除平台',
      work: async () => {
        if (clearKey) await update(resource + '/credential', 'DELETE', { revision: p.revision })
        else {
          await write(resource, 'DELETE', { revision: p.revision })
          pendingList.current?.set(p.provider, null)
          setPlatforms(current => current && current.filter(item => item.provider !== p.provider))
        }
        ui.notify(clearKey ? '密钥已清除' : '平台已删除')
      },
    })
  }
  function probe(p: Platform, quota: boolean) {
    const url = platformPath(p)
    act(url, () => update(url + (quota ? '/balance/refresh' : '/test'), 'POST'))
  }
  async function importFile(source: File) {
    try {
      if (source.size > platformByteLimit) throw new Error('导入文件不能超过 32 KiB')
      const data = readObject(await source.text(), '配置文件')
      checkPlatformSize(data)
      const template = await api<PlatformTemplate>(path + '/preview', 'POST', data)
      checkPlatformSize(template)
      setEditor({ title: '导入平台', template })
    } catch (err) { ui.notify(message(err), true) }
  }
  return <section>
    <div className="settings-section-intro platform-heading flex-wrap">
      <h2><ShieldCheck size={19} />验证平台</h2>
      <div className="head-actions">
        <input type="file" hidden accept=".json,application/json" ref={file} aria-label="导入平台文件" onChange={e => {
          const source = e.target.files?.[0]
          e.target.value = ''
          if (source) void importFile(source)
        }} />
        <Button size="sm" variant="outline" onClick={() => file.current?.click()}><Upload />导入配置</Button>
        <Button size="sm" onClick={() => setEditor({ template: emptyTemplate, title: '添加平台' })}><Plus />添加平台</Button>
      </div>
    </div>
    {error && <Problem text={error} />}
    {!platforms && !error && <Skeleton label="正在读取验证平台…" rows={3} />}
    {platforms?.length === 0 && <Card><Empty icon={ShieldCheck} title="还没有验证平台" detail="添加平台或导入 JSON 配置。启用后按列表顺序尝试。" /></Card>}
    <div className="platform-grid">
      {platforms?.map((p, index) => {
        const { test, balance } = p.config
        const busy = resourceBusy(ui.busy, platformPath(p))
        const shared = test.mode === 'balance'
        const disabled = busy || !p.enabled
        return <Card asChild key={p.provider}>
          <article className="platform-form" aria-label={p.name} data-drop={target === p.provider}
            onDragOver={e => { if (drag.current) { e.preventDefault(); setTarget(p.provider) } }}
            onDrop={e => { e.preventDefault(); if (drag.current) move(drag.current, p); setTarget(''); drag.current = null }}>
            <div className="platform-heading">
              <div className="platform-identity">
                <span className="platform-order" draggable={!busy} title="拖动排序"
                  onDragStart={e => { drag.current = p; e.dataTransfer.setData('text/plain', p.provider); e.dataTransfer.effectAllowed = 'move' }}
                  onDragEnd={() => { drag.current = null; setTarget('') }}><GripVertical size={16} />{index + 1}</span>
                <h3>{p.name}</h3>
              </div>
              <Switch aria-label={'启用 ' + p.name} checked={p.enabled} disabled={busy} onCheckedChange={v => toggle(p, v)} />
            </div>
            <div className="platform-connection"><span>最近测试</span>
              {test.mode === 'none' ? <small>未配置</small> : <Result code={p.last_result} health={shared ? balance?.request.auth === 'none' : test.request?.auth === 'none' && !test.verify} />}
            </div>
            <div className="platform-balance">
              <div className="platform-connection"><span>剩余配额</span>
                {p.balance_result && p.balance_result !== 'ok' && <Result code={p.balance_result} />}
              </div>
              <strong className="numeric" title={!balance ? '未配置配额查询' : p.observed_at ? clock(p.observed_at, undefined, 'full') : undefined}>
                {balance ? p.balance ?? '暂无读数' : '∞'}
              </strong>
            </div>
            <div className="head-actions">
              {test.mode === 'custom' && <Button size="sm" variant="outline" disabled={disabled} onClick={() => probe(p, false)}>测试连接</Button>}
              {balance && <Button size="sm" variant="outline" disabled={disabled} onClick={() => probe(p, true)}>{shared ? '测试并查询配额' : '查询配额'}</Button>}
              <Button size="sm" variant="outline" disabled={busy} onClick={() => edit(p)}>编辑</Button>
              <DropdownMenu open={active && menu === p.provider} onOpenChange={open => setMenu(open ? p.provider : '')}>
                <DropdownMenuTrigger asChild><Button size="icon-sm" variant="ghost" aria-label={'更多操作 ' + p.name} disabled={busy}><Ellipsis /></Button></DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                  <DropdownMenuItem disabled={!index} onSelect={() => move(p, platforms[index - 1])}><ArrowUp />上移</DropdownMenuItem>
                  <DropdownMenuItem disabled={index === platforms.length - 1} onSelect={() => move(p, platforms[index + 1])}><ArrowDown />下移</DropdownMenuItem>
                  <DropdownMenuItem onSelect={() => setEditor({ title: '复制平台', template: { ...templateOf(p), name: p.name + ' 副本' } })}><Copy />复制平台</DropdownMenuItem>
                  <DropdownMenuItem onSelect={() => exportPlatform(p)}><Download />导出配置</DropdownMenuItem>
                  {p.has_api_key && <DropdownMenuItem variant="destructive" onSelect={() => remove(p, true)}><KeyRound />清除密钥并停用</DropdownMenuItem>}
                  <DropdownMenuItem variant="destructive" onSelect={() => remove(p)}><Trash2 />删除平台</DropdownMenuItem>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
            <Details platform={p} />
          </article>
        </Card>
      })}
    </div>
    {!!platforms?.length && <p className="settings-caption">按列表顺序尝试已启用的平台。可拖动序号或在更多操作中调整顺序。</p>}
    {active && editor && <PlatformEditor key={editing?.revision} editor={editor} close={() => setEditor(null)} save={update}
      reload={latest && latest.revision !== editing?.revision ? () => edit(latest) : undefined}
      retryRefresh={error ? refresh : undefined} />}
  </section>
}
