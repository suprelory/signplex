import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { KeyRound } from 'lucide-react'
import { accountPath, api, APIError, clock, dailyTime, planLabel, siteKindLabels, sitePath } from './api'
import type { Account, Site, SiteView } from './api'
import { Modal } from './ui'
import { FormEnd, useSave } from '@/components/form'
import { PasswordInput } from '@/components/password-input'
import { TimeZoneSelect } from '@/components/timezone-select'
import { cronSummary } from '@/lib/cron'
import { useProxies } from '@/stores/workspace'
import { CheckinFields, checkinConfig, PanelCredentials } from './sub2api'
import { customHTTPConfig, CustomHTTPCredentials, CustomHTTPFields } from './custom-http'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { Checkbox } from '@/components/ui/checkbox'

type Saved = (text: string, newSite?: string) => void

function browserTimezone() {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || ''
  } catch {
    return ''
  }
}

type SchedulePreview = { next_at: number; random_delay_minutes: number }

function CronPreview({ cron, zone, delay }: { cron: string; zone: string; delay: number }) {
  const [preview, setPreview] = useState<SchedulePreview | string>()
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    const timer = setTimeout(async () => {
      try {
        const input = { cron, timezone: zone, random_delay_minutes: delay }
        const result = await api<SchedulePreview>('/schedule/preview', 'POST', input, signal)
        if (!Number.isSafeInteger(result?.next_at) || result.random_delay_minutes !== delay) {
          throw new Error('Invalid schedule preview')
        }
        if (!signal.aborted) setPreview(result)
      } catch (error) {
        if (signal.aborted) return
        setPreview(error instanceof APIError && error.status === 400
          ? error.message : '预览暂不可用，保存时将重新校验')
      }
    }, 250)
    return () => {
      clearTimeout(timer)
      controller.abort()
    }
  }, [cron, zone, delay])

  return (
    <div className={typeof preview === 'string' ? 'cron-preview is-invalid' : 'cron-preview'} aria-live="polite">
      {typeof preview === 'object' ? (
        <>
          <strong>{cronSummary(cron)}</strong>
          <span>
            下次预计执行：{clock(preview.next_at, zone, 'full')}
            {preview.random_delay_minutes > 0 && ' 至 ' + clock(preview.next_at + preview.random_delay_minutes * 60, zone, 'full')}
            {' · '}{zone}
          </span>
        </>
      ) : <strong>{preview ?? '正在预览…'}</strong>}
    </div>
  )
}

function PlanField({
  value,
  change,
  inherited,
  delayMinutes = 0,
  zone = 'UTC',
}: {
  value: string
  change: (expr: string) => void
  inherited?: string
  delayMinutes?: number
  zone?: string
}) {
  const [mode, setMode] = useState(!value && inherited ? 'inherit' : dailyTime(value) ? 'daily' : 'cron')
  const [time, setTime] = useState(dailyTime(value) || '08:00')
  const [custom, setCustom] = useState(value || inherited || '0 8 * * *')
  function expression(t: string) {
    const [h, m] = t.split(':')
    return t ? Number(m) + ' ' + Number(h) + ' * * *' : ''
  }
  return (
    <fieldset>
      <legend>{inherited ? '账号签到计划' : '默认签到计划'}</legend>
      <div className="segments">
        {(inherited
          ? [
              ['inherit', '继承站点'],
              ['daily', '每天'],
              ['cron', 'Cron'],
            ]
          : [
              ['daily', '每天'],
              ['cron', 'Cron'],
            ]
        ).map(([key, text]) => (
          <Button
            type="button"
            key={key}
            aria-pressed={mode === key}
            variant={mode === key ? 'outline' : 'ghost'}
            size="sm"
            className="flex-1"
            onClick={() => {
              setMode(key)
              change(key === 'inherit' ? '' : key === 'daily' ? expression(time) : custom)
            }}
          >
            {text}
          </Button>
        ))}
      </div>
      {mode === 'inherit' ? (
        <p className="hint">随站点计划执行 · {planLabel(inherited!)}</p>
      ) : mode === 'daily' ? (
        <label className="inline-field">
          执行时间
          <Input
            type="time"
            required
            value={time}
            onChange={(e) => {
              setTime(e.target.value)
              change(expression(e.target.value))
            }}
          />
        </label>
      ) : (
        <div className="field">
          <label className="field">
            Cron 表达式
            <Input
              className="font-mono"
              required
              value={custom}
              onChange={(e) => {
                setCustom(e.target.value)
                change(e.target.value)
              }}
            />
            <small>分　时　日　月　星期</small>
          </label>
          {custom.trim() && zone && Number.isInteger(delayMinutes) && (
            <CronPreview key={JSON.stringify([custom, zone, delayMinutes])} cron={custom} zone={zone} delay={delayMinutes} />
          )}
        </div>
      )}
      {inherited && mode !== 'cron' && delayMinutes > 0 && <p className="hint">本站自动签到会随机延迟 0–{delayMinutes} 分钟。</p>}
    </fieldset>
  )
}

