import { useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Button } from '@/components/ui/button'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { useControls, resourceBusy } from '@/stores/ui'
import { APIError, message } from './api'
import { Modal, Problem } from './ui'
import { PairFields, RuleFields } from '@/components/http-fields'
import { pairs, readObject, rule, text } from '@/lib/http-form'
import { authSettings, checkPlatformSize, emptyTemplate, needsKey, path, platformPath } from '@/lib/verification-config'
import type { Endpoint, Platform, PlatformTemplate, Rules } from '@/lib/verification-config'

const names = { create: '创建任务', poll: '查询任务', balance: '配额查询', health: '连接测试', verify: '二次校验' }
type Action = keyof typeof names

function endpoint(f: FormData, key: Action): Endpoint {
  const method = text(f, key + '_method') as Endpoint['method']
  const auth = text(f, key + '_auth') as Endpoint['auth']
  const raw = text(f, key + '_json')
  try {
    return {
      method, auth, path: text(f, key + '_path'),
      expected_http: Number(text(f, key + '_http')) || undefined,
      key_field: auth === 'header' || auth === 'json' ? text(f, key + '_key') : undefined,
      query: pairs(f, key + '_query'), headers: pairs(f, key + '_headers'),
      json: method === 'POST' && raw ? readObject(raw, '请求体') : undefined,
      success: rule(f, key + '_success', key === 'verify'),
    }
  } catch (err) { throw new Error(names[key] + ' · ' + message(err)) }
}

function RequestFields({ action, value, auth, changeAuth, fresh }: {
  action: Action; value?: Endpoint; auth: Endpoint['auth']; changeAuth: (value: Endpoint['auth']) => void; fresh: boolean
}) {
  const [method, setMethod] = useState(value?.method ?? 'GET')
  const [otherAuth, setOtherAuth] = useState<Endpoint['auth']>()
  return <div className="checkin-fields">
    <div className="platform-method">
      <label className="field">方法<NativeSelect name={action + '_method'} value={method} onChange={e => {
        const next = e.target.value as Endpoint['method']
        setOtherAuth(auth)
        changeAuth(otherAuth ?? (next === 'GET' && auth === 'json' ? 'bearer' : auth))
        setMethod(next)
      }}><option>GET</option><option>POST</option></NativeSelect></label>
      <label className="field">接口路径<Input name={action + '_path'} placeholder="/api/…" required defaultValue={value?.path} spellCheck={false} /></label>
    </div>
    {/* Keep visited methods mounted so even incomplete rows survive a switch. */}
    {(['GET', 'POST'] as const).map(verb => {
      const active = verb === method
      const selected = active ? auth : otherAuth
      if (!selected) return null
      return <fieldset key={verb} className="checkin-fields" hidden={!active} disabled={!active}>
        <MethodFields action={action} post={verb === 'POST'} value={value} fresh={fresh}
          name={active ? action : action + '_inactive'} auth={selected} changeAuth={changeAuth} />
      </fieldset>
    })}
  </div>
}

function MethodFields({ action, name, post, value, fresh, auth, changeAuth }: {
  action: Action; name: string; post: boolean; value?: Endpoint; fresh: boolean
  auth: Endpoint['auth']; changeAuth: (value: Endpoint['auth']) => void
}) {
  const task = action === 'create' || action === 'poll'
  const vars = action === 'create' ? '{{page_url}}  {{site_key}}  {{action}}  {{cdata}}  {{timeout}}'
    : action === 'poll' || action === 'verify' ? '{{task_id}}' : ''
  const queryAsBody = fresh && task && post
  const [json] = useState(() => JSON.stringify(queryAsBody ? value?.query : value?.json, null, 2) ?? '')
  return <>
    <div className="platform-line">
      <label className="field">鉴权<NativeSelect name={name + '_auth'} value={auth} onChange={e => changeAuth(e.target.value as Endpoint['auth'])}>
        {action !== 'verify' && <option value="none">不携带密钥</option>}
        <option value="bearer">Bearer</option><option value="header">自定义请求头</option>
        {post && <option value="json">JSON 字段</option>}
      </NativeSelect></label>
      {(auth === 'header' || auth === 'json') && <label className="field">{auth === 'header' ? '请求头名称' : '密钥字段名'}
        <Input key={auth} name={name + '_key'} defaultValue={value?.auth === auth ? value.key_field : auth === 'header' ? 'X-API-Key' : 'clientKey'} required /></label>}
    </div>
    <details className="checkin-rules" open={post || undefined}>
      <summary>请求参数与成功条件</summary>
      <div>
        {vars && <small className="platform-vars">{vars}</small>}
        {post && <label className="field">JSON 请求体<Textarea className="font-mono" name={name + '_json'} spellCheck={false} rows={5}
          defaultValue={json} placeholder="{}" /><small>密钥由鉴权设置自动写入。</small></label>}
        <PairFields name={name + '_query'} title="查询参数" values={queryAsBody ? undefined : value?.query} placeholder={vars.split(' ')[0] || '固定值'} />
        <PairFields name={name + '_headers'} title="请求头" values={value?.headers} placeholder="固定值" />
        <label className="field">预期 HTTP 状态<Input name={name + '_http'} type="number" min={200} max={299} placeholder="任意 2xx" defaultValue={value?.expected_http} /></label>
        <RuleFields name={name + '_success'} title="成功条件" value={value?.success} required={action === 'verify'} />
      </div>
    </details>
  </>
}

