import { useLayoutEffect, useRef, useState } from 'react'
import { Card } from '@/components/ui/card'
import {
  CircleAlert,
  KeyRound,
  ListTree,
  RotateCw,
  BadgeCheck,
  CalendarClock,
  Globe2,
  Plus,
  Radio,
  UsersRound,
  Wallet,
} from 'lucide-react'
import type { LucideIcon } from 'lucide-react'
import { accountPath, completed, eligible, formatUSD, needsAttention, number, todayState, upcoming } from './api'
import type { DayActivity, SiteView } from './api'
import { Empty, PageHead, PanelHead, RouteLink, SiteIcon, StateTag, TextLink } from './ui'
import { execute, runOperation } from '@/lib/site-actions'
import { SiteTable } from '@/components/site-table'
import { resourceBusy, useControls, useUIStore } from '@/stores/ui'
import { useBalances, useWorkspaceStore } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { RelativeTime, useVisibleNow } from '@/components/time-value'

function fitMetricValue(value: HTMLElement) {
  for (const size of ['', 'var(--text-xl)', 'var(--text-lg)', 'var(--text-base)']) {
    value.style.fontSize = size
    if (value.scrollWidth <= value.clientWidth) return true
  }
  return false
}

function observeMetrics(grid: HTMLElement) {
  // A long balance can take space from the other columns, so fit it first.
  const values = Array.from(grid.querySelectorAll<HTMLElement>('.metric-value')).reverse()
  function fit() {
    // Try the original layout again after a resize, font load or balance change.
    for (const value of values) {
      value.removeAttribute('data-wide')
      value.style.whiteSpace = ''
    }
    for (const value of values) {
      if (fitMetricValue(value)) continue
      value.setAttribute('data-wide', '')
      if (!fitMetricValue(value)) value.style.whiteSpace = 'normal'
    }
  }
  fit()
  let width = grid.clientWidth
  const observer = new ResizeObserver(() => {
    if (width === grid.clientWidth) return
    width = grid.clientWidth
    fit()
  })
  observer.observe(grid)
  document.fonts.addEventListener('loadingdone', fit)
  return () => {
    observer.disconnect()
    document.fonts.removeEventListener('loadingdone', fit)
  }
}

function Metric({
  icon: Icon,
  title,
  value,
  note,
  href,
  progress,
}: {
  icon: LucideIcon
  title: string
  value: string
  note?: string
  href?: string
  progress?: number
}) {
  const inner = <>
    <div className="metric-head">
      <h2>{title}</h2>
      <div className="metric-value">{value}</div>
      <span className="metric-icon">
        <Icon size={17} />
      </span>
    </div>
    {progress !== undefined && (
      <div className="metric-bar" role="progressbar" aria-label="今日完成率" aria-valuenow={progress} title={progress + '%'}>
        <span style={{ width: progress + '%' }} />
      </div>
    )}
    {note && <small>{note}</small>}
  </>
  return href ? <RouteLink className="metric" href={href}>{inner}</RouteLink> : <article className="metric">{inner}</article>
}

// Segments stack from the bottom in this order and use the status tag tones.
const activityParts = [
  { key: 'completed', label: '已完成' },
  { key: 'running', label: '进行中' },
  { key: 'attention', label: '需处理' },
  { key: 'failed', label: '失败' },
] as const

function activityCounts(day: DayActivity) {
  const failed = day.failed ?? 0
  const attention = day.attention ?? 0
  return { completed: day.completed, running: Math.max(0, day.total - day.completed - failed - attention), attention, failed }
}