function ProxySelect({ value, site }: { value?: string; site?: SiteView }) {
  const proxies = useProxies()
  const inherited = proxies.find(p => p.proxy_id === site?.proxy_id)?.name ?? '默认网络'
  return (
    <label className="field">
      代理配置
      <NativeSelect name="proxy_id" defaultValue={value || ''}>
        <option value="">{site ? '继承站点 · ' + inherited : '默认网络'}</option>
        {proxies.map(proxy => <option key={proxy.proxy_id} value={proxy.proxy_id}>{proxy.name}</option>)}
      </NativeSelect>
      {!proxies.length && <small>可在「全局设置」中添加代理。</small>}
    </label>
  )
}

export function SiteEditor({
  site,
  close,
  saved,
}: {
  site?: SiteView
  close: () => void
  saved: Saved
}) {
  const form = useSave(close, site ? sitePath(site) : 'new-site')
  const [url, setURL] = useState(site?.base_url || '')
  const [kind, setKind] = useState<Site['kind']>(site?.kind ?? 'new-api')
  const [rulesChanged, setRulesChanged] = useState(false)
  const [cron, setCron] = useState(site?.default_cron ?? '0 8 * * *')
  const [zone, setZone] = useState(site?.timezone ?? 'Asia/Shanghai')
  const [delay, setDelay] = useState(String(site?.random_delay_minutes ?? 0))
  const [localZone] = useState(browserTimezone)
  const hasAccounts = !!site?.accounts.length
  const baseURL = url.trim()
  const addressChanged = baseURL !== site?.base_url
  function submit(e: FormEvent<HTMLFormElement>) {
    const fields = new FormData(e.currentTarget)
    void form.submit(e, async () => {
      const data = {
        kind,
        ...(kind === 'sub2api' && (rulesChanged || !site?.sub2api) ? { sub2api: checkinConfig(fields) } : {}),
        ...(kind === 'custom-http' ? { custom_http: customHTTPConfig(fields) } : {}),
        name: fields.get('name'),
        timezone: zone.trim(),
        default_cron: cron,
        random_delay_minutes: Number(delay),
        ...(fields.get('proxy_id') !== (site?.proxy_id ?? '') ? { proxy_id: fields.get('proxy_id') } : {}),
        ...(addressChanged ? { base_url: baseURL } : {}),
        allow_http: fields.has('allow'),
      }
      const result = await api<Site>(site ? sitePath(site) : '/sites', site ? 'PATCH' : 'POST', data)
      saved(site ? '站点设置已保存' : '站点已创建，可以添加账号', site ? undefined : result.site_id)
    })
  }
  return (
    <Modal title={site ? '编辑站点' : '添加站点'} close={form.close} busy={form.busy} variant={kind === 'sub2api' || kind === 'custom-http' ? 'drawer' : 'modal'}>
      <form onSubmit={submit}>
        <div className="form-body">
          <div className="field">
            <label htmlFor="site-kind">站点类型</label>
            <NativeSelect id="site-kind" aria-describedby="site-kind-hint" autoFocus={!hasAccounts} value={kind} disabled={hasAccounts} onChange={e => setKind(e.target.value as Site['kind'])}>
              {Object.entries(siteKindLabels).map(([value, name]) => (
                <option key={value} value={value}>{name}</option>
              ))}
            </NativeSelect>
            <small id="site-kind-hint">{{ 'new-api': '使用标准 New API 签到接口。', sub2api: '按二开站点配置查询与提交规则。', anyrouter: '使用 Access Token 和站点用户 ID。', agentrouter: '通过账号登录领取当日额度。', 'custom-http': '配置 HTTP 请求、凭据字段与签到回执。' }[kind]}</small>
          </div>
          <label className="field">
            站点名称
            <Input
              name="name"
              required
              maxLength={120}
              defaultValue={site?.name}
              placeholder="例如：我的主站"
              autoFocus={hasAccounts}
            />
          </label>
          <div className="field">
            <label htmlFor="site-url">站点地址</label>
            <Input
              id="site-url"
              type="url"
              required
              value={url}
              aria-describedby={hasAccounts && addressChanged ? 'site-url-hint' : undefined}
              onChange={(e) => setURL(e.target.value)}
              placeholder="https://example.com"
            />
            {hasAccounts && addressChanged && (
              <small id="site-url-hint" role="status">
                本站的 {site.accounts.length} 个账号都将向新地址发送凭据，请确认新地址属于原站点。
                {kind === 'agentrouter' && '旧会话将清除，下次签到时重新登录。'}
              </small>
            )}
          </div>
          {addressChanged && baseURL.toLowerCase().startsWith('http://') && (
            <label className="check-field">
              <Checkbox key={baseURL} name="allow" required />
              允许通过明文 HTTP 发送账号凭据
            </label>
          )}
          {kind === 'sub2api' && <CheckinFields config={site?.sub2api} changed={() => setRulesChanged(true)} />}
          {kind === 'custom-http' && <CustomHTTPFields config={site?.custom_http} />}
          <div className="field">
            <div className="field-head">
              <label htmlFor="site-zone">站点时区</label>
              {localZone && localZone !== zone && (
                <Button type="button" variant="link" size="inline" onClick={() => setZone(localZone)}>
                  使用当前时区（{localZone}）
                </Button>
              )}
            </div>
            <TimeZoneSelect id="site-zone" name="zone" required value={zone} onChange={setZone} />
            <small>签到计划和业务日期均按此时区计算。{kind === 'new-api' && '请与 New API 服务器的换日时间保持一致。'}</small>
          </div>
          <ProxySelect value={site?.proxy_id} />
          <PlanField value={cron} change={setCron} zone={zone.trim()} delayMinutes={delay === '' ? NaN : Number(delay)} />
          <label className="field">
            随机延迟窗口（分钟）
            <Input
              type="number"
              name="random_delay_minutes"
              required
              min={0}
              step={1}
              value={delay}
              onChange={e => setDelay(e.target.value)}
            />
            <small>填 0 按原计划执行。例如 08:20 设置 20 分钟，每个账号会独立排在 08:20 至 08:40。</small>
          </label>
        </div>
        <FormEnd {...form} action={site ? '保存设置' : '创建站点'} />
      </form>
    </Modal>
  )
}