export type Editor = { platform: Platform; enable?: boolean } | { template: PlatformTemplate; title: string }

// Keep credentials and metadata out of the comparison. FormData preserves the
// order of repeated parameter fields, including additions and removals.
function ruleValues(data: FormData) {
  return JSON.stringify(Array.from(data).filter(([key]) => key !== 'name' && key !== 'api_key'))
}

export function PlatformEditor({ editor, close, save, reload, retryRefresh }: {
  editor: Editor; close: () => void
  save: (url: string, method: 'POST' | 'PATCH', body: unknown) => Promise<void>
  reload?: () => void; retryRefresh?: () => void
}) {
  const editing = 'platform' in editor
  const p = editing ? editor.platform : undefined
  const template = editing ? editor.platform : editor.template
  const { config: cfg } = template
  const [enabled, setEnabled] = useState(editing && (editor.enable ?? editor.platform.enabled))
  const [address, setAddress] = useState(template.base_url)
  const [settings, setSettings] = useState(() => authSettings(cfg))
  const { auth, quota, mode, verify } = settings
  const [error, setError] = useState<unknown>()
  const conflict = editing && error instanceof APIError && error.status === 409
  const deleted = editing && error instanceof APIError && error.status === 404
  const initialRules = useRef('')
  const ui = useControls()
  const url = p ? platformPath(p) : path
  const busy = resourceBusy(ui.busy, url)
  const keyNeeded = needsKey(settings)
  const destinationChanged = !!p?.has_api_key && address.trim().replace(/\/+$/, '') !== p.base_url
  function fields(action: Action, value?: Endpoint) {
    return <RequestFields action={action} value={value} auth={auth[action]} fresh={template === emptyTemplate}
      changeAuth={next => setSettings({ ...settings, auth: { ...auth, [action]: next } })} />
  }
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (conflict || deleted) return
    const f = new FormData(event.currentTarget)
    setError(undefined)
    try {
      const name = text(f, 'name')
      const unchanged = ruleValues(f) === initialRules.current
      const config: Rules | undefined = unchanged ? (p ? undefined : cfg) : {
        create: endpoint(f, 'create'), poll: endpoint(f, 'poll'),
        task_id_field: text(f, 'task_id_field'), status_field: text(f, 'status_field'),
        pending: text(f, 'pending'), ready: text(f, 'ready'), result_field: text(f, 'result_field'),
        interval: Number(text(f, 'interval')), user_agent_field: text(f, 'user_agent_field'),
        allow_pending_without_success: f.has('allow_pending_without_success'),
        error_field: text(f, 'error_field'), errors: pairs(f, 'errors'),
        balance: quota ? { request: endpoint(f, 'balance'), field: text(f, 'balance_field') } : undefined,
        test: mode === 'custom' ? { mode, request: endpoint(f, 'health'), verify: verify ? endpoint(f, 'verify') : undefined } : { mode },
      }
      const api_key = keyNeeded ? text(f, 'api_key') || undefined : undefined
      const body = {
        name, base_url: address.trim() === p?.base_url ? undefined : address.trim(), config, api_key,
        enabled: p || enabled ? enabled : undefined, revision: p?.revision,
      }
      checkPlatformSize(body)
      await ui.withLock(url, async () => {
        await save(url, p ? 'PATCH' : 'POST', body)
        close()
        ui.notify(name + ' 已保存')
      })
    } catch (err) { setError(err) }
  }
  return <Modal title={editing ? '编辑平台' : editor.title} close={close} busy={busy} variant="drawer">
    <form onSubmit={submit} autoComplete="off" ref={form => {
      if (form && !initialRules.current) initialRules.current = ruleValues(new FormData(form))
    }}>
      <fieldset className="form-body platform-editor" disabled={busy}>
        <div className="platform-heading"><strong>基本设置</strong><Switch aria-label="启用平台" checked={enabled} onCheckedChange={setEnabled} /></div>
        <label className="field">平台名称<Input name="name" maxLength={100} defaultValue={template.name} required /></label>
        <label className="field">API 根地址<Input type="url" spellCheck={false} required value={address} onChange={e => setAddress(e.target.value)} placeholder="https://api.example.com" /></label>
        {keyNeeded ? <label className="field">API Key<Input name="api_key" type="password" autoComplete="new-password" spellCheck={false}
          placeholder={destinationChanged ? '更换地址后请重新输入密钥' : p?.has_api_key ? '留空保留原密钥' : '单独加密保存'} required={destinationChanged || enabled && !p?.has_api_key} /></label>
          : p?.has_api_key && <p className="hint">所有接口均不鉴权，保存后会清除原密钥。</p>}
        <fieldset><legend>创建任务</legend>
          {fields('create', cfg.create)}
          <label className="field">任务编号字段<Input name="task_id_field" required defaultValue={cfg.task_id_field} /></label>
        </fieldset>
        <fieldset><legend>查询任务</legend>
          {fields('poll', cfg.poll)}
          <div className="platform-line">
            <label className="field">状态字段<Input name="status_field" required defaultValue={cfg.status_field} /></label>
            <label className="field">轮询间隔（秒）<Input name="interval" type="number" min={1} max={60} required defaultValue={cfg.interval} /></label>
            <label className="field">处理中值<Input name="pending" required defaultValue={cfg.pending} /></label>
            <label className="field">完成值<Input name="ready" required defaultValue={cfg.ready} /></label>
            <label className="field">结果字段<Input name="result_field" required defaultValue={cfg.result_field} /></label>
            <label className="field">User-Agent 字段<Input name="user_agent_field" defaultValue={cfg.user_agent_field} placeholder="可选" /></label>
          </div>
          <label className="platform-option"><input type="checkbox" name="allow_pending_without_success" defaultChecked={cfg.allow_pending_without_success} />处理中允许缺少成功字段</label>
        </fieldset>
        <fieldset><legend>配额查询</legend>
          <div className="platform-heading"><span>支持配额查询</span><Switch aria-label="支持配额查询" checked={quota} onCheckedChange={next => {
            setSettings({ ...settings, quota: next, mode: !next && mode === 'balance' ? 'none' : mode })
          }} /></div>
          <fieldset className="checkin-fields" hidden={!quota} disabled={!quota}>
            {fields('balance', cfg.balance?.request)}
            <label className="field">配额字段<Input name="balance_field" required defaultValue={cfg.balance?.field ?? 'balance'} /></label>
          </fieldset>
        </fieldset>
        <fieldset><legend>连接测试</legend>
          <NativeSelect name="test_mode" aria-label="连接测试方式" value={mode} onChange={e => setSettings({ ...settings, mode: e.target.value as Rules['test']['mode'] })}>
            <option value="none">关闭</option><option value="balance" disabled={!quota}>复用配额查询</option><option value="custom">自定义接口</option>
          </NativeSelect>
          <fieldset className="checkin-fields" hidden={mode !== 'custom'} disabled={mode !== 'custom'}>
            {fields('health', cfg.test.request)}
            <div className="platform-heading"><span>通过后校验密钥</span><Switch aria-label="通过后校验密钥" checked={verify} onCheckedChange={next => setSettings({ ...settings, verify: next })} /></div>
            <fieldset hidden={!verify} disabled={!verify}>{fields('verify', cfg.test.verify)}</fieldset>
            <small>请使用只读接口。公开健康检查仅确认服务可达。</small>
          </fieldset>
        </fieldset>
        <details className="checkin-rules"><summary>错误码映射</summary><div>
          <label className="field">错误码字段<Input name="error_field" defaultValue={cfg.error_field} placeholder="可选" /></label>
          <PairFields name="errors" title="错误码" values={cfg.errors} placeholder="结果码，如 rate_limit" />
        </div></details>
      </fieldset>
      <footer className="modal-footer">
        {!!error && <div className="min-w-0 basis-full"><Problem text={conflict ? '平台配置或测试结果已更新。重新加载将丢弃本地草稿。'
          : deleted ? '平台已被删除，无法保存当前草稿。' : message(error)} /></div>}
        <Button variant="outline" onClick={close} disabled={busy}>取消</Button>
        {conflict ? <Button type="button" disabled={!reload && !retryRefresh} onClick={reload ?? retryRefresh}>
          {reload ? '重新加载最新配置' : retryRefresh ? '重试读取' : '读取中…'}
        </Button> : !deleted && <Button type="submit" disabled={busy}>{busy ? '保存中…' : '保存平台'}</Button>}
      </footer>
    </form>
  </Modal>
}
