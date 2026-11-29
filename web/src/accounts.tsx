import { useMemo, useState } from 'react'
import { Check, LoaderCircle, Pencil, Play, Trash2, UsersRound } from 'lucide-react'
import { accountPath, clock, completed, formatUSD, label, planLabel, sitePath } from './api'
import type { Account, AccountBalance, SiteView } from './api'
import { execute, remove } from './sites'
import { Pagination, usePagination } from './pagination'
import { Empty, ListSearch, PageHead, SiteIcon, StateTag, TextLink } from './ui'
import type { Controls } from './ui'

interface AccountRow {
  site: SiteView
  account: Account
  state?: string
}

function BalanceValue({ row, reading }: { row: AccountRow; reading?: AccountBalance }) {
  if (row.site.kind === 'custom-http' && !row.site.custom_http?.balance) return <span className="muted">未配置余额查询</span>
  if (!reading) return <span className="muted">待签到成功后更新</span>
  const { balance_usd, reason, rate_source: source } = reading
  const error = row.site.kind === 'new-api' && reason === 'scope_denied' ? '缺少 profile:read 权限' : label(reason)
  if (balance_usd != null) {
    return <><span className="numeric">{formatUSD(balance_usd)}</span>
      {reading.balance_at != null && <small>{reading.stale ? '上次余额' : '读取于'} · {clock(reading.balance_at, row.site.timezone, 'full')}{reading.stale && reason && ' · ' + error}</small>}
      {source && <small>{source === 'custom' ? '按自定义余额规则' : source === 'site' ? '站点公布比例' : '默认比例 · 500,000 quota/USD'}</small>}
    </>
  }
  return <span className="muted">{reason ? error : '暂不可用'}</span>
}

function RunTime({ at, zone, empty }: { at: number | null; zone: string; empty: string }) {
  if (at === null) return <span className="muted">{empty}</span>
  return (
    <time dateTime={new Date(at * 1000).toISOString()} title={zone}>
      {clock(at, zone, 'full')}
    </time>
  )
}

function AccountListRow({ row, reading, ui }: { row: AccountRow; reading?: AccountBalance; ui: Controls }) {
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
        <div className="head-actions">
          <button
            className="secondary compact"
            disabled={!!ui.busy || !!paused || working || done}
            title={paused || undefined}
            onClick={() => execute(ui, site, account)}
          >
            {working ? <LoaderCircle className="spin" /> : done ? <Check /> : <Play />}
            {working ? '签到中…' : done ? '已签到' : site.kind === 'agentrouter' ? '登录并签到' : '立即签到'}
          </button>
          <button
            className="quiet danger"
            disabled={!!ui.busy}
            aria-label={`删除账号，${site.name} / ${account.name}`}
            onClick={() => remove(ui, site, account)}
          >
            <Trash2 />删除
          </button>
        </div>
      </td>
    </tr>
  )
}

export function Accounts({ sites, balances, ui }: {
  sites: SiteView[]
  balances: Record<string, AccountBalance>
  ui: Controls
}) {
  const [search, setSearch] = useState('')
  const rows = useMemo(() => {
    const accounts = sites.flatMap((site) => site.accounts.map((account) => {
      const state = site.today[account.account_id]
      return { site, account, state }
    }))
    return accounts.sort((a, b) => a.account.name.localeCompare(b.account.name, 'zh-CN'))
  }, [sites])
  const query = search.trim().toLowerCase()
  const matches = query ? rows.filter(({ account, site }) =>
    [account.name, site.name, site.base_url].some((field) => field.toLowerCase().includes(query)),
  ) : rows
  const paging = usePagination(matches.length)
  return (
    <>
      <PageHead title="账号总览" sub={`共 ${rows.length} 个账号 · 今日状态和运行时间按各站点时区显示`}>
        {rows.length > 0 && (
          <ListSearch label="搜索账号" placeholder="账号名、站点名或地址" value={search} onChange={(value) => {
            setSearch(value)
            paging.setPage(1)
          }} />
        )}
      </PageHead>
      <section className="panel accounts-panel">
        {!rows.length ? (
          <Empty icon={UsersRound} title="还没有账号" detail="进入站点详情即可添加账号。">
            <TextLink href="#/sites">前往站点与账号</TextLink>
          </Empty>
        ) : matches.length === 0 ? (
          <Empty icon={UsersRound} title="没有匹配的账号" detail="试试其他账号名、站点名或地址。" />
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
                {matches.slice(paging.offset, paging.offset + paging.pageSize).map((row) => (
                  <AccountListRow key={row.account.account_id} row={row} reading={balances[row.account.account_id]} ui={ui} />
                ))}
              </tbody>
            </table>
          </div>
        )}
        <Pagination {...paging} />
      </section>
    </>
  )
}
