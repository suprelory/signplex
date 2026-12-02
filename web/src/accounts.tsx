import { TableRow, TableCell, Table, TableHeader, TableHead, TableBody } from '@/components/ui/table'
import { Card } from '@/components/ui/card'
import { useMemo, useState } from 'react'
import { Check, LoaderCircle, Pencil, Play, UsersRound } from 'lucide-react'
import { accountPath, clock, completed, formatUSD, label, needsAttention, planLabel, running, sitePath } from './api'
import type { Account, AccountBalance, SiteView } from './api'
import { execute, runOperation } from '@/lib/site-actions'
import { Pagination, usePagination } from './pagination'
import { Empty, ListSearch, PageHead, SiteIcon, StateTag, TextLink } from './ui'
import { resourceBusy, useControls } from '@/stores/ui'
import { useBalances, useSites } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { ResourceMenu } from '@/components/resource-menu'
import { RelativeTime, useVisibleNow, ValueDetails } from '@/components/time-value'

interface AccountRow {
  site: SiteView
  account: Account
  state?: string
}

const statuses = { all: '全部', pending: '待签到', done: '已签到', attention: '需处理' } as const
type Status = keyof typeof statuses
function rowStatus({ site, account, state }: AccountRow): Status | undefined {
  if (completed(state)) return 'done'
  if (site.today_retries?.[account.account_id]) return 'pending'
  if (needsAttention(state)) return 'attention'
  if (site.enabled && account.enabled) return 'pending'
}

function BalanceValue({ row, reading }: { row: AccountRow; reading?: AccountBalance }) {
  if (row.site.kind === 'custom-http' && !row.site.custom_http?.balance) return <span className="muted">未配置余额查询</span>
  if (!reading) return <span className="muted">待签到成功后更新</span>
  const { balance_usd, reason, rate_source: source } = reading
  const error = row.site.kind === 'new-api' && reason === 'scope_denied' ? '缺少 profile:read 权限' : label(reason)
  if (balance_usd != null) {
    const detail = [
      reading.balance_at != null && (reading.stale ? '上次余额' : '读取于') + ' · ' + clock(reading.balance_at, row.site.timezone, 'full') + ' · ' + row.site.timezone,
      reading.stale && reason && error,
      source && (source === 'custom' ? '按自定义余额规则' : source === 'site' ? '站点公布比例' : '默认比例 · 500,000 quota/USD'),
    ].filter(Boolean).join('\n')
    const amount = <span className="numeric">{formatUSD(balance_usd)}</span>
    return detail ? <ValueDetails detail={detail} label={'余额明细，' + formatUSD(balance_usd)}>{amount}</ValueDetails> : amount
  }
  return <span className="muted">{reason ? error : '暂不可用'}</span>
}

