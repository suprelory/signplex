import { TableRow, TableCell, Table, TableHeader, TableHead, TableBody } from '@/components/ui/table'
import { Card } from '@/components/ui/card'
import { NativeSelect } from '@/components/ui/native-select'
import { useEffect, useMemo, useState } from 'react'
import { Check, LoaderCircle, Play, UsersRound } from 'lucide-react'
import { accountPath, completed, needsAttention, planLabel, running, sitePath, todayState } from './api'
import type { Account, AccountBalance, SiteView } from './api'
import { execute, runOperation } from '@/lib/site-actions'
import { useRouteSearch } from '@/lib/route'
import { BalanceValue } from '@/components/balance-value'
import { Pagination, usePagination } from './pagination'
import { Empty, ListSearch, PageHead, SiteIcon, TextLink, TodayStatus } from './ui'
import { StatTiles, type StatTile } from '@/components/stat-tiles'
import { resourceBusy, useControls } from '@/stores/ui'
import { useBalances, useSites } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { ResourceMenu } from '@/components/resource-menu'
import { RelativeTime, useVisibleNow } from '@/components/time-value'

interface AccountRow {
  site: SiteView
  account: Account
  state?: string
}

const statuses = { all: '全部', pending: '待签到', done: '已签到', attention: '需处理' } as const
type Status = keyof typeof statuses
type SortMode = 'name' | 'balance_desc' | 'next_due'

function isStatus(value: string | null): value is Status {
  return value === 'all' || value === 'pending' || value === 'done' || value === 'attention'
}

function rowStatus({ site, account, state }: AccountRow): Status | undefined {
  if (completed(state)) return 'done'
  if (site.today_retries?.[account.account_id]) return 'pending'
  if (needsAttention(state)) return 'attention'
  if (site.enabled && account.enabled) return 'pending'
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
      <TableCell column="status" data-label="今日状态">
        <TodayStatus site={site} id={account.account_id} emptyLabel={paused || '待签到'} />
        {state && paused && <small>{paused}</small>}
      </TableCell>
      <TableCell column="amount" data-label="余额（USD）">
        <BalanceValue site={site} reading={reading} />
      </TableCell>
      <TableCell column="time" data-label="最近运行时间">
        {account.last_run_at != null ? <RelativeTime at={account.last_run_at} zone={site.timezone} now={now} /> : <span className="muted">尚未运行</span>}
      </TableCell>
      <TableCell column="time" data-label="下次运行时间">
        {!paused && account.next_due_at != null ? <RelativeTime at={account.next_due_at} zone={site.timezone} now={now} /> :
          <span className="muted">{paused ? '已暂停' : '暂无计划'}</span>}
        <small className="account-plan" title={plan + ' · ' + planSource}>{plan} · {planSource}</small>
      </TableCell>
      <TableCell column="actions">
        <div className="row-actions">
          <Button
            variant="outline" size="sm"
            disabled={!!paused || working || done || resourceBusy(ui.busy, path, runOperation(site, account))}
            title={paused || undefined}
            onClick={() => execute(ui, site, account)}
          >
            {working ? <LoaderCircle className="spin" /> : done ? <Check /> : <Play />}
            {working ? '签到中…' : done ? '已签到' : site.kind === 'agentrouter' ? '登录并签到' : '立即签到'}
          </Button>
          <ResourceMenu site={site} account={account} disabled={busy}
            onEditPlan={() => ui.open({ kind: 'plan', site, account })} />
        </div>
      </TableCell>
    </TableRow>
  )
}