function TokenField({ rotate = false, anyRouter = false }: { rotate?: boolean; anyRouter?: boolean }) {
  return (
    <label className="field">
      {anyRouter ? (rotate ? '新的访问令牌（Access Token）' : '访问令牌（Access Token）') : (rotate ? '新的控制台访问令牌' : '控制台访问令牌')}
      <span className="input-icon">
        <KeyRound size={16} />
        <PasswordInput
          className="pl-9"
          name={anyRouter ? 'access_token' : 'token'}
          required
          maxLength={8192}
          autoComplete="new-password"
          spellCheck={false}
          placeholder={anyRouter ? '输入个人设置中的 Access Token' : '输入 PAT 或旧版 access_token'}
        />
      </span>
      <small>{anyRouter ? '使用站点个人设置中生成的 Access Token。' : '使用带权限范围的 PAT 时，签到需要 wallet:read 和 wallet:write，余额查询需要 profile:read。'}</small>
    </label>
  )
}

export function AccountEditor({
  site,
  account,
  rotate,
  close,
  saved,
}: {
  site: SiteView
  account?: Account
  rotate: boolean
  close: () => void
  saved: Saved
}) {
  const form = useSave(close, account ? accountPath(site, account) : sitePath(site))
  const [cron, setCron] = useState(account?.cron_override ?? '')
  const panel = site.kind === 'sub2api'
  const anyRouter = site.kind === 'anyrouter'
  const agent = site.kind === 'agentrouter'
  const custom = site.kind === 'custom-http'
  function submit(e: FormEvent<HTMLFormElement>) {
    const fields = new FormData(e.currentTarget)
    void form.submit(e, async () => {
      const credentials = custom ? {
        custom_credentials: Object.fromEntries((site.custom_http?.credential_fields ?? []).map(field => [field.name, String(fields.get('custom_value_' + field.name) ?? '')])),
      } : agent ? {
        username: fields.get('username') || undefined,
        password: fields.get('password'),
      } : panel ? {
        auth_token: fields.get('auth_token'),
        refresh_token: fields.get('refresh_token') || undefined,
        token_expires_at: fields.get('token_expires_at') || undefined,
      } : anyRouter ? {
        access_token: fields.get('access_token'),
        remote_user_id: fields.get('remote_user_id'),
      } : { token: fields.get('token') }
      if (rotate && account) {
        await api(accountPath(site, account) + '/credential', 'PUT', credentials)
        saved('账号凭据已更新')
      } else {
        const path = account ? accountPath(site, account) : sitePath(site) + '/accounts'
        const remoteUserID = fields.get('remote_user_id') as string
        await api(path, account ? 'PATCH' : 'POST', {
          name: fields.get('name'),
          cron_override: cron,
          ...(fields.get('proxy_id') !== (account?.proxy_id ?? '') ? { proxy_id: fields.get('proxy_id') } : {}),
          ...(!agent && !panel && !custom && remoteUserID !== (account?.remote_user_id ?? '') ? { remote_user_id: remoteUserID || null } : {}),
          ...(!account ? credentials : {}),
        })
        saved(account ? '账号设置已保存' : '账号已添加')
      }
    })
  }
  return (
    <Modal
      title={rotate ? '更换凭据' : account ? '编辑账号' : '添加账号'}
      sub={site.name + (account ? ' / ' + account.name : '')}
      close={form.close} busy={form.busy}
    >
      <form onSubmit={submit}>
        <div className="form-body">
          {!rotate && (
            <label className="field">
              账号名称
              <Input
                name="name"
                required
                maxLength={120}
                defaultValue={account?.name}
                placeholder="例如：工作账号"
                autoFocus
              />
            </label>
          )}
          {(!account || rotate) && (custom && site.custom_http ? <CustomHTTPCredentials config={site.custom_http} configured={account?.custom_credential_fields} /> : agent ? (
            <>
              <label className="field">用户名或邮箱{rotate ? '（可选）' : ''}
                <Input name="username" required={!rotate} autoComplete="off" spellCheck={false} />
                {rotate && <small>留空沿用原登录名。</small>}
              </label>
              <label className="field">{rotate ? '新密码' : '登录密码'}
                <PasswordInput name="password" required autoComplete="new-password" />
                <small>签到任务使用此密码登录站点。保存后可手动运行首次签到。</small>
              </label>
            </>
          ) : anyRouter ? <TokenField rotate={rotate} anyRouter /> : panel ? <PanelCredentials rotate={rotate} zone={site.timezone} /> : <TokenField rotate={rotate} />)}
          {!rotate && <ProxySelect value={account?.proxy_id} site={site} />}
          {(!rotate || anyRouter) && !panel && !agent && !custom && (
            <label className="field">
              {anyRouter ? '站点用户 ID（New-Api-User）' : '站点用户 ID（可选）'}
              <Input
                name="remote_user_id"
                required={anyRouter}
                inputMode="numeric"
                pattern="[1-9][0-9]*"
                maxLength={19}
                defaultValue={account?.remote_user_id}
                title="请输入正整数"
              />
              <small>{anyRouter ? '必填。填写此凭据所属账号的数字用户 ID，可从站点请求的 New-Api-User 请求头中获取。' : '旧版站点提示缺少 New-Api-User 时，填写此账号在该站点的数字用户 ID。'}</small>
            </label>
          )}
          {rotate ? (
            <p className="hint">
              请使用同一远端账号的{custom ? '静态凭据' : agent ? '登录凭据' : anyRouter ? '凭据和用户 ID' : '访问令牌'}。保存后凭据版本将从 v{account?.credential_version} 更新为 v
              {(account?.credential_version ?? 0) + 1}。
            </p>
          ) : (
            <PlanField value={cron} change={setCron} inherited={site.default_cron} delayMinutes={site.random_delay_minutes} zone={site.timezone} />
          )}
        </div>
        <FormEnd {...form} action={rotate ? '更新凭据' : account ? '保存设置' : '添加账号'} />
      </form>
    </Modal>
  )
}

export function AccountPlanEditor({ site, account, close, saved }: {
  site: SiteView
  account: Account
  close: () => void
  saved: Saved
}) {
  const form = useSave(close, accountPath(site, account))
  const [cron, setCron] = useState(account.cron_override ?? '')
  function submit(event: FormEvent<HTMLFormElement>) {
    void form.submit(event, async () => {
      await api(accountPath(site, account), 'PATCH', { cron_override: cron })
      saved('签到计划已保存')
    })
  }
  return (
    <Modal title="编辑签到计划" sub={`${site.name} / ${account.name} · ${site.timezone}`} close={form.close} busy={form.busy}>
      <form onSubmit={submit}>
        <div className="form-body">
          <PlanField value={cron} change={setCron} inherited={site.default_cron} delayMinutes={site.random_delay_minutes} zone={site.timezone} />
        </div>
        <FormEnd {...form} action="保存计划" />
      </form>
    </Modal>
  )
}
