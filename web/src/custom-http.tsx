import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Textarea } from '@/components/ui/textarea'
import { NativeSelect } from '@/components/ui/native-select'
import { Checkbox } from '@/components/ui/checkbox'
import { PairFields, RuleFields } from '@/components/http-fields'
import type { AmountFormat, CustomHTTPConfig, HTTPRequestConfig, ResponseRule } from './api'
import { pairs, readObject, rule, scalar, text } from '@/lib/http-form'

const exampleRule: ResponseRule = { field: 'success', value: true }

function request(f: FormData, key: string, submit: boolean): HTTPRequestConfig {
  const method = submit && text(f, key + '_method') === 'POST' ? 'POST' : 'GET'
  const body = method === 'GET' ? 'none' : text(f, key + '_body') || 'none'
  const result: HTTPRequestConfig = { method, path: text(f, key + '_path'), headers: pairs(f, key + '_headers'), query: pairs(f, key + '_query'), body_type: body as HTTPRequestConfig['body_type'] }
  if (body === 'form') result.form = pairs(f, key + '_form')
  if (body === 'json') result.json = readObject(text(f, key + '_json'), '签到请求体')
  return result
}
function amount(f: FormData, key: string): AmountFormat {
  const unit = text(f, key + '_unit') as AmountFormat['unit']
  return { unit, ...(unit === 'quota' ? { quota_per_usd: text(f, key + '_rate') } : {}) }
}
export function customHTTPConfig(f: FormData): CustomHTTPConfig {
  const names = f.getAll('custom_credential_name').map(String)
  const labels = f.getAll('custom_credential_label').map(String)
  const required = f.getAll('custom_credential_required').map(String)
  const result: CustomHTTPConfig = {
    credential_fields: names.map((name, i) => ({ name: name.trim(), label: labels[i].trim(), required: required[i] === 'true' })),
    headers: pairs(f, 'custom_headers'),
    submit: { request: request(f, 'custom_submit', true), success: rule(f, 'custom_submit_success', true)!, duplicate: rule(f, 'custom_duplicate'), date_field: text(f, 'custom_submit_date'), reward_field: text(f, 'custom_submit_reward') },
    reward: amount(f, 'custom_reward'),
  }
  if (f.has('custom_status_enabled')) result.status = {
    request: request(f, 'custom_status', false), success: rule(f, 'custom_status_success'),
    rule: { field: text(f, 'custom_status_field'), signed_value: scalar(f, 'custom_signed'), unsigned_value: scalar(f, 'custom_unsigned') },
    date_field: text(f, 'custom_status_date'), reward_field: text(f, 'custom_status_reward'),
  }
  if (f.has('custom_balance_enabled')) result.balance = {
    request: request(f, 'custom_balance', false), success: rule(f, 'custom_balance_success', true)!, field: text(f, 'custom_balance_field'), ...amount(f, 'custom_balance'),
  }
  if (f.has('custom_turnstile_enabled')) result.turnstile = {
    site_key: text(f, 'custom_sitekey'), page_path: text(f, 'custom_page'),
    token_location: text(f, 'custom_token_location') as 'query' | 'json' | 'form', token_field: text(f, 'custom_token_field'),
    action: text(f, 'custom_action'), cdata: text(f, 'custom_cdata'),
  }
  return result
}

function RequestFields({ name, value, submit = false }: { name: string; value?: HTTPRequestConfig; submit?: boolean }) {
  const [method, setMethod] = useState(value?.method ?? (submit ? 'POST' : 'GET'))
  const [body, setBody] = useState(value?.body_type ?? 'none')
  return <>
    {submit && <label className="field">请求方法<NativeSelect name={name + '_method'} value={method} onChange={e => setMethod(e.target.value as 'GET' | 'POST')}><option>POST</option><option>GET</option></NativeSelect></label>}
    <label className="field">{submit ? '签到接口路径' : '查询路径（GET）'}<Input name={name + '_path'} required defaultValue={value?.path} placeholder={submit ? '/api/checkin' : '/api/checkin/status'} spellCheck={false} /><small>相对站点目录，不含查询参数。</small></label>
    <details className="checkin-rules" open={!!(Object.keys(value?.query ?? {}).length || Object.keys(value?.headers ?? {}).length)}>
      <summary>查询参数与请求头</summary>
      <div>
        <PairFields title="查询参数" name={name + '_query'} values={value?.query} />
        <PairFields title="接口请求头" name={name + '_headers'} values={value?.headers} />
      </div>
    </details>
    {submit && method === 'POST' && <>
      <label className="field">请求体<NativeSelect name={name + '_body'} value={body} onChange={e => setBody(e.target.value as 'none' | 'json' | 'form')}><option value="none">无请求体</option><option value="json">JSON</option><option value="form">表单</option></NativeSelect></label>
      {body === 'json' && <label className="field">JSON 对象<Textarea name={name + '_json'} rows={5} required spellCheck={false} defaultValue={JSON.stringify(value?.json ?? {}, null, 2)} /><small>凭据变量和大整数 ID 请用字符串。</small></label>}
      {body === 'form' && <PairFields title="表单字段" name={name + '_form'} values={value?.form} />}
    </>}
  </>
}
function AmountFields({ name, value, raw = false }: { name: string; value?: AmountFormat; raw?: boolean }) {
  const [unit, setUnit] = useState(value?.unit ?? (raw ? 'raw' : 'usd'))
  return <div className="rule-pair"><label className="field">{raw ? '奖励单位' : '余额单位'}<NativeSelect name={name + '_unit'} value={unit} onChange={e => setUnit(e.target.value as AmountFormat['unit'])}>{raw && <option value="raw">原值（数字或文本）</option>}<option value="usd">USD</option><option value="quota">quota 换算为 USD</option></NativeSelect></label>
    {unit === 'quota' && <label className="field">每美元 quota 数<Input name={name + '_rate'} required inputMode="decimal" defaultValue={value?.quota_per_usd} placeholder="500000" /></label>}
  </div>
}