function ActivityChart({ days }: { days: DayActivity[] }) {
  const [focusPart, setFocusPart] = useState<string | null>(null)
  const max = Math.max(2, Math.ceil(Math.max(...days.map((d) => d.total)) / 2) * 2)
  const total = days.reduce((n, d) => n + d.total, 0)
  return (
    <section className="activity-panel">
      <div className="activity-head">
        <h2>近 7 天签到 <small className="numeric">{number(total)} 次</small></h2>
        <TextLink href="/runs">执行记录</TextLink>
      </div>
      <div className="chart">
        <div className="y-axis" aria-hidden="true">
          <span>{max}</span>
          <span>{max / 2}</span>
          <span>0</span>
        </div>
        <div className="plot">
          {days.map((day, i) => {
            const dayLabel = i === 6 ? '今天' : i === 5 ? '昨天' : 6 - i + ' 天前'
            const counts = activityCounts(day)
            const parts = activityParts.filter(part => counts[part.key] > 0)
            const tip = `${dayLabel}：共 ${day.total} 次` + parts.map(part => `，${part.label} ${counts[part.key]}`).join('')
            // Columns take focus on click too, so a tap shows the same tip as hover or the keyboard.
            return (
              <div className={'plot-column' + (i < 2 ? ' tip-start' : i > 4 ? ' tip-end' : '')} key={i} role="img"
                tabIndex={0} aria-label={tip} onClick={event => event.currentTarget.focus()}>
                <div className="bar-slot" style={{ height: (day.total * 100) / max + '%' }}>
                  {day.total > 0 && <span className="bar-total" aria-hidden="true">{day.total}</span>}
                  <div className="bars">
                    {parts.map(part => (
                      <div
                        key={part.key}
                        className={'bar-' + part.key}
                        data-dimmed={focusPart && focusPart !== part.key ? 'true' : undefined}
                        style={{ height: (counts[part.key] * 100) / day.total + '%' }}
                      />
                    ))}
                  </div>
                </div>
                <span className={'x-tick ' + (i === 6 ? 'current' : '')}>{dayLabel}</span>
                <span className="plot-tip">
                  <strong>{dayLabel} · 共 {day.total} 次</strong>
                  {parts.map(part => <span key={part.key}><i className={'swatch-' + part.key} />{part.label} {counts[part.key]}</span>)}
                </span>
              </div>
            )
          })}
        </div>
      </div>
      <div className="legend" role="group" aria-label="状态图例筛选">
        {activityParts.map(part => (
          <button
            key={part.key}
            type="button"
            className={focusPart === part.key ? 'is-selected' : undefined}
            aria-pressed={focusPart === part.key}
            onClick={() => setFocusPart(prev => prev === part.key ? null : part.key)}
          >
            <i className={'swatch-' + part.key} />
            {part.label}
          </button>
        ))}
      </div>
    </section>
  )
}

function AttentionAccounts({ sites }: { sites: SiteView[] }) {
  const ui = useControls()
  const rows = sites.flatMap(site => site.accounts.filter(account => needsAttention(site.today[account.account_id]) && !site.today_retries?.[account.account_id]).map(account => ({ site, account })))
  if (!rows.length) return null
  return <section className="panel attention-panel">
    <h2><CircleAlert size={17} />需处理 · {rows.length}</h2>
    <ul>
      {rows.map(({ site, account }) => {
        const path = accountPath(site, account)
        const id = site.today_run_ids?.[account.account_id]
        return <li key={path}>
          <div className="attention-identity"><strong>{account.name}</strong><small>{site.name}</small></div>
          <StateTag value={site.today[account.account_id]} />
          <div className="head-actions">
            <Button size="sm" variant="ghost" disabled={resourceBusy(ui.busy, path)} onClick={() => ui.open({ kind: 'token', site, account })}><KeyRound />更换凭据</Button>
            <Button size="sm" variant="outline" disabled={!site.enabled || !account.enabled || resourceBusy(ui.busy, path, runOperation(site, account))}
              onClick={() => execute(ui, site, account)}><RotateCw />重新签到</Button>
            {id && <Button size="sm" onClick={() => ui.open({ kind: 'run', id })}><ListTree />查看记录</Button>}
          </div>
        </li>
      })}
    </ul>
  </section>
}

