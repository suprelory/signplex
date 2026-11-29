import { useState } from 'react'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Checkbox } from '@/components/ui/checkbox'
import { clock } from './api'
import type { AnyRouterConfig, ResponseRule, Scalar, Sub2APIConfig } from './api'

const defaultSuccess: ResponseRule = { field: 'code', value: 0 }
const text = (form: FormData, field: string) => String(form.get(field) ?? '').trim()

function readScalar(form: FormData, name: string, title: string): Scalar {
  try {
    const value: unknown = JSON.parse(text(form, name))
    if (typeof value === 'boolean' || typeof value === 'string') return value
    if (typeof value === 'number' && Number.isFinite(value) && (!Number.isInteger(value) || Number.isSafeInteger(value))) return value
  } catch { /* Show the field label alongside the expected format. */ }
  throw new Error(title + '应填写 JSON 布尔值、数字或双引号字符串')
}

function readRule(form: FormData, key: string, title: string): ResponseRule {
  const field = text(form, key + '_field')
  return field ? { field, value: readScalar(form, key + '_value', title) } : { field: '' }
}

function statusConfig(form: FormData) {
  return {
    status_path: text(form, 'status_path'),
    status_rule: {
      field: text(form, 'status_field'),
      signed_value: readScalar(form, 'signed_value', '已签值'),
      unsigned_value: readScalar(form, 'unsigned_value', '未签值'),
    },
    status_success: readRule(form, 'status_success', '查询成功匹配值'),
    date_field: text(form, 'date_field'),
    status_reward_field: text(form, 'status_reward_field'),
  }
}

export function anyRouterConfig(form: FormData): AnyRouterConfig {
  return {
    reward_field: text(form, 'reward_field'),
    ...(form.has('query_enabled') ? statusConfig(form) : {}),
  }
}

export function checkinConfig(form: FormData): Sub2APIConfig {
  const duplicate = readRule(form, 'duplicate', '重复签到匹配值')
  return {
    ...statusConfig(form),
    submit_path: text(form, 'submit_path'),
    submit_success: readRule(form, 'submit_success', '提交成功匹配值'),
    duplicate_rule: duplicate.field ? duplicate : undefined,
    reward_field: text(form, 'reward_field'),
    empty_json: form.has('empty_json'),
    turnstile: form.has('turnstile_enabled') ? {
      site_key: text(form, 'turnstile_site_key'),
      page_path: text(form, 'turnstile_page_path'),
      token_location: text(form, 'turnstile_token_location') === 'query' ? 'query' : 'json',
      token_field: text(form, 'turnstile_token_field'),
      action: text(form, 'turnstile_action'),
      cdata: text(form, 'turnstile_cdata'),
    } : undefined,
  }
}

function RuleFields({ title, name, rule }: { title: string; name: string; rule?: ResponseRule }) {
  return (
    <div className="rule-pair">
      <label className="field">{title}字段
        <Input name={name + '_field'} defaultValue={rule?.field} placeholder="留空可跳过" spellCheck={false} />
      </label>
      <label className="field">{title}匹配值
        <Input name={name + '_value'} defaultValue={JSON.stringify(rule?.value) ?? ''} spellCheck={false} />
      </label>
    </div>
  )
}