const presets: Record<string, { fields: CustomHTTPConfig['credential_fields']; headers: Record<string, string> }> = {
  cookie: { fields: [{ name: 'cookie', label: 'Cookie', required: true }], headers: { Cookie: '{{credentials.cookie}}' } },
  bearer: { fields: [{ name: 'token', label: 'Bearer Token', required: true }], headers: { Authorization: 'Bearer {{credentials.token}}' } },
  api_key: { fields: [{ name: 'api_key', label: 'API Key', required: true }], headers: { 'X-API-Key': '{{credentials.api_key}}' } },
  csrf: { fields: [{ name: 'cookie', label: 'Cookie', required: true }, { name: 'csrf_token', label: 'CSRF Token', required: true }], headers: { Cookie: '{{credentials.cookie}}', 'X-CSRF-Token': '{{credentials.csrf_token}}' } },
}
export function CustomHTTPFields({ config }: { config?: CustomHTTPConfig }) {
  const [fields, setFields] = useState(config?.credential_fields ?? presets.cookie.fields)
  const [headers, setHeaders] = useState(config ? config.headers : presets.cookie.headers)
  const [headerRevision, setHeaderRevision] = useState(0)
  const [status, setStatus] = useState(config ? !!config.status : true)
  const [balance, setBalance] = useState(!!config?.balance)
  const [turnstile, setTurnstile] = useState(!!config?.turnstile)
  return <div className="custom-http-fields">
    <fieldset><legend>账号凭据模板</legend>
      <label className="field">应用常用模板<NativeSelect value="" onChange={e => { const preset = presets[e.target.value]; if (preset) { setFields(preset.fields); setHeaders(preset.headers); setHeaderRevision(n => n + 1) } }}><option value="">选择后替换凭据字段和公共请求头</option><option value="cookie">Cookie</option><option value="bearer">Bearer Token</option><option value="api_key">API Key</option><option value="csrf">Cookie + CSRF Token</option></NativeSelect></label>
      <p className="hint">凭据在添加账号时填写。模板变量为 {'{{credentials.字段名}}'} 和 {'{{date}}'}。</p>
      {fields.map((field, i) => <div className="custom-credential" key={i}>
        <label className="field">字段名<Input name="custom_credential_name" required pattern="[A-Za-z_][A-Za-z0-9_]{0,63}" value={field.name} onChange={e => setFields(fields.map((f, index) => index === i ? { ...f, name: e.target.value } : f))} spellCheck={false} /></label>
        <label className="field">显示名称<Input name="custom_credential_label" value={field.label ?? ''} onChange={e => setFields(fields.map((f, index) => index === i ? { ...f, label: e.target.value } : f))} /></label>
        <label className="field">是否必填<NativeSelect name="custom_credential_required" value={String(field.required)} onChange={e => setFields(fields.map((f, index) => index === i ? { ...f, required: e.target.value === 'true' } : f))}><option value="true">必填</option><option value="false">可选</option></NativeSelect></label>
        <Button type="button" variant="ghost" size="inline" onClick={() => setFields(fields.filter((_, index) => index !== i))}>移除</Button>
      </div>)}
      <Button type="button" variant="ghost" size="inline" onClick={() => setFields([...fields, { name: '', label: '', required: true }])}>添加凭据字段</Button>
      <PairFields key={headerRevision} title="公共请求头" name="custom_headers" values={headers} />
    </fieldset>
    <fieldset><legend>签到状态查询</legend>
      <label className="check-field"><Checkbox name="custom_status_enabled" checked={status} onCheckedChange={checked => setStatus(checked === true)} />先查询签到状态</label>
      {status ? <>
        <RequestFields name="custom_status" value={config?.status?.request} />
        <RuleFields name="custom_status_success" title="查询成功" value={config?.status?.success ?? (!config ? exampleRule : undefined)} />
        <label className="field">状态字段<Input name="custom_status_field" required defaultValue={config?.status?.rule.field ?? 'data.checked'} /></label>
        <div className="rule-pair"><label className="field">已签值<Input name="custom_signed" required defaultValue={JSON.stringify(config?.status?.rule.signed_value ?? true)} /></label><label className="field">未签值<Input name="custom_unsigned" required defaultValue={JSON.stringify(config?.status?.rule.unsigned_value ?? false)} /></label></div>
        <details className="checkin-rules" open={!!(config?.status?.date_field || config?.status?.reward_field)}>
          <summary>日期与奖励</summary>
          <div>
            <label className="field">日期字段（可选）<Input name="custom_status_date" defaultValue={config?.status?.date_field} placeholder="data.date" /><small>YYYY-MM-DD，留空仅查询当天。</small></label>
            <label className="field">查询奖励字段（可选）<Input name="custom_status_reward" defaultValue={config?.status?.reward_field} placeholder="data.reward_today" /></label>
          </div>
        </details>
      </> : <p className="hint">仅凭回执确认，重试会再次提交。测试连接仅检查本地配置。</p>}
    </fieldset>
    <fieldset><legend>执行签到</legend>
      <RequestFields name="custom_submit" submit value={config?.submit.request} />
      <RuleFields name="custom_submit_success" title="签到成功" required value={config?.submit.success ?? exampleRule} />
      <details className="checkin-rules" open={!!(config?.submit.duplicate || config?.submit.date_field || config?.submit.reward_field)}>
        <summary>重复签到、日期与奖励</summary>
        <div>
          <RuleFields name="custom_duplicate" title="重复签到" value={config?.submit.duplicate} />
          <label className="field">回执日期字段（可选）<Input name="custom_submit_date" defaultValue={config?.submit.date_field} placeholder="data.date" /></label>
          <label className="field">签到奖励字段（可选）<Input name="custom_submit_reward" defaultValue={config?.submit.reward_field} placeholder="data.reward" /></label>
          <AmountFields name="custom_reward" value={config?.reward} raw />
        </div>
      </details>
    </fieldset>
    <fieldset><legend>余额查询</legend><label className="check-field"><Checkbox name="custom_balance_enabled" checked={balance} onCheckedChange={checked => setBalance(checked === true)} />签到成功后刷新余额</label>
      {balance && <><RequestFields name="custom_balance" value={config?.balance?.request} /><RuleFields name="custom_balance_success" title="查询成功" required value={config?.balance?.success ?? exampleRule} /><label className="field">余额字段<Input name="custom_balance_field" required defaultValue={config?.balance?.field ?? 'data.balance'} /></label><AmountFields name="custom_balance" value={config?.balance} /></>}
    </fieldset>
    <fieldset><legend>Turnstile 验证</legend><label className="check-field"><Checkbox name="custom_turnstile_enabled" checked={turnstile} onCheckedChange={checked => setTurnstile(checked === true)} />提交签到前获取验证结果</label>
      {turnstile && <>
        <p className="hint">使用全局设置中已启用的平台。</p>
        <label className="field">Site Key<Input name="custom_sitekey" required defaultValue={config?.turnstile?.site_key} /></label>
        <label className="field">验证页面路径<Input name="custom_page" defaultValue={config?.turnstile?.page_path} placeholder="留空使用站点首页" /></label>
        <div className="rule-pair"><label className="field">token 位置<NativeSelect name="custom_token_location" defaultValue={config?.turnstile?.token_location ?? 'query'}><option value="query">查询参数</option><option value="json">JSON 请求体</option><option value="form">表单</option></NativeSelect></label><label className="field">token 字段名<Input name="custom_token_field" required defaultValue={config?.turnstile?.token_field ?? 'turnstile_token'} /></label></div>
        <div className="rule-pair"><label className="field">action（可选）<Input name="custom_action" defaultValue={config?.turnstile?.action} /></label><label className="field">cData（可选）<Input name="custom_cdata" defaultValue={config?.turnstile?.cdata} /></label></div>
      </>}
    </fieldset>
  </div>
}

export function CustomHTTPCredentials({ config, configured }: { config: CustomHTTPConfig; configured?: string[] }) {
  return <>
    {config.credential_fields.map(field => <label className="field" key={field.name}>{field.label || field.name}{!field.required && '（可选）'}
      <Input name={'custom_value_' + field.name} required={field.required} type="password" autoComplete="new-password" maxLength={16384} spellCheck={false} placeholder={configured?.includes(field.name) ? '已配置，更新时请重新填写' : undefined} />
    </label>)}
    <p className="hint">凭据加密保存，过期需手动更换。更新会替换整组凭据。</p>
  </>
}