function AccountListRow({ row, reading, now }: { row: AccountRow; reading?: AccountBalance; now: number }) {
  const ui = useControls()
  const { site, account, state } = row
  const plan = planLabel(account.cron_override || site.default_cron, site.random_delay_minutes)
  const planSource = account.cron_override ? '账号自定义' : '继承站点'
  const paused = !site.enabled ? '站点已暂停' : !account.enabled ? '账号已暂停' : ''
  const path = accountPath(site, account)
  const working = ui.busy.get(path)?.kind === 'run' || running(state)
  const busy = working || resourceBusy(ui.busy, path)
  const done = completed(state)
  return (
    <TableRow>
      <TableCell><strong className="account-name" title={account.name}>{account.name}</strong></TableCell>
      <TableCell className="account-site">
        <a className="identity" href={'#' + sitePath(site)}>
          <SiteIcon site={site} />
          <span className="account-site-text">
            <strong title={site.name}>{site.name}</strong>
            <small title={site.base_url}>{site.base_url}</small>
          </span>
        </a>
      </TableCell>
      <TableCell data-label="今日状态">
        <StateTag value={state} emptyLabel={paused || '待签到'} />
        {site.today_retries?.[account.account_id] && <small>等待重试：{clock(site.today_retries[account.account_id], site.timezone, true)}</small>}
        {state && paused && <small>{paused}</small>}
      </TableCell>
      <TableCell data-label="余额（USD）">
        <BalanceValue row={row} reading={reading} />
      </TableCell>
      <TableCell data-label="最近运行时间" className="account-run-time">
        {account.last_run_at != null ? <RelativeTime at={account.last_run_at} zone={site.timezone} now={now} /> : <span className="muted">尚未运行</span>}
      </TableCell>
      <TableCell data-label="下次运行时间" className="account-run-time">
        {!paused && account.next_due_at != null ? <RelativeTime at={account.next_due_at} zone={site.timezone} now={now} /> :
          <span className="muted">{paused ? '已暂停' : '暂无计划'}</span>}
        <small className="account-plan" title={plan + ' · ' + planSource}>{plan} · {planSource}</small>
      </TableCell>
      <TableCell className="account-action">
        <div className="head-actions">
          <Button
            variant="outline" size="sm"
            disabled={!!paused || working || done || resourceBusy(ui.busy, path, runOperation(site, account))}
            title={paused || undefined}
            onClick={() => execute(ui, site, account)}
          >
            {working ? <LoaderCircle className="spin" /> : done ? <Check /> : <Play />}
            {working ? '签到中…' : done ? '已签到' : site.kind === 'agentrouter' ? '登录并签到' : '立即签到'}
          </Button>
          <ResourceMenu site={site} account={account} disabled={busy} action={<><Pencil />编辑签到计划</>}
            onAction={() => ui.open({ kind: 'plan', site, account })} />
        </div>
      </TableCell>
    </TableRow>
  )
}

export function Accounts() {
  const sites = useSites()
  const balances = useBalances()
  const now = useVisibleNow()
  const [search, setSearch] = useState('')
  const [status, setStatus] = useState<Status>('all')
  const rows = useMemo(() => {
    const accounts = sites.flatMap((site) => site.accounts.map((account) => {
      const state = site.today[account.account_id]
      return { site, account, state }
    }))
    return accounts.sort((a, b) => a.account.name.localeCompare(b.account.name, 'zh-CN'))
  }, [sites])
  const query = search.trim().toLowerCase()
  const searched = query ? rows.filter(({ account, site }) =>
    [account.name, site.name, site.base_url].some((field) => field.toLowerCase().includes(query)),
  ) : rows
  const counts = { all: searched.length, pending: 0, done: 0, attention: 0 }
  for (const row of searched) {
    const group = rowStatus(row)
    if (group) counts[group]++
  }
  const matches = status === 'all' ? searched : searched.filter(row => rowStatus(row) === status)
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
      <Card asChild><section className="panel accounts-panel">
        {rows.length > 0 && <div className="account-statuses" role="group" aria-label="按今日状态筛选">
          {(Object.keys(statuses) as Status[]).map(key => <Button key={key} size="sm" variant={status === key ? 'secondary' : 'ghost'}
            aria-pressed={status === key} onClick={() => { setStatus(key); paging.setPage(1) }}>
            {statuses[key]} <span className="numeric">{counts[key]}</span>
          </Button>)}
        </div>}
        {!rows.length ? (
          <Empty icon={UsersRound} title="还没有账号" detail="进入站点详情即可添加账号。">
            <TextLink href="#/sites">前往站点与账号</TextLink>
          </Empty>
        ) : matches.length === 0 ? (
          <Empty icon={UsersRound} title="没有匹配的账号" detail="可调整今日状态或搜索条件。" />
        ) : (
          <div className="table-scroll">
            <Table className="accounts-table" aria-label="全部账号">
              <TableHeader>
                <TableRow>
                  <TableHead>账号名</TableHead>
                  <TableHead>站点</TableHead>
                  <TableHead>今日状态</TableHead>
                  <TableHead>余额（USD）</TableHead>
                  <TableHead>最近运行时间</TableHead>
                  <TableHead>下次运行时间</TableHead>
                  <TableHead>操作</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {matches.slice(paging.offset, paging.offset + paging.pageSize).map((row) => (
                  <AccountListRow key={row.account.account_id} row={row} reading={balances[row.account.account_id]} now={now} />
                ))}
              </TableBody>
            </Table>
          </div>
        )}
        <Pagination {...paging} />
      </section></Card>
    </>
  )
}
