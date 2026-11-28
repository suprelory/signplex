import {
  Activity,
  ArrowRight,
  BadgeCheck,
  CalendarClock,
  CheckCheck,
  ChevronRight,
  Clock3,
  Globe2,
  Plus,
  Radio,
  UsersRound,
} from 'lucide-react'
import type { LucideIcon } from 'lucide-react'
import { clock, completed, eligible, number, planLabel, siteKindLabels, upcoming } from './api'
import type { DayActivity, Overview, SiteView } from './api'
import { Empty, Enabled, PageHead, PanelHead, SiteIcon, TextLink } from './ui'
import type { Controls } from './ui'

export function SiteTable({ sites, showKind = false }: { sites: SiteView[]; showKind?: boolean }) {
  return (
    <div className="table-scroll">
      <table>
        <thead>
          <tr>
            <th>站点名称</th>
            {showKind && <th>站点类型</th>}
            <th>状态</th>
            <th>今日完成 / 启用账号</th>
            <th>默认计划</th>
            <th aria-label="站点详情" />
          </tr>
        </thead>
        <tbody>
          {sites.map((site) => {
            const accounts = eligible(site)
            return (
              <tr key={site.site_id}>
                <td>
                  <a className="identity" href={'#/sites/' + site.site_id}>
                    <SiteIcon site={site} />
                    <span>
                      <strong>{site.name}</strong>
                      <small>{site.base_url}</small>
                    </span>
                  </a>
                </td>
                {showKind && <td>{siteKindLabels[site.kind]}</td>}
                <td>
                  <Enabled on={site.enabled} />
                </td>
                <td className="numeric">
                  {accounts.filter((a) => completed(site.today[a.account_id])).length}{' '}
                  <span className="muted">/ {accounts.length}</span>
                </td>
                <td>{planLabel(site.default_cron, site.random_delay_minutes)}</td>
                <td>
                  <a
                    className="icon-button"
                    aria-label={'管理 ' + site.name}
                    href={'#/sites/' + site.site_id}
                  >
                    <ChevronRight size={17} />
                  </a>
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

function Metric({
  icon: Icon,
  tone,
  title,
  value,
  note,
}: {
  icon: LucideIcon
  tone: string
  title: string
  value: number
  note: string
}) {
  return (
    <article className="metric">
      <span className={'metric-icon ' + tone}>
        <Icon size={21} />
      </span>
      <div>
        <h2>{title}</h2>
        <div className="metric-value">{number(value)}</div>
      </div>
      <small>{note}</small>
    </article>
  )
}

function ActivityChart({ days }: { days: DayActivity[] }) {
  const max = Math.max(2, Math.ceil(Math.max(...days.map((d) => d.total)) / 2) * 2)
  const total = days.reduce((n, d) => n + d.total, 0)
  return (
    <section className="activity-panel">
      <div className="activity-head">
        <h2>
          <Activity size={19} />
          签到活动
        </h2>
        <span className="range">近 7 天</span>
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
            const tip = `${dayLabel} · 已完成 ${day.completed} / 共 ${day.total}`
            return (
              <div className="plot-column" key={i} role="img" aria-label={tip} title={tip}>
                <div className="bars" style={{ height: (day.total * 100) / max + '%' }}>
                  {day.total > 0 && (
                    <div
                      className="bar-done"
                      style={{ height: (day.completed * 100) / day.total + '%' }}
                    />
                  )}
                </div>
                <span className={'x-tick ' + (i === 6 ? 'current' : '')}>{dayLabel}</span>
              </div>
            )
          })}
        </div>
      </div>
      <div className="legend">
        <span>
          <i />
          已完成
        </span>
        <span>
          <i />
          未完成
        </span>
      </div>
    </section>
  )
}

export function Dashboard({ data, ui }: { data: Overview; ui: Controls }) {
  const { sites } = data
  const enabled = sites.flatMap(eligible)
  const all = sites.reduce((n, site) => n + site.accounts.length, 0)
  const done = sites.reduce(
    (n, site) => n + eligible(site).filter((a) => completed(site.today[a.account_id])).length,
    0,
  )
  const next = upcoming(sites).slice(0, 3)
  return (
    <>
      <PageHead title="签到总览" sub="今日签到进度按各站点的当地日期统计">
        <button className="primary" onClick={() => ui.open({ kind: 'site' })}>
          <Plus />
          添加站点
        </button>
      </PageHead>
      <div className="metrics">
        <Metric
          title="接入站点"
          value={sites.length}
          note={`${sites.filter((s) => s.enabled).length} 个已启用`}
          icon={Globe2}
          tone="violet"
        />
        <Metric
          title="启用账号"
          value={enabled.length}
          note={`共 ${all} 个账号`}
          icon={UsersRound}
          tone="blue"
        />
        <Metric
          title="今日已签"
          value={done}
          note={enabled.length ? `完成率 ${Math.round((done * 100) / enabled.length)}%` : '暂无启用账号'}
          icon={BadgeCheck}
          tone="mint"
        />
      </div>
      <div className="dashboard-grid">
        <ActivityChart days={data.activity} />
        <section className="panel upcoming">
          <PanelHead title="即将执行" icon={CalendarClock}>
            <TextLink href="#/accounts">查看账号计划</TextLink>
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
                  <time>{clock(at, site.timezone, true)}</time>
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
        </section>
      </div>
      <section className="panel">
        <PanelHead title="站点概览" icon={Radio}>
          <TextLink href="#/sites">管理站点</TextLink>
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
            <button className="secondary" onClick={() => ui.open({ kind: 'site' })}>
              创建站点
              <ArrowRight size={15} />
            </button>
          </div>
        )}
      </section>
    </>
  )
}
