import { useState } from 'react'
import {
  ArrowLeft,
  Globe2,
  KeyRound,
  Pencil,
  Play,
  Plus,
  Trash2,
  Unplug,
  UserRound,
  UsersRound,
} from 'lucide-react'
import { accountPath, api, clock, eligible, label, planLabel, resultLabel, siteKindLabels, sitePath } from './api'
import type { Account, AccountTest, Batch, SiteView } from './api'
import { SiteTable } from './dashboard'
import { Pagination, usePagination } from './pagination'
import { Empty, Enabled, ListSearch, PageHead, PanelHead, PauseIcon, SiteIcon, StateTag, useProxy } from './ui'
import type { Controls } from './ui'

export function Sites({ sites, ui }: { sites: SiteView[]; ui: Controls }) {
  const [search, setSearch] = useState('')
  const query = search.trim().toLowerCase()
  const matches = sites.filter((s) => (s.name + ' ' + s.base_url).toLowerCase().includes(query))
  const paging = usePagination(matches.length)
  return (
    <>
      <PageHead title="站点与账号" sub="管理站点、账号凭据和签到计划">
        <button className="primary" onClick={() => ui.open({ kind: 'site' })}>
          <Plus />
          添加站点
        </button>
      </PageHead>
      <section className="panel">
        <PanelHead title={'全部站点 · ' + sites.length} icon={Globe2}>
          {sites.length > 0 && (
            <ListSearch label="搜索站点" placeholder="搜索名称或地址" value={search} onChange={(value) => {
              setSearch(value)
              paging.setPage(1)
            }} />
          )}
        </PanelHead>
        {matches.length ? (
          <SiteTable sites={matches.slice(paging.offset, paging.offset + paging.pageSize)} showKind />
        ) : (
          <Empty
            icon={Globe2}
            title={query ? '没有匹配的站点' : '还没有站点'}
            detail={query ? '试试其他名称或站点地址。' : '添加站点地址后，即可在站点下配置多个账号。'}
          />
        )}
        <Pagination {...paging} />
      </section>
    </>
  )
}

