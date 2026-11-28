import { useContext, useEffect, useEffectEvent, useMemo, useState } from 'react'
import { Check, LoaderCircle, Pencil, Play, UsersRound } from 'lucide-react'
import { accountPath, api, clock, completed, label, planLabel, sitePath } from './api'
import type { Account, AccountBalance, SiteView } from './api'
import { execute } from './sites'
import { Empty, PageHead, ProxiesContext, SiteIcon, StateTag, TextLink } from './ui'
import type { Controls } from './ui'

interface AccountRow {
  site: SiteView
  account: Account
  state?: string
  balanceKey: string
}

interface BalanceReading {
  key: string
  value: AccountBalance
  fetchedAt: number
  manualRefresh: number
}

function useBalances(rows: AccountRow[], manualRefresh: number) {
  const [readings, setReadings] = useState<Record<string, BalanceReading>>({})
  const pending = useEffectEvent(() => {
    const cutoff = Date.now() - 5 * 60_000
    function lastRead(row: AccountRow) {
      const entry = readings[row.account.account_id]
      return entry?.key === row.balanceKey ? entry.fetchedAt : 0
    }
    return rows
      .filter((row) => (
        lastRead(row) < cutoff || readings[row.account.account_id]?.manualRefresh !== manualRefresh
      ))
      .sort((a, b) => lastRead(a) - lastRead(b))
  })

  useEffect(() => {
    const controller = new AbortController()
    const jobs = pending()
    const queue = jobs.values()
    async function load() {
      for (const { site, account, balanceKey } of queue) {
        if (controller.signal.aborted) return
        let value: AccountBalance
        try {
          const path = accountPath(site, account) + '/balance'
          value = await api<AccountBalance>(path, 'GET', undefined, controller.signal)
        } catch {
          value = { credential_version: account.credential_version, quota: null, balance_usd: null }
        }
        if (controller.signal.aborted) return
        const entry = { key: balanceKey, value, fetchedAt: Date.now(), manualRefresh }
        setReadings((previous) => ({ ...previous, [account.account_id]: entry }))
      }
    }
    for (let i = 0; i < Math.min(4, jobs.length); i++) void load()
    return () => controller.abort()
  }, [rows, manualRefresh])
  return readings
}

function formatUSD(amount: string) {
  const negative = amount.startsWith('-')
  const [whole, fraction = ''] = (negative ? amount.slice(1) : amount).split('.')
  const decimals = fraction.replace(/0+$/, '').padEnd(2, '0')
  return (negative ? '-$' : '$') + BigInt(whole).toLocaleString('en-US') + '.' + decimals
}

function BalanceValue({ row, reading }: { row: AccountRow; reading?: BalanceReading }) {
  if (reading?.key !== row.balanceKey) return <span className="muted">读取中…</span>
  const { balance_usd, reason, credential_version } = reading.value
  if (credential_version !== row.account.credential_version) {
    return <span className="muted">凭据已更新</span>
  }
  if (balance_usd != null) {
    const source = reading.value.rate_source
    return <><span className="numeric">{formatUSD(balance_usd)}</span>
      {reading.value.stale && <small>上次余额 · {reading.value.balance_at && clock(reading.value.balance_at, row.site.timezone, 'full')} · {label(reason)}</small>}
      {source && <small>{source === 'site' ? '站点公布比例' : '默认比例 · 500,000 quota/USD'}</small>}
    </>
  }
  if (row.site.kind === 'agentrouter') return <><span className="muted">—</span><small>{label(reason)}</small></>
  return (
    <span className="muted">
      {reason === 'scope_denied' ? '缺少 profile:read 权限' : reason ? label(reason) : '暂不可用'}
    </span>
  )
}

function RunTime({ at, zone, empty }: { at: number | null; zone: string; empty: string }) {
  if (at === null) return <span className="muted">{empty}</span>
  return (
    <time dateTime={new Date(at * 1000).toISOString()} title={zone}>
      {clock(at, zone, 'full')}
    </time>
  )
}

