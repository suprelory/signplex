import { TableRow, TableCell, Table, TableHeader, TableHead, TableBody } from '@/components/ui/table'
import { Card } from '@/components/ui/card'
import { NativeSelect } from '@/components/ui/native-select'
import { useMemo, useState } from 'react'
import { ChevronDown, ListFilter, RotateCcw, UsersRound } from 'lucide-react'
import { clock, completed, needsAttention, nextDue, planLabel, sitePath, todayState } from './api'
import type { Account, AccountBalance, SiteView } from './api'
import { AccountActions } from '@/components/account-actions'
import { replaceRouteParams, useRouteSearch } from '@/lib/route'
import { BalanceValue } from '@/components/balance-value'
import { Pagination, usePagination } from './pagination'
import { Empty, ListSearch, PageHead, RouteLink, SiteIcon, TextLink, TodayStatus } from './ui'
import { StatTiles, type StatTile } from '@/components/stat-tiles'
import { useBalances, useSites } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { RelativeTime, useVisibleNow, ValueDetails } from '@/components/time-value'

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
  const { site, account, state } = row
  const plan = planLabel(account.cron_override || site.default_cron, site.random_delay_minutes)
  const planSource = account.cron_override ? '账号自定义' : '继承站点'
  const paused = !site.enabled ? '站点已暂停' : !account.enabled ? '账号已暂停' : ''
  const retry = site.today_retries?.[account.account_id]
  const next = nextDue(site, account)
  const items = [
    { label: '站点', value: site.name },
    { label: '地址', value: site.base_url },
    { label: '时区', value: site.timezone },
    { label: '上次执行', value: account.last_run_at ? clock(account.last_run_at, site.timezone, 'full') : '尚未运行' },
    { label: '签到计划', value: plan + ' · ' + planSource },
  ]
  return (
    <TableRow>
      <TableCell className="account-summary">
        <ValueDetails title={account.name} label={'账号详情，' + account.name} items={items}
          detail={items.map(item => item.label + ' · ' + item.value).join('\n')}>
          <strong className="account-name" title={account.name}>{account.name}</strong><ChevronDown size={14} />
        </ValueDetails>
      </TableCell>
      <TableCell className="account-site">
        <RouteLink className="identity" href={sitePath(site)} title={site.base_url}>
          <SiteIcon site={site} />
          <span className="account-site-text">
            <strong title={site.name}>{site.name}</strong>
          </span>
        </RouteLink>
      </TableCell>
      <TableCell column="status" data-label="今日状态">
        <TodayStatus site={site} id={account.account_id} paused={paused} />
      </TableCell>
      <TableCell column="amount" data-label="余额（USD）">
        <BalanceValue site={site} reading={reading} />
      </TableCell>
      <TableCell column="time" data-label="下次执行">
        {next != null ? (
          <span className="next-run">
            {retry != null && <span>{state === 'waiting_day' ? '核对' : '重试'}</span>}
            <RelativeTime at={next} zone={site.timezone} now={now} />
          </span>
        ) : <span className="muted">{paused ? '—' : '暂无计划'}</span>}
      </TableCell>
      <TableCell column="actions">
        <AccountActions site={site} account={account} overview />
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
  const [filtersOpen, setFiltersOpen] = useState(false)
  const status = isStatus(urlStatus) ? urlStatus : 'all'

  const rows = useMemo(() => {
    const accounts = sites.flatMap((site) => site.accounts.map((account) => {
      const state = todayState(site, account.account_id)
      return { site, account, state }
    }))
    return accounts.sort((a, b) => a.account.name.localeCompare(b.account.name, 'zh-CN'))
  }, [sites])

  const query = search.trim().toLowerCase()
  const selectedSite = sites.some(site => site.site_id === siteFilter) ? siteFilter : ''
  const scoped = rows.filter(({ account, site }) => {
    if (selectedSite && site.site_id !== selectedSite) return false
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
        const ta = nextDue(a.site, a.account) ?? Number.MAX_SAFE_INTEGER
        const tb = nextDue(b.site, b.account) ?? Number.MAX_SAFE_INTEGER
        if (ta !== tb) return ta - tb
      }
      return a.account.name.localeCompare(b.account.name, 'zh-CN')
    })
  }, [filtered, sortBy, balances])
  const paging = usePagination(matches.length)
  function resetFilters() {
    setSearch('')
    setSiteFilter('')
    setSortBy('name')
    replaceRouteParams('/accounts', { status: '' })
    paging.setPage(1)
  }

  return (
    <>
      <PageHead title="账号总览">
        {rows.length > 0 && <>
          <ListSearch label="搜索账号" placeholder="搜索账号或站点" value={search} onChange={(value) => {
            setSearch(value)
            paging.setPage(1)
          }} />
          <Button className="account-filter-toggle with-sidebar:hidden" size="icon" variant="outline" aria-label="筛选和排序"
            aria-controls="account-controls" aria-expanded={filtersOpen} data-active={!!selectedSite || sortBy !== 'name'}
            onClick={() => setFiltersOpen(!filtersOpen)}><ListFilter /></Button>
        </>}
      </PageHead>
      <Card asChild><section className="panel accounts-panel">
        {rows.length > 0 && <div className="account-toolbar">
          <StatTiles
            ariaLabel="按今日状态筛选"
            selected={status}
            onSelect={key => { replaceRouteParams('/accounts', { status: key === 'all' ? '' : key }); paging.setPage(1) }}
            tiles={[
              { key: 'all', label: statuses.all, count: counts.all, tone: 'neutral' },
              { key: 'pending', label: statuses.pending, count: counts.pending, tone: 'info' },
              { key: 'done', label: statuses.done, count: counts.done, tone: 'success' },
              { key: 'attention', label: statuses.attention, count: counts.attention, tone: 'warning' },
            ] satisfies StatTile<Status>[]}
          />
          <div className="account-controls" id="account-controls" data-open={filtersOpen}>
            {sites.length > 1 && (
              <NativeSelect aria-label="按站点筛选" value={selectedSite} onChange={e => { setSiteFilter(e.target.value); paging.setPage(1) }}>
                <option value="">全部站点</option>
                {sites.map(site => <option key={site.site_id} value={site.site_id}>{site.name}</option>)}
              </NativeSelect>
            )}
            <NativeSelect aria-label="排序方式" value={sortBy} onChange={e => { setSortBy(e.target.value as SortMode); paging.setPage(1) }}>
              <option value="name">名称排序</option>
              <option value="balance_desc">余额从高到低</option>
              <option value="next_due">下次执行优先</option>
            </NativeSelect>
          </div>
        </div>}
        {!rows.length ? (
          <Empty icon={UsersRound} title="暂无账号">
            <TextLink href="/sites">前往站点添加</TextLink>
          </Empty>
        ) : matches.length === 0 ? (
          <Empty icon={UsersRound} title="无匹配结果">
            <Button variant="outline" size="sm" onClick={resetFilters}><RotateCcw />重置筛选</Button>
          </Empty>
        ) : (
          <div className="table-scroll">
            <Table className="accounts-table" aria-label="全部账号">
              <TableHeader>
                <TableRow>
                  <TableHead>账号</TableHead>
                  <TableHead>站点</TableHead>
                  <TableHead column="status">今日状态</TableHead>
                  <TableHead column="amount">余额（USD）</TableHead>
                  <TableHead column="time">下次执行</TableHead>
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