export function execute(ui: Controls, site: SiteView, account?: Account) {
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

export function remove(ui: Controls, site: SiteView, account?: Account) {
  const prompt = account
    ? `删除「${site.name}」下的账号「${account.name}」？\n\n将永久删除该账号的凭据、签到记录和关联通知记录，此操作无法撤销。`
    : `删除站点「${site.name}」？\n\n将永久删除该站点及其全部 ${site.accounts.length} 个账号、凭据、签到记录和关联通知记录，此操作无法撤销。`
  if (!window.confirm(prompt)) return
  const path = account ? accountPath(site, account) : sitePath(site)
  ui.act('delete-' + path, async () => {
    await api(path, 'DELETE')
    ui.notify((account ? '账号「' + account.name : '站点「' + site.name) + '」已删除')
    if (!account) window.location.hash = '/sites'
  })
}

function AccountCard({ site, account, ui }: { site: SiteView; account: Account; ui: Controls }) {
  const proxy = useProxy(account.proxy_id || site.proxy_id)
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
        {site.kind === 'agentrouter' && <>
          <div><dt>登录会话</dt><dd>{label(account.session_status)}</dd></div>
          {account.verified_user_id && <div><dt>已核实用户 ID</dt><dd>{account.verified_user_id}</dd></div>}
          {account.last_login_result && <div><dt>上次登录结果</dt><dd>{label(account.last_login_result)}</dd></div>}
          <div><dt>最近成功登录</dt><dd>{account.last_login_at ? clock(account.last_login_at, site.timezone, 'full') : '尚无记录'}</dd></div>
        </>}
        {site.kind === 'anyrouter' && <>
          <div><dt>账号凭据</dt><dd>{account.anyrouter_auth === 'bearer' ? '旧版访问令牌' : 'Cookie'} · {label(account.cookie_status)}</dd></div>
          <div><dt>站点用户 ID</dt><dd>{account.remote_user_id || '待填写'}<small> · New-Api-User</small></dd></div>
          {account.verified_user_id && <div><dt>已核实用户 ID</dt><dd>{account.verified_user_id}</dd></div>}
          {account.cookie_updated_at && <div><dt>凭据更新</dt><dd>{clock(account.cookie_updated_at, site.timezone, 'full')}</dd></div>}
        </>}
        {site.kind === 'sub2api' && <>
          <div><dt>会话续期</dt><dd>{account.needs_credentials ? '需更换凭据' : account.has_refresh_token ? '自动刷新' : '手动续期'}</dd></div>
          <div><dt>令牌到期</dt><dd>{account.token_expires_at ? clock(account.token_expires_at / 1000, site.timezone, 'full') : '未知'}</dd></div>
          {account.refresh_result && <div><dt>会话状态</dt><dd>{label(account.refresh_result)}{account.last_refresh_at && <small> · 上次刷新 {clock(account.last_refresh_at / 1000, site.timezone, true)}</small>}</dd></div>}
        </>}
        {site.kind === 'custom-http' && <>
          <div><dt>账号凭据</dt><dd>{(site.custom_http?.credential_fields ?? []).map(field => (field.label || field.name) + (account.custom_credential_fields?.includes(field.name) ? ' · 已配置' : field.required ? ' · 待填写' : ' · 可选')).join('、') || '无需凭据'}</dd></div>
          <div><dt>签到确认</dt><dd>{site.custom_http?.status ? '查询签到状态' : '提交回执'}</dd></div>
        </>}
        <div><dt>代理配置</dt><dd>{proxy?.name ?? '默认网络'}{!account.proxy_id && <small> · 继承</small>}</dd></div>
        <div>
          <dt>今日状态</dt>
          <dd>
            <StateTag value={site.today[account.account_id]} />
          </dd>
        </div>
        <div>
          <dt>签到计划</dt>
          <dd>
            {planLabel(account.cron_override || site.default_cron, site.random_delay_minutes)}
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
          {ui.busy === path + '/runs' ? '签到中…' : site.kind === 'agentrouter' ? '登录并签到' : '立即签到'}
        </button>
        <button
          className="quiet"
          disabled={!!ui.busy}
          onClick={() =>
            ui.act(path + '/test', async () => {
              const { status, http_status, endpoint, detail, challenge, field, value, day, session_valid, verified_user_id, has_status_query } = await api<AccountTest>(path + '/test', 'POST')
              const matched = field && (value === undefined ? field : field + ' = ' + JSON.stringify(value))
              ui.notify(
                [account.name, session_valid && status !== 'session_valid' && '会话有效', resultLabel(status, challenge), endpoint && 'GET ' + endpoint, verified_user_id && 'ID ' + verified_user_id,
                  session_valid && has_status_query === false && '签到状态由提交回执确认', http_status && 'HTTP ' + http_status, detail, matched, day].filter(Boolean).join(' · '),
                !['ready', 'already_signed', 'session_valid', 'custom_config_valid'].includes(status),
              )
            })
          }
        >
          <Unplug />
          {ui.busy === path + '/test' ? '测试中…' : site.kind === 'agentrouter' ? '测试会话' : '测试连接'}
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
        <button className="danger" disabled={!!ui.busy} onClick={() => remove(ui, site, account)}>
          <Trash2 />
          删除
        </button>
      </div>
    </article>
  )
}

export function SiteDetail({ site, ui }: { site: SiteView; ui: Controls }) {
  const proxy = useProxy(site.proxy_id)
  const paging = usePagination(site.accounts.length)
  return (
    <>
      <a className="back" href="#/sites">
        <ArrowLeft size={15} />
        全部站点
      </a>
      <PageHead
        title={
          <span className="identity">
            <SiteIcon site={site} />
            <span>{site.name}</span>
          </span>
        }
        sub={site.base_url}
      >
        <button className="secondary danger" disabled={!!ui.busy} onClick={() => remove(ui, site)}>
          <Trash2 />
          删除站点
        </button>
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
        <div><span>代理配置</span><strong>{proxy?.name ?? '默认网络'}</strong></div>
        <div>
          <span>站点类型</span>
          <strong>{siteKindLabels[site.kind]}</strong>
        </div>
        <div>
          <span>站点时区</span>
          <strong>{site.timezone}</strong>
        </div>
        <div>
          <span>默认签到计划</span>
          <strong>{planLabel(site.default_cron, site.random_delay_minutes)}</strong>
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
        {site.kind === 'agentrouter' && <p className="inline-note">AgentRouter 登录可能发放当日额度。「测试会话」和余额查询只使用已保存的会话。</p>}
        {!site.enabled && <div className="inline-note">站点已暂停，所属账号的签到计划已暂停执行。</div>}
        {site.accounts.length ? (
          <div className="account-grid">
            {site.accounts.slice(paging.offset, paging.offset + paging.pageSize).map((account) => (
              <AccountCard key={account.account_id} {...{ site, account, ui }} />
            ))}
          </div>
        ) : (
          <Empty
            icon={UsersRound}
            title="添加第一个账号"
            detail="每个账号使用独立凭据，可继承站点计划或单独设置时间。"
          />
        )}
        <Pagination {...paging} />
      </section>
    </>
  )
}
