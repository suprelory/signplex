import { useLayoutEffect, useRef, useState } from 'react'
import { Card } from '@/components/ui/card'
import {
  Activity,
  CircleAlert,
  KeyRound,
  ListTree,
  RotateCw,
  ArrowRight,
  BadgeCheck,
  CalendarClock,
  CheckCheck,
  Clock3,
  Globe2,
  Plus,
  Radio,
  UsersRound,
  Wallet,
} from 'lucide-react'
import type { LucideIcon } from 'lucide-react'
import { accountPath, completed, eligible, formatUSD, needsAttention, number, upcoming } from './api'
import type { DayActivity, SiteView } from './api'
import { Empty, PageHead, PanelHead, RouteLink, StateTag, TextLink } from './ui'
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
  tone,
  title,
  value,
  note,
  href,
  progress,
}: {
  icon: LucideIcon
  tone: string
  title: string
  value: string
  note: string
  href?: string
  progress?: number
}) {
  const inner = <>
    <div className="metric-head">
      <h2>{title}</h2>
      <div className="metric-value">{value}</div>
      <span className={'metric-icon ' + tone}>
        <Icon size={21} />
      </span>
    </div>
    <div className="metric-foot">
      {progress !== undefined && (
        <div className="metric-bar" aria-hidden="true">
          <span style={{ width: Math.max(0, Math.min(100, progress)) + '%' }} />
        </div>
      )}
      <small>{note}</small>
    </div>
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
        <h2>
          <Activity size={19} />
          签到活动
        </h2>
        <div className="head-actions">
          <span className="range">近 7 天</span>
          <TextLink href="/runs">执行记录</TextLink>
        </div>
      </div>
      <div className="chart-summary">
        <span>{number(total)}</span>
        <small>次签到任务</small>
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
  if (rows.length === 0) {
    return (
      <section className="panel attention-panel is-clear">
        <div className="attention-clear-copy">
          <BadgeCheck size={18} />
          <strong>今日状态正常</strong>
          <small>没有需要人工处理的异常账号。</small>
        </div>
        <TextLink href="/accounts">全部账号</TextLink>
      </section>
    )
  }
  return <section className="panel attention-panel">
    <PanelHead title={`需处理 · ${rows.length}`} icon={CircleAlert} />
    <ul>
      {rows.map(({ site, account }) => {
        const path = accountPath(site, account)
        const id = site.today_run_ids?.[account.account_id]
        return <li key={path}>
          <div className="attention-identity"><strong>{account.name}</strong><small>{site.name}</small></div>
          <StateTag value={site.today[account.account_id]} />
          <div className="head-actions">
            <Button size="sm" variant="ghost" disabled={!id} onClick={() => id && ui.open({ kind: 'run', id })}><ListTree />查看记录</Button>
            <Button size="sm" variant="ghost" disabled={resourceBusy(ui.busy, path)} onClick={() => ui.open({ kind: 'token', site, account })}><KeyRound />更换凭据</Button>
            <Button size="sm" variant="outline" disabled={!site.enabled || !account.enabled || resourceBusy(ui.busy, path, runOperation(site, account))}
              onClick={() => execute(ui, site, account)}><RotateCw />重新签到</Button>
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
  const enabled = sites.flatMap(eligible)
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
      <PageHead title="签到总览" sub="今日签到进度按各站点的当地日期统计">
        <Button variant="default" onClick={() => open({ kind: 'site' })}>
          <Plus />
          添加站点
        </Button>
      </PageHead>
      <div className="metrics" ref={metrics}>
        <Metric
          title="接入站点"
          value={number(sites.length)}
          note={`${sites.filter((s) => s.enabled).length} 个已启用`}
          icon={Globe2}
          tone="violet"
          href="/sites"
        />
        <Metric
          title="启用账号"
          value={number(enabled.length)}
          note={`共 ${all} 个账号`}
          icon={UsersRound}
          tone="blue"
          href="/accounts"
        />
        <Metric
          title="今日已签"
          value={number(done)}
          note={enabled.length ? `完成率 ${rate}%` : '暂无启用账号'}
          icon={BadgeCheck}
          tone="mint"
          href="/accounts?status=done"
          progress={enabled.length ? rate : undefined}
        />
        <Metric
          title="账户总余额"
          value={balanceCount ? formatUSD(balanceSum.toFixed(2)) : '—'}
          note={balanceCount ? `已统计 ${balanceCount} 个账号` : '等待签到后同步'}
          icon={Wallet}
          tone="tint-3"
          href="/accounts"
        />
      </div>
      <AttentionAccounts sites={sites} />
      <div className="dashboard-grid">
        <ActivityChart days={data.activity} />
        <Card asChild><section className="panel upcoming">
          <PanelHead title="即将执行" icon={CalendarClock}>
            <TextLink href="/accounts">查看账号计划</TextLink>
          </PanelHead>
          {next.length ? (
            <ol className="agenda">
              {next.map(({ site, account, at }) => (
                <li key={account.account_id}>
                  <span className="time-icon">
                    <Clock3 size={17} />
                  </span>
                  <div>
                    <strong>{account.name}</strong>
                    <small>
                      {site.name} · {site.timezone}
                    </small>
                  </div>
                  <RelativeTime at={at} zone={site.timezone} now={now} />
                </li>
              ))}
            </ol>
          ) : (
            <Empty
              icon={Clock3}
              title="暂无待执行计划"
              detail="启用账号后，下次签到时间会显示在这里。"
            />
          )}
        </section></Card>
      </div>
      <Card asChild><section className="panel">
        <PanelHead title="站点概览" icon={Radio}>
          <TextLink href="/sites">管理站点</TextLink>
        </PanelHead>
        {sites.length ? (
          <SiteTable sites={sites.slice(0, 5)} />
        ) : (
          <div className="onboard">
            <div className="onboard-icon">
              <Globe2 size={30} />
              <span>
                <CheckCheck size={14} />
              </span>
            </div>
            <div>
              <h3>接入第一个站点</h3>
              <p>选择站点类型并填入地址，再为每个账号配置凭据。</p>
            </div>
            <Button variant="outline" onClick={() => open({ kind: 'site' })}>
              创建站点
              <ArrowRight size={15} />
            </Button>
          </div>
        )}
      </section></Card>
    </>
  )
}
