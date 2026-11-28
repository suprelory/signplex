import { useState } from 'react'
import { clock } from './api'
import type { ResponseRule, Scalar, Sub2APIConfig } from './api'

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

export function checkinConfig(form: FormData): Sub2APIConfig {
  const duplicate = readRule(form, 'duplicate', '重复签到匹配值')
  return {
    status_path: text(form, 'status_path'),
    submit_path: text(form, 'submit_path'),
    status_rule: {
      field: text(form, 'status_field'),
      signed_value: readScalar(form, 'signed_value', '已签值'),
      unsigned_value: readScalar(form, 'unsigned_value', '未签值'),
    },
    status_success: readRule(form, 'status_success', '查询成功匹配值'),
    submit_success: readRule(form, 'submit_success', '提交成功匹配值'),
    duplicate_rule: duplicate.field ? duplicate : undefined,
    date_field: text(form, 'date_field'),
    reward_field: text(form, 'reward_field'),
    status_reward_field: text(form, 'status_reward_field'),
    empty_json: form.has('empty_json'),
  }
}

function RuleFields({ title, name, rule }: { title: string; name: string; rule?: ResponseRule }) {
  return (
    <div className="rule-pair">
      <label className="field">{title}字段
        <input name={name + '_field'} defaultValue={rule?.field} placeholder="留空可跳过" spellCheck={false} />
      </label>
      <label className="field">{title}匹配值
        <input name={name + '_value'} defaultValue={JSON.stringify(rule?.value) ?? ''} spellCheck={false} />
      </label>
    </div>
  )
}

export function CheckinFields({ config, changed }: { config?: Sub2APIConfig; changed: () => void }) {
  return (
    <fieldset className="checkin-fields" onChange={changed}>
      <legend>签到接口</legend>
      <label className="field">签到状态查询路径（GET）
        <input name="status_path" required defaultValue={config?.status_path} placeholder="/extensions/attendance/today" spellCheck={false} />
        <small>相对于站点部署目录。查询参数可用 {'{date}'} 传入业务日期。</small>
      </label>
      <label className="field">执行签到路径（POST）
        <input name="submit_path" required defaultValue={config?.submit_path} placeholder="/extensions/attendance" spellCheck={false} />
      </label>
      <label className="field">响应状态字段
        <input name="status_field" required defaultValue={config?.status_rule.field ?? 'data.checked_in_today'} placeholder="data.checked" spellCheck={false} />
        <small>按点分隔各层字段。例如响应为 {'{"data":{"checked":true}}'} 时填写 data.checked。</small>
      </label>
      <label className="field">签到奖励字段（可选）
        <input name="reward_field" defaultValue={config?.reward_field} placeholder="data.reward" spellCheck={false} />
        <small>从提交回执提取数字或文本，在签到结果和执行记录中显示。</small>
      </label>
      <details className="checkin-rules">
        <summary>响应匹配与可选字段</summary>
        <div>
          <p className="hint">匹配值使用 JSON，例如 true、1 或 "signed"。清空成功条件的字段可跳过该条件。</p>
          <div className="rule-pair">
            <label className="field">已签值<input name="signed_value" defaultValue={JSON.stringify(config?.status_rule.signed_value ?? true)} /></label>
            <label className="field">未签值<input name="unsigned_value" defaultValue={JSON.stringify(config?.status_rule.unsigned_value ?? false)} /></label>
          </div>
          <RuleFields title="查询成功" name="status_success" rule={config?.status_success ?? defaultSuccess} />
          <RuleFields title="提交成功" name="submit_success" rule={config?.submit_success ?? defaultSuccess} />
          <RuleFields title="重复签到" name="duplicate" rule={config?.duplicate_rule} />
          <label className="field">查询响应日期字段
            <input name="date_field" defaultValue={config?.date_field} placeholder="data.date" spellCheck={false} />
            <small>字段值应为 YYYY-MM-DD。留空时按站点时区判断当天。</small>
          </label>
          <label className="field">查询响应奖励字段
            <input name="status_reward_field" defaultValue={config?.status_reward_field} placeholder="data.reward" spellCheck={false} />
            <small>查到已签且缺少提交奖励时，从此字段补录当天奖励。</small>
          </label>
          <label className="check-field"><input name="empty_json" type="checkbox" defaultChecked={config?.empty_json} />签到 POST 发送空 JSON 对象 {'{}'}</label>
        </div>
      </details>
    </fieldset>
  )
}

export function PanelCredentials({ rotate, zone }: { rotate: boolean; zone: string }) {
  const [expires, setExpires] = useState('')
  const ms = Number(expires)
  return (
    <>
      <label className="field">访问令牌（auth_token）
        <input type="password" required maxLength={8192} name="auth_token" autoComplete="new-password" spellCheck={false} />
      </label>
      <label className="field">刷新令牌（refresh_token）
        <input type="password" name="refresh_token" maxLength={8192} autoComplete="new-password" spellCheck={false} />
        <small>{rotate ? '整组替换当前凭据。留空将改为手动续期。' : '填写同一次登录的刷新令牌，可自动续期。'}</small>
      </label>
      <label className="field">到期时间（token_expires_at）
        <input name="token_expires_at" inputMode="numeric" pattern="[0-9]{13,15}" value={expires} onChange={event => setExpires(event.target.value)} placeholder="Unix 毫秒时间戳，可选" />
        <small>{ms >= 1e12 && ms <= 253402300799999 ? clock(ms / 1000, zone, 'full') + ' · ' + zone : '填入后可提前刷新。留空时，收到 401 后尝试刷新。'}</small>
      </label>
    </>
  )
}