export function CheckinFields({ config, changed, anyrouter = false }: { config?: Partial<Sub2APIConfig>; changed: () => void; anyrouter?: boolean }) {
  const [enabled, setEnabled] = useState(!!config?.status_path)
  const [turnstile, setTurnstile] = useState(!!config?.turnstile)
  const query = !anyrouter || enabled
  return (
    <fieldset className="checkin-fields" onChange={changed}>
      <legend>签到接口</legend>
      {anyrouter && <label className="check-field">
        <Checkbox name="query_enabled" checked={enabled} onCheckedChange={checked => setEnabled(checked === true)} />
        启用签到状态查询
      </label>}
      {anyrouter && !query && <p className="hint">默认按提交回执确认签到。站点提供每日状态接口时，可开启先查后签。</p>}
      {query && <label className="field">签到状态查询路径（GET）
        <Input name="status_path" required defaultValue={config?.status_path} placeholder="/extensions/attendance/today" spellCheck={false} />
        <small>相对于站点部署目录。查询参数可用 {'{date}'} 传入业务日期。</small>
      </label>}
      {!anyrouter && <label className="field">执行签到路径（POST）
        <Input name="submit_path" required defaultValue={config?.submit_path} placeholder="/extensions/attendance" spellCheck={false} />
      </label>}
      {query && <label className="field">响应状态字段
        <Input name="status_field" required defaultValue={config?.status_rule?.field ?? (anyrouter ? 'data.checked' : 'data.checked_in_today')} placeholder="data.checked" spellCheck={false} />
        <small>按点分隔各层字段。例如响应为 {'{"data":{"checked":true}}'} 时填写 data.checked。</small>
      </label>}
      <label className="field">签到奖励字段（可选）
        <Input name="reward_field" defaultValue={config?.reward_field ?? (anyrouter ? 'data.reward' : '')} placeholder="data.reward" spellCheck={false} />
        <small>从提交回执提取数字或文本，在签到结果和执行记录中显示。</small>
      </label>
      {query && <details className="checkin-rules">
        <summary>响应匹配与可选字段</summary>
        <div>
          <p className="hint">匹配值使用 JSON，例如 true、1 或 "signed"。清空成功条件的字段可跳过该条件。</p>
          <div className="rule-pair">
            <label className="field">已签值<Input name="signed_value" defaultValue={JSON.stringify(config?.status_rule?.signed_value ?? true)} /></label>
            <label className="field">未签值<Input name="unsigned_value" defaultValue={JSON.stringify(config?.status_rule?.unsigned_value ?? false)} /></label>
          </div>
          <RuleFields title="查询成功" name="status_success" rule={config?.status_success ?? (anyrouter ? { field: 'success', value: true } : defaultSuccess)} />
          {!anyrouter && <RuleFields title="提交成功" name="submit_success" rule={config?.submit_success ?? defaultSuccess} />}
          {!anyrouter && <RuleFields title="重复签到" name="duplicate" rule={config?.duplicate_rule} />}
          <label className="field">查询响应日期字段
            <Input name="date_field" defaultValue={config?.date_field} placeholder="data.date" spellCheck={false} />
            <small>字段值应为 YYYY-MM-DD。留空时按站点时区判断当天。</small>
          </label>
          <label className="field">查询响应奖励字段
            <Input name="status_reward_field" defaultValue={config?.status_reward_field} placeholder="data.reward" spellCheck={false} />
            <small>查到已签且缺少提交奖励时，从此字段补录当天奖励。</small>
          </label>
          {!anyrouter && <label className="check-field"><Checkbox name="empty_json" defaultChecked={config?.empty_json} />签到 POST 发送空 JSON 对象 {'{}'}</label>}
        </div>
      </details>}
      {!anyrouter && <details className="checkin-rules" open={turnstile || undefined}>
        <summary>Turnstile 验证</summary>
        <label className="check-field"><Checkbox name="turnstile_enabled" checked={turnstile} onCheckedChange={checked => setTurnstile(checked === true)} />签到接口需要 Turnstile</label>
        {turnstile && <>
          <p className="hint">查询到尚未签到后，调用全局设置中启用的验证平台。按本站接口填写 token 的提交位置和字段。</p>
          <label className="field">Site Key<Input name="turnstile_site_key" required defaultValue={config?.turnstile?.site_key} placeholder="0x4…" spellCheck={false} /></label>
          <label className="field">验证页面路径<Input name="turnstile_page_path" defaultValue={config?.turnstile?.page_path} placeholder="留空使用站点首页，例如 /checkin" /></label>
          <div className="rule-pair">
            <label className="field">token 提交位置<NativeSelect name="turnstile_token_location" defaultValue={config?.turnstile?.token_location ?? 'json'}><option value="json">JSON 请求体</option><option value="query">URL 查询参数</option></NativeSelect></label>
            <label className="field">token 字段名<Input name="turnstile_token_field" required defaultValue={config?.turnstile?.token_field ?? 'turnstile_token'} spellCheck={false} /></label>
          </div>
          <div className="rule-pair">
            <label className="field">action（可选）<Input name="turnstile_action" defaultValue={config?.turnstile?.action} /></label>
            <label className="field">cData（可选）<Input name="turnstile_cdata" defaultValue={config?.turnstile?.cdata} /></label>
          </div>
        </>}
      </details>}
    </fieldset>
  )
}

export function PanelCredentials({ rotate, zone }: { rotate: boolean; zone: string }) {
  const [expires, setExpires] = useState('')
  const ms = Number(expires)
  return (
    <>
      <label className="field">访问令牌（auth_token）
        <Input type="password" required maxLength={8192} name="auth_token" autoComplete="new-password" spellCheck={false} />
      </label>
      <label className="field">刷新令牌（refresh_token）
        <Input type="password" name="refresh_token" maxLength={8192} autoComplete="new-password" spellCheck={false} />
        <small>{rotate ? '整组替换当前凭据。留空将改为手动续期。' : '填写同一次登录的刷新令牌，可自动续期。'}</small>
      </label>
      <label className="field">到期时间（token_expires_at）
        <Input name="token_expires_at" inputMode="numeric" pattern="[0-9]{13,15}" value={expires} onChange={event => setExpires(event.target.value)} placeholder="Unix 毫秒时间戳，可选" />
        <small>{ms >= 1e12 && ms <= 253402300799999 ? clock(ms / 1000, zone, 'full') + ' · ' + zone : '填入后可提前刷新。留空时，收到 401 后尝试刷新。'}</small>
      </label>
    </>
  )
}