export function Dashboard() {
  const data = useWorkspaceStore(state => state.data)
  const balances = useBalances()
  const open = useUIStore(state => state.open)
  const now = useVisibleNow()
  const metrics = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    if (metrics.current) return observeMetrics(metrics.current)
  }, [data])
  if (!data) return null
  const { sites } = data
  const openSite = () => open({ kind: 'site' })
  if (!sites.length && !data.activity.some(day => day.total)) return <>
    <PageHead title="签到总览" />
    <section className="panel first-site"><Empty icon={Globe2} title="暂无站点">
      <Button onClick={openSite}><Plus />添加站点</Button>
    </Empty></section>
  </>
  const enabled = sites.flatMap(eligible)
  const enabledSites = sites.filter(s => s.enabled).length
  const all = sites.reduce((n, site) => n + site.accounts.length, 0)
  const done = sites.reduce(
    (n, site) => n + eligible(site).filter((a) => completed(site.today[a.account_id])).length,
    0,
  )
  const rate = enabled.length ? Math.round((done * 100) / enabled.length) : 0
  let balanceSum = 0
  let balanceCount = 0
  for (const site of sites) {
    for (const account of site.accounts) {
      const usd = balances[account.account_id]?.balance_usd
      const n = usd != null ? Number(usd) : NaN
      if (Number.isFinite(n)) {
        balanceSum += n
        balanceCount++
      }
    }
  }
  const next = upcoming(sites).slice(0, 3)
  return (
    <>
      <PageHead title="签到总览">
        <Button className="overview-add max-compact:size-9 max-compact:px-0" title="添加站点" onClick={openSite}>
          <Plus /><span className="max-compact:sr-only">添加站点</span>
        </Button>
      </PageHead>
      <div className="metrics" ref={metrics}>
        <Metric
          title="今日已签"
          value={number(done) + ' / ' + number(enabled.length)}
          note={enabled.length ? undefined : '暂无启用账号'}
          icon={BadgeCheck}
          href="/accounts?status=done"
          progress={enabled.length ? rate : undefined}
        />
        <Metric
          title="接入站点"
          value={number(sites.length)}
          note={enabledSites < sites.length ? `启用 ${number(enabledSites)}` : undefined}
          icon={Globe2}
          href="/sites"
        />
        <Metric
          title="启用账号"
          value={number(enabled.length)}
          note={enabled.length < all ? `共 ${number(all)} 个` : undefined}
          icon={UsersRound}
          href="/accounts"
        />
        <Metric
          title="账户总余额"
          value={balanceCount ? formatUSD(balanceSum.toFixed(2)) : '—'}
          note={balanceCount < all ? `已统计 ${number(balanceCount)} / ${number(all)}` : undefined}
          icon={Wallet}
          href="/accounts"
        />
      </div>
      <AttentionAccounts sites={sites} />
      <div className="dashboard-grid">
        <ActivityChart days={data.activity} />
        <Card asChild><section className="panel upcoming">
          <PanelHead title="即将执行" icon={CalendarClock}>
            <TextLink href="/accounts">全部账号</TextLink>
          </PanelHead>
          {next.length ? (
            <ol className="agenda">
              {next.map(({ site, account, at }) => (
                <li key={account.account_id}>
                  <SiteIcon site={site} />
                  <div>
                    <strong>{account.name}</strong>
                    <small>{site.name}{site.today_retries?.[account.account_id] != null &&
                      (todayState(site, account.account_id) === 'waiting_day' ? ' · 换日核对' : ' · 重试')}</small>
                  </div>
                  <RelativeTime at={at} zone={site.timezone} now={now} />
                </li>
              ))}
            </ol>
          ) : (
            <Empty icon={CalendarClock} title="暂无待执行计划" />
          )}
        </section></Card>
      </div>
      <Card asChild><section className="panel">
        <PanelHead title="站点概览" icon={Radio}>
          <TextLink href="/sites">管理站点</TextLink>
        </PanelHead>
        {sites.length ? <SiteTable sites={sites.slice(0, 5)} /> : <Empty icon={Globe2} title="暂无站点" />}
      </section></Card>
    </>
  )
}