export function Accounts() {
  const sites = useSites()
  const balances = useBalances()
  const now = useVisibleNow()
  const routeSearch = useRouteSearch()
  const urlStatus = new URLSearchParams(routeSearch).get('status')
  const [search, setSearch] = useState('')
  const [siteFilter, setSiteFilter] = useState('')
  const [sortBy, setSortBy] = useState<SortMode>('name')
  const [status, setStatus] = useState<Status>(() => (isStatus(urlStatus) ? urlStatus : 'all'))
  useEffect(() => {
    if (isStatus(urlStatus)) setStatus(urlStatus)
  }, [urlStatus])

  const rows = useMemo(() => {
    const accounts = sites.flatMap((site) => site.accounts.map((account) => {
      const state = todayState(site, account.account_id)
      return { site, account, state }
    }))
    return accounts.sort((a, b) => a.account.name.localeCompare(b.account.name, 'zh-CN'))
  }, [sites])

  const query = search.trim().toLowerCase()
  const scoped = rows.filter(({ account, site }) => {
    if (siteFilter && site.site_id !== siteFilter) return false
    if (!query) return true
    return [account.name, site.name, site.base_url].some((field) => field.toLowerCase().includes(query))
  })
  const counts = { all: scoped.length, pending: 0, done: 0, attention: 0 }
  for (const row of scoped) {
    const group = rowStatus(row)
    if (group) counts[group]++
  }
  const filtered = status === 'all' ? scoped : scoped.filter(row => rowStatus(row) === status)
  const matches = useMemo(() => {
    if (sortBy === 'name') return filtered
    return [...filtered].sort((a, b) => {
      if (sortBy === 'balance_desc') {
        const ba = balances[a.account.account_id]?.balance_usd
        const bb = balances[b.account.account_id]?.balance_usd
        const na = ba != null ? Number(ba) : -1
        const nb = bb != null ? Number(bb) : -1
        if (na !== nb) return nb - na
      } else {
        const ta = a.site.enabled && a.account.enabled && a.account.next_due_at != null ? a.account.next_due_at : Number.MAX_SAFE_INTEGER
        const tb = b.site.enabled && b.account.enabled && b.account.next_due_at != null ? b.account.next_due_at : Number.MAX_SAFE_INTEGER
        if (ta !== tb) return ta - tb
      }
      return a.account.name.localeCompare(b.account.name, 'zh-CN')
    })
  }, [filtered, sortBy, balances])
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
        {rows.length > 0 && <div className="account-toolbar">
          <StatTiles
            ariaLabel="按今日状态筛选"
            selected={status}
            onSelect={(key) => { setStatus(key); paging.setPage(1) }}
            tiles={[
              { key: 'all', label: statuses.all, count: counts.all, tone: 'neutral' },
              { key: 'pending', label: statuses.pending, count: counts.pending, tone: 'info' },
              { key: 'done', label: statuses.done, count: counts.done, tone: 'success' },
              { key: 'attention', label: statuses.attention, count: counts.attention, tone: 'warning' },
            ] satisfies StatTile<Status>[]}
          />
          <div className="account-controls">
            {sites.length > 1 && (
              <NativeSelect aria-label="按站点筛选" value={siteFilter} onChange={e => { setSiteFilter(e.target.value); paging.setPage(1) }}>
                <option value="">全部站点</option>
                {sites.map(site => <option key={site.site_id} value={site.site_id}>{site.name}</option>)}
              </NativeSelect>
            )}
            <NativeSelect aria-label="排序方式" value={sortBy} onChange={e => { setSortBy(e.target.value as SortMode); paging.setPage(1) }}>
              <option value="name">按名称排序</option>
              <option value="balance_desc">按余额从高到低</option>
              <option value="next_due">按执行时间最近</option>
            </NativeSelect>
          </div>
        </div>}
        {!rows.length ? (
          <Empty icon={UsersRound} title="还没有账号" detail="进入站点详情即可添加账号。">
            <TextLink href="#/sites">前往站点与账号</TextLink>
          </Empty>
        ) : matches.length === 0 ? (
          <Empty icon={UsersRound} title="没有匹配的账号" detail="可调整今日状态、站点或搜索条件。" />
        ) : (
          <div className="table-scroll">
            <Table className="accounts-table" aria-label="全部账号">
              <TableHeader>
                <TableRow>
                  <TableHead>账号名</TableHead>
                  <TableHead>站点</TableHead>
                  <TableHead column="status">今日状态</TableHead>
                  <TableHead column="amount">余额（USD）</TableHead>
                  <TableHead column="time" data-field="last-run">最近运行时间</TableHead>
                  <TableHead column="time" data-field="next-run">下次运行时间</TableHead>
                  <TableHead column="actions">操作</TableHead>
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
