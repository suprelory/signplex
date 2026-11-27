import { useState } from 'react'
import {
  ArrowLeft,
  CalendarClock,
  Clock3,
  Globe2,
  KeyRound,
  Pencil,
  Play,
  Plus,
  Search,
  Unplug,
  UserRound,
  UsersRound,
  Waypoints,
} from 'lucide-react'
import { accountPath, api, clock, eligible, label, planLabel, sitePath } from './api'
import type { Account, Batch, SiteView } from './api'
import { SiteTable } from './dashboard'
import { Empty, Enabled, PageHead, PanelHead, PauseIcon, SiteIcon, StateTag, TextLink } from './ui'
import type { Controls } from './ui'

export function Sites({ sites, ui }: { sites: SiteView[]; ui: Controls }) {
  const [search, setSearch] = useState('')
  const query = search.trim().toLowerCase()
  const matches = sites.filter((s) => (s.name + ' ' + s.base_url).toLowerCase().includes(query))
  return (
    <>
      <PageHead title="站点与账号" sub="管理 new-api 站点，以及各站点下的独立账号">
        <button className="primary" onClick={() => ui.open({ kind: 'site' })}>
          <Plus />
          添加站点
        </button>
      </PageHead>
      <section className="panel">
        <PanelHead title={'全部站点 · ' + sites.length} icon={Globe2}>
          {sites.length > 0 && (
            <label className="search">
              <Search size={16} />
              <input
                aria-label="搜索站点"
                type="search"
                placeholder="搜索名称或地址"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
            </label>
          )}
        </PanelHead>
        {matches.length ? (
          <SiteTable sites={matches} />
        ) : (
          <Empty
            icon={Globe2}
            title={search ? '没有匹配的站点' : '还没有站点'}
            detail={search ? '试试其他名称或站点地址。' : '添加站点地址后，即可在站点下配置多个账号。'}
          />
        )}
      </section>
    </>
  )
}

function execute(ui: Controls, site: SiteView, account?: Account) {
  const base = account ? accountPath(site, account) : sitePath(site)
  ui.act(base + '/runs', async () => {
    const batch = await api<Batch>(base + '/runs', 'POST')
    ui.open({ kind: 'batch', batch })
  })
}
function toggle(ui: Controls, site: SiteView, account?: Account) {
  const entity = account ?? site
  const path = account ? accountPath(site, account) : sitePath(site)
  ui.act(path, async () => {
    await api(path, 'PATCH', { enabled: !entity.enabled })
    ui.notify(entity.name + (entity.enabled ? ' 已暂停' : ' 已启用'))
  })
}

function AccountCard({ site, account, ui }: { site: SiteView; account: Account; ui: Controls }) {
  const path = accountPath(site, account)
  const on = site.enabled && account.enabled
  return (
    <article className="account-card">
      <div className="account-head">
        <span className="account-icon">
          <UserRound size={18} />
        </span>
        <div>
          <h3>{account.name}</h3>
          <small>凭据 v{account.credential_version}</small>
        </div>
        <Enabled on={account.enabled} />
      </div>
      <dl className="account-info">
        <div>
          <dt>今日状态</dt>
          <dd>
            <StateTag value={site.today[account.account_id]} />
          </dd>
        </div>
        <div>
          <dt>签到计划</dt>
          <dd>
            {planLabel(account.cron_override || site.default_cron)}
            {!account.cron_override && <small> · 继承</small>}
          </dd>
        </div>
        <div>
          <dt>下次执行</dt>
          <dd>
            {account.next_due_at && on ? clock(account.next_due_at, site.timezone, true) : '已暂停'}
          </dd>
        </div>
      </dl>
      <div className="card-actions">
        <button
          className="secondary compact"
          disabled={!!ui.busy || !on}
          onClick={() => execute(ui, site, account)}
        >
          <Play />
          {ui.busy === path + '/runs' ? '签到中…' : '立即签到'}
        </button>
        <button
          className="quiet"
          disabled={!!ui.busy}
          onClick={() =>
            ui.act(path + '/test', async () => {
              const { status } = await api<{ status: string }>(path + '/test', 'POST')
              ui.notify(
                account.name + ' · ' + label(status),
                !['ready', 'already_signed'].includes(status),
              )
            })
          }
        >
          <Unplug />
          {ui.busy === path + '/test' ? '测试中…' : '测试连接'}
        </button>
      </div>
      <div className="card-foot">
        <button onClick={() => ui.open({ kind: 'account', site, account })}>
          <Pencil />
          编辑
        </button>
        <button onClick={() => ui.open({ kind: 'token', site, account })}>
          <KeyRound />
          更换凭据
        </button>
        <button disabled={!!ui.busy} onClick={() => toggle(ui, site, account)}>
          <PauseIcon enabled={account.enabled} />
          {account.enabled ? '暂停' : '启用'}
        </button>
      </div>
    </article>
  )
}