function AccountListRow({ row, reading, ui }: { row: AccountRow; reading?: BalanceReading; ui: Controls }) {
  const { site, account, state } = row
  const plan = planLabel(account.cron_override || site.default_cron, site.random_delay_minutes)
  const planSource = account.cron_override ? '账号自定义' : '继承站点'
  const paused = !site.enabled ? '站点已暂停' : !account.enabled ? '账号已暂停' : ''
  const working = ui.busy === accountPath(site, account) + '/runs' || state === 'checking' || state === 'submitting'
  const done = completed(state)
  return (
    <tr>
      <td><strong>{account.name}</strong></td>
      <td className="account-site">
        <a className="identity" href={'#' + sitePath(site)}>
          <SiteIcon site={site} />
          <span>
            <strong>{site.name}</strong>
            <small>{site.base_url}</small>
          </span>
        </a>
      </td>
      <td data-label="今日状态">
        <StateTag value={state} emptyLabel={paused || '待签到'} />
        {state && paused && <small>{paused}</small>}
      </td>
      <td data-label="余额（USD）">
        <BalanceValue row={row} reading={reading} />
      </td>
      <td data-label="最近运行时间" className="account-run-time">
        <RunTime at={account.last_run_at} zone={site.timezone} empty="尚未运行" />
      </td>
      <td data-label="下次运行时间" className="account-run-time">
        <RunTime
          at={paused ? null : account.next_due_at}
          zone={site.timezone}
          empty={paused ? '已暂停' : '暂无计划'}
        />
        <button
          type="button"
          className="quiet account-plan"
          aria-label={`编辑签到计划，${site.name} / ${account.name}，${plan} · ${planSource}`}
          title="编辑签到计划"
          disabled={!!ui.busy}
          onClick={() => ui.open({ kind: 'plan', site, account })}
        >
          <span>{plan} · {planSource}</span>
          <Pencil aria-hidden="true" />
        </button>
      </td>
      <td className="account-action">
        <button
          className="secondary compact"
          disabled={!!ui.busy || !!paused || working || done}
          title={paused || undefined}
          onClick={() => execute(ui, site, account)}
        >
          {working ? <LoaderCircle className="spin" /> : done ? <Check /> : <Play />}
          {working ? '签到中…' : done ? '已签到' : site.kind === 'agentrouter' ? '登录并签到' : '立即签到'}
        </button>
      </td>
    </tr>
  )
}

export function Accounts({ sites, manualRefresh, ui }: {
  sites: SiteView[]
  manualRefresh: number
  ui: Controls
}) {
  const proxies = useContext(ProxiesContext)
  const rows = useMemo(() => {
    const accounts = sites.flatMap((site) => site.accounts.map((account) => {
      const state = site.today[account.account_id]
      const proxy = proxies.find(p => p.proxy_id === (account.proxy_id || site.proxy_id))
      const balanceKey = [account.credential_version, account.last_run_at, state, proxy?.proxy_id, proxy?.revision].join('/')
      return { site, account, state, balanceKey }
    }))
    return accounts.sort((a, b) => a.account.name.localeCompare(b.account.name, 'zh-CN'))
  }, [sites, proxies])
  const readings = useBalances(rows, manualRefresh)
  return (
    <>
      <PageHead title="账号总览" sub={`共 ${rows.length} 个账号 · 今日状态和运行时间按各站点时区显示`} />
      <section className="panel accounts-panel">
        {!rows.length ? (
          <Empty icon={UsersRound} title="还没有账号" detail="进入站点详情即可添加账号。">
            <TextLink href="#/sites">前往站点与账号</TextLink>
          </Empty>
        ) : (
          <div className="table-scroll">
            <table className="accounts-table" aria-label="全部账号">
              <thead>
                <tr>
                  <th>账号名</th>
                  <th>站点</th>
                  <th>今日状态</th>
                  <th>余额（USD）</th>
                  <th>最近运行时间</th>
                  <th>下次运行时间</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <AccountListRow key={row.account.account_id} row={row} reading={readings[row.account.account_id]} ui={ui} />
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  )
}
