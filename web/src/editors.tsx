import { useState } from 'react'
import type { FormEvent } from 'react'
import { KeyRound, LoaderCircle } from 'lucide-react'
import { accountPath, api, dailyTime, message, planLabel, sitePath } from './api'
import type { Account, Site, SiteView } from './api'
import { Modal, Problem } from './ui'

type Saved = (text: string, newSite?: string) => void

function PlanField({
  value,
  change,
  inherited,
}: {
  value: string
  change: (expr: string) => void
  inherited?: string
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
          <button
            type="button"
            key={key}
            aria-pressed={mode === key}
            className={mode === key ? 'selected' : ''}
            onClick={() => {
              setMode(key)
              change(key === 'inherit' ? '' : key === 'daily' ? expression(time) : custom)
            }}
          >
            {text}
          </button>
        ))}
      </div>
      {mode === 'inherit' ? (
        <p className="hint">随站点计划执行 · {planLabel(inherited!)}</p>
      ) : mode === 'daily' ? (
        <label className="inline-field">
          执行时间
          <input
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
        <label className="field">
          Cron 表达式
          <input
            className="mono"
            required
            value={custom}
            onChange={(e) => {
              setCustom(e.target.value)
              change(e.target.value)
            }}
          />
          <small>分　时　日　月　星期</small>
        </label>
      )}
    </fieldset>
  )
}

function useSave(close: () => void) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function submit(event: FormEvent, work: () => Promise<void>) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await work()
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }
  return {
    busy,
    error,
    submit,
    close: () => {
      if (!busy) close()
    },
  }
}

function FormEnd({
  busy,
  error,
  close,
  action,
}: {
  busy: boolean
  error: string
  close: () => void
  action: string
}) {
  return (
    <>
      {error && <Problem text={error} />}
      <footer className="modal-footer">
        <button type="button" className="secondary" disabled={busy} onClick={close}>
          取消
        </button>
        <button type="submit" className="primary" disabled={busy}>
          {busy && <LoaderCircle className="spin" />}
          {busy ? '保存中…' : action}
        </button>
      </footer>
    </>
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
  const form = useSave(close)
  const [url, setURL] = useState(site?.base_url || '')
  const [cron, setCron] = useState(site?.default_cron ?? '0 8 * * *')
  const locked = !!site?.accounts.length
  function submit(e: FormEvent<HTMLFormElement>) {
    const fields = new FormData(e.currentTarget)
    void form.submit(e, async () => {
      const data = {
        name: fields.get('name'),
        timezone: fields.get('zone'),
        default_cron: cron,
        ...(url !== site?.base_url ? { base_url: url.trim() } : {}),
        allow_http: fields.has('allow'),
      }
      const result = await api<Site>(site ? sitePath(site) : '/sites', site ? 'PATCH' : 'POST', data)
      saved(site ? '站点设置已保存' : '站点已创建，可以添加账号', site ? undefined : result.site_id)
    })
  }
  return (
    <Modal title={site ? '编辑站点' : '添加站点'} sub="new-api" close={form.close}>
      <form onSubmit={submit}>
        <div className="form-body">
          <label className="field">
            站点名称
            <input
              name="name"
              required
              maxLength={120}
              defaultValue={site?.name}
              placeholder="例如：我的主站"
              autoFocus
            />
          </label>
          <label className="field">
            站点地址
            <input
              type="url"
              required
              value={url}
              readOnly={locked}
              onChange={(e) => setURL(e.target.value)}
              placeholder="https://example.com"
            />
            {locked && <small>此地址已绑定账号。迁移时请创建新的站点。</small>}
          </label>
          {!locked && url.trim().toLowerCase().startsWith('http://') && (
            <label className="check-field">
              <input
                type="checkbox"
                name="allow"
                required
                defaultChecked={site?.base_url.startsWith('http://')}
              />
              允许通过明文 HTTP 发送账号凭据
            </label>
          )}
          <label className="field">
            站点时区
            <input name="zone" required list="zones" defaultValue={site?.timezone ?? 'Asia/Shanghai'} />
            <small>按目标站点的时区确定签到日期。</small>
          </label>
          <datalist id="zones">
            {[
              'Asia/Shanghai',
              'Asia/Hong_Kong',
              'Asia/Tokyo',
              'UTC',
              'Europe/London',
              'America/New_York',
              'America/Los_Angeles',
            ].map((z) => (
              <option key={z}>{z}</option>
            ))}
          </datalist>
          <PlanField value={cron} change={setCron} />
        </div>
        <FormEnd {...form} action={site ? '保存设置' : '创建站点'} />
      </form>
    </Modal>
  )
}

function TokenField({ rotate = false }: { rotate?: boolean }) {
  return (
    <label className="field">
      {rotate ? '新的个人访问令牌' : '个人访问令牌（PAT）'}
      <span className="input-icon">
        <KeyRound size={16} />
        <input
          type="password"
          name="token"
          required
          maxLength={8192}
          autoComplete="new-password"
          spellCheck={false}
          placeholder="输入 new-api 控制台 PAT"
        />
      </span>
      <small>查询与签到分别需要 wallet:read 和 wallet:write 权限。</small>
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
  const form = useSave(close)
  const [cron, setCron] = useState(account?.cron_override ?? '')
  function submit(e: FormEvent<HTMLFormElement>) {
    const fields = new FormData(e.currentTarget)
    void form.submit(e, async () => {
      if (rotate && account) {
        await api(accountPath(site, account) + '/credential', 'PUT', { token: fields.get('token') })
        saved('账号凭据已更新')
      } else {
        const path = account ? accountPath(site, account) : sitePath(site) + '/accounts'
        await api(path, account ? 'PATCH' : 'POST', {
          name: fields.get('name'),
          cron_override: cron,
          ...(!account ? { token: fields.get('token') } : {}),
        })
        saved(account ? '账号设置已保存' : '账号已添加')
      }
    })
  }
  return (
    <Modal
      title={rotate ? '更换凭据' : account ? '编辑账号' : '添加账号'}
      sub={site.name + (account ? ' / ' + account.name : '')}
      close={form.close}
    >
      <form onSubmit={submit}>
        <div className="form-body">
          {!rotate && (
            <label className="field">
              账号名称
              <input
                name="name"
                required
                maxLength={120}
                defaultValue={account?.name}
                placeholder="例如：工作账号"
                autoFocus
              />
            </label>
          )}
          {(!account || rotate) && <TokenField rotate={rotate} />}
          {rotate ? (
            <p className="hint">
              请使用同一远端账号的 PAT。保存后凭据版本将从 v{account?.credential_version} 更新为 v
              {(account?.credential_version ?? 0) + 1}。
            </p>
          ) : (
            <PlanField value={cron} change={setCron} inherited={site.default_cron} />
          )}
        </div>
        <FormEnd {...form} action={rotate ? '更新凭据' : account ? '保存设置' : '添加账号'} />
      </form>
    </Modal>
  )
}