export function SiteDetail({ site, ui }: { site: SiteView; ui: Controls }) {
  return (
    <>
      <a className="back" href="#/sites">
        <ArrowLeft size={15} />
        全部站点
      </a>
      <PageHead title={site.name} sub={site.base_url}>
        <button className="secondary" onClick={() => ui.open({ kind: 'site', site })}>
          <Pencil />
          编辑站点
        </button>
        <button
          className="primary"
          disabled={!!ui.busy || !eligible(site).length}
          onClick={() => execute(ui, site)}
        >
          <Play />
          {ui.busy === sitePath(site) + '/runs' ? '签到中…' : '站点签到'}
        </button>
      </PageHead>
      <section className="site-strip">
        <div>
          <span>站点类型</span>
          <strong>new-api</strong>
        </div>
        <div>
          <span>站点时区</span>
          <strong>{site.timezone}</strong>
        </div>
        <div>
          <span>默认签到计划</span>
          <strong>{planLabel(site.default_cron)}</strong>
        </div>
        <div>
          <span>站点状态</span>
          <Enabled on={site.enabled} />
        </div>
        <button className="quiet" disabled={!!ui.busy} onClick={() => toggle(ui, site)}>
          <PauseIcon enabled={site.enabled} />
          {site.enabled ? '暂停站点' : '启用站点'}
        </button>
      </section>
      <section className="panel">
        <PanelHead title={'站内账号 · ' + site.accounts.length} icon={UsersRound}>
          <button className="secondary compact" onClick={() => ui.open({ kind: 'account', site })}>
            <Plus />
            添加账号
          </button>
        </PanelHead>
        {!site.enabled && <div className="inline-note">站点已暂停，所属账号的签到计划已暂停执行。</div>}
        {site.accounts.length ? (
          <div className="account-grid">
            {site.accounts.map((account) => (
              <AccountCard key={account.account_id} {...{ site, account, ui }} />
            ))}
          </div>
        ) : (
          <Empty
            icon={UsersRound}
            title="添加第一个账号"
            detail="每个账号使用独立 PAT，可继承站点计划或单独设置时间。"
          />
        )}
      </section>
    </>
  )
}

export function Schedules({ sites, ui }: { sites: SiteView[]; ui: Controls }) {
  return (
    <>
      <PageHead title="签到计划" sub="执行时间按各站点时区显示，账号可继承或覆盖站点计划" />
      {!sites.length && (
        <section className="panel">
          <Empty icon={CalendarClock} title="暂无签到计划" detail="先创建站点并设置默认签到时间。">
            <button className="secondary compact" onClick={() => ui.open({ kind: 'site' })}>
              <Plus />
              添加站点
            </button>
          </Empty>
        </section>
      )}
      {sites.map((site) => (
        <section className="panel schedule-panel" key={site.site_id}>
          <div className="panel-heading">
            <a className="identity" href={'#/sites/' + site.site_id}>
              <SiteIcon site={site} />
              <span>
                <strong>{site.name}</strong>
                <small>{site.timezone}</small>
              </span>
            </a>
            <button className="quiet" onClick={() => ui.open({ kind: 'site', site })}>
              <Pencil />
              编辑站点计划
            </button>
          </div>
          <div className="schedule-default">
            <Waypoints size={15} /> 默认计划 <strong>{planLabel(site.default_cron)}</strong>
            <Enabled on={site.enabled} />
          </div>
          {site.accounts.length ? (
            <div className="table-scroll">
              <table>
                <thead>
                  <tr>
                    <th>账号</th>
                    <th>计划来源</th>
                    <th>签到时间</th>
                    <th>下次执行</th>
                    <th aria-label="操作" />
                  </tr>
                </thead>
                <tbody>
                  {site.accounts.map((a) => (
                    <tr key={a.account_id}>
                      <td>
                        <strong>{a.name}</strong>
                      </td>
                      <td>{a.cron_override ? '账号自定义' : '继承站点'}</td>
                      <td>{planLabel(a.cron_override || site.default_cron)}</td>
                      <td>
                        {a.next_due_at && site.enabled && a.enabled
                          ? clock(a.next_due_at, site.timezone, true)
                          : '已暂停'}
                      </td>
                      <td>
                        <button
                          className="quiet"
                          onClick={() => ui.open({ kind: 'account', site, account: a })}
                        >
                          <Clock3 />
                          修改计划
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <div className="inline-note">
              尚无账号使用此计划。<TextLink href={'#/sites/' + site.site_id}>管理账号</TextLink>
            </div>
          )}
        </section>
      ))}
    </>
  )
}
