import { Card } from '@/components/ui/card'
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
import { accountPath, api, clock, eligible, label, planLabel, resultLabel, running, siteKindLabels, sitePath } from './api'
import type { Account, AccountTest, SiteView } from './api'
import { SiteTable } from '@/components/site-table'
import { execute, remove, runOperation } from '@/lib/site-actions'
import { Pagination, usePagination } from './pagination'
import { Empty, Enabled, ListSearch, PageHead, PanelHead, PauseIcon, SiteIcon, StateTag } from './ui'
import { resourceBusy, useControls, type Controls } from '@/stores/ui'
import { useProxy, useSites } from '@/stores/workspace'
import { Button } from '@/components/ui/button'

export function Sites() {
  const sites = useSites()
  const ui = useControls()
  const [search, setSearch] = useState('')
  const query = search.trim().toLowerCase()
  const matches = sites.filter((s) => (s.name + ' ' + s.base_url).toLowerCase().includes(query))
  const paging = usePagination(matches.length)
  return (
    <>
      <PageHead title="站点与账号" sub="管理站点、账号凭据和签到计划">
        <Button variant="default" onClick={() => ui.open({ kind: 'site' })}>
          <Plus />
          添加站点
        </Button>
      </PageHead>
      <Card asChild><section className="panel">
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
      </section></Card>
    </>
  )
}

function toggle(ui: Controls, site: SiteView, account?: Account) {
  const entity = account ?? site
  const path = account ? accountPath(site, account) : sitePath(site)
  ui.act(path, async () => {
    await api(path, 'PATCH', { enabled: !entity.enabled })
    ui.notify(entity.name + (entity.enabled ? ' 已暂停' : ' 已启用'))
  })
}

function AccountCard({ site, account }: { site: SiteView; account: Account }) {
  const ui = useControls()
  const proxy = useProxy(account.proxy_id || site.proxy_id)
  const path = accountPath(site, account)
  const on = site.enabled && account.enabled
  const working = ui.busy.get(path)?.kind === 'run' || running(site.today[account.account_id])
  const busy = working || resourceBusy(ui.busy, path)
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
          <div><dt>账号凭据</dt><dd>Access Token · {label(account.session_status)}</dd></div>
          <div><dt>站点用户 ID</dt><dd>{account.remote_user_id || '待填写'}<small> · New-Api-User</small></dd></div>
          {account.verified_user_id && <div><dt>已核实用户 ID</dt><dd>{account.verified_user_id}</dd></div>}
          {account.credential_updated_at && <div><dt>凭据更新</dt><dd>{clock(account.credential_updated_at, site.timezone, 'full')}</dd></div>}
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
        <Button
          variant="outline" size="sm"
          disabled={!on || working || resourceBusy(ui.busy, path, runOperation(site, account))}
          onClick={() => execute(ui, site, account)}
        >
          <Play />
          {working ? '签到中…' : site.kind === 'agentrouter' ? '登录并签到' : '立即签到'}
        </Button>
        <Button
          variant="ghost" size="inline"
          disabled={busy}
          onClick={() =>
            ui.act(path, async () => {
              const { status, http_status, endpoint, detail, challenge, field, value, day, session_valid, verified_user_id, has_status_query } = await api<AccountTest>(path + '/test', 'POST')
              const matched = field && (value === undefined ? field : field + ' = ' + JSON.stringify(value))
              ui.notify(
                [account.name, session_valid && status !== 'session_valid' && '会话有效', resultLabel(status, challenge), endpoint && 'GET ' + endpoint, verified_user_id && 'ID ' + verified_user_id,
                  session_valid && has_status_query === false && '签到状态由提交回执确认', http_status && 'HTTP ' + http_status, detail, matched, day].filter(Boolean).join(' · '),
                !['ready', 'already_signed', 'session_valid', 'custom_config_valid'].includes(status),
              )
            }, { kind: 'test' })
          }
        >
          <Unplug />
          {ui.busy.get(path)?.kind === 'test' ? '测试中…' : site.kind === 'agentrouter' ? '测试会话' : '测试连接'}
        </Button>
      </div>
      <div className="card-foot">
        <Button variant="ghost" size="inline" disabled={busy} onClick={() => ui.open({ kind: 'account', site, account })}>
          <Pencil />
          编辑
        </Button>
        <Button variant="ghost" size="inline" disabled={busy} onClick={() => ui.open({ kind: 'token', site, account })}>
          <KeyRound />
          更换凭据
        </Button>
        <Button variant="ghost" size="inline" disabled={busy} onClick={() => toggle(ui, site, account)}>
          <PauseIcon enabled={account.enabled} />
          {account.enabled ? '暂停' : '启用'}
        </Button>
        <Button variant="destructive-ghost" size="inline" disabled={busy} onClick={() => remove(ui, site, account)}>
          <Trash2 />
          删除
        </Button>
      </div>
    </article>
  )
}

export function SiteDetail({ site }: { site: SiteView }) {
  const ui = useControls()
  const proxy = useProxy(site.proxy_id)
  const paging = usePagination(site.accounts.length)
  const path = sitePath(site)
  const working = Object.values(site.today).some(running)
  const busy = working || resourceBusy(ui.busy, path)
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
        <Button variant="destructive-outline" disabled={busy} onClick={() => remove(ui, site)}>
          <Trash2 />
          删除站点
        </Button>
        <Button variant="outline" disabled={busy} onClick={() => ui.open({ kind: 'site', site })}>
          <Pencil />
          编辑站点
        </Button>
        <Button
          variant="default"
          disabled={!eligible(site).length || working || resourceBusy(ui.busy, path, runOperation(site))}
          onClick={() => execute(ui, site)}
        >
          <Play />
          {ui.busy.get(path)?.kind === 'run' ? '签到中…' : '站点签到'}
        </Button>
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
        <Button variant="ghost" size="inline" disabled={busy} onClick={() => toggle(ui, site)}>
          <PauseIcon enabled={site.enabled} />
          {site.enabled ? '暂停站点' : '启用站点'}
        </Button>
      </section>
      <Card asChild><section className="panel">
        <PanelHead title={'站内账号 · ' + site.accounts.length} icon={UsersRound}>
          <Button variant="outline" size="sm" disabled={busy} onClick={() => ui.open({ kind: 'account', site })}>
            <Plus />
            添加账号
          </Button>
        </PanelHead>
        {site.kind === 'agentrouter' && <p className="inline-note">AgentRouter 登录可能发放当日额度。「测试会话」和余额查询只使用已保存的会话。</p>}
        {!site.enabled && <div className="inline-note">站点已暂停，所属账号的签到计划已暂停执行。</div>}
        {site.accounts.length ? (
          <div className="account-grid">
            {site.accounts.slice(paging.offset, paging.offset + paging.pageSize).map((account) => (
              <AccountCard key={account.account_id} {...{ site, account }} />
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
      </section></Card>
    </>
  )
}
