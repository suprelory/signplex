import { Card } from '@/components/ui/card'
import { useState } from 'react'
import {
  ArrowLeft,
  KeyRound,
  LayoutGrid,
  List,
  Pencil,
  Play,
  Plus,
  Unplug,
  UserRound,
  UsersRound,
  X,
} from 'lucide-react'
import { accountPath, api, clock, eligible, label, planLabel, resultLabel, running, siteKindLabels, sitePath, siteRunning, todayState } from './api'
import type { Account, AccountBalance, AccountTest, SiteView } from './api'
import { execute, runOperation } from '@/lib/site-actions'
import { BalanceValue } from '@/components/balance-value'
import { CopyButton } from '@/components/copy-button'
import { ResourceMenu } from '@/components/resource-menu'
import { Switch } from '@/components/ui/switch'
import { Pagination, usePagination } from './pagination'
import { Empty, Enabled, PageHead, PanelHead, PauseIcon, SiteIcon, TodayStatus } from './ui'
import { resourceBusy, useControls, type Controls } from '@/stores/ui'
import { useBalances, useProxy } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

function toggle(ui: Controls, site: SiteView, account?: Account) {
  const entity = account ?? site
  const path = account ? accountPath(site, account) : sitePath(site)
  ui.act(path, async () => {
    await api(path, 'PATCH', { enabled: !entity.enabled })
    ui.notify(entity.name + (entity.enabled ? ' 已暂停' : ' 已启用'))
  })
}

function runAccountTest(ui: Controls, site: SiteView, account: Account, setDiag?: (diag: { text: string; error: boolean }) => void) {
  const path = accountPath(site, account)
  void ui.act(path, async () => {
    const { status, http_status, endpoint, detail, challenge, field, value, day, session_valid, verified_user_id, has_status_query } = await api<AccountTest>(path + '/test', 'POST')
    const matched = field && (value === undefined ? field : field + ' = ' + JSON.stringify(value))
    const summary = [session_valid && status !== 'session_valid' && '会话有效', resultLabel(status, challenge), endpoint && 'GET ' + endpoint, verified_user_id && 'ID ' + verified_user_id,
      session_valid && has_status_query === false && '签到状态由提交回执确认', http_status && 'HTTP ' + http_status, detail, matched, day].filter(Boolean).join(' · ')
    const isError = !['ready', 'already_signed', 'session_valid', 'custom_config_valid'].includes(status)
    setDiag?.({ text: summary, error: isError })
    ui.notify(account.name + ' · ' + summary, isError)
  }, { kind: 'test' })
}

function AccountCard({ site, account, reading }: { site: SiteView; account: Account; reading?: AccountBalance }) {
  const ui = useControls()
  const proxy = useProxy(account.proxy_id || site.proxy_id)
  const [diag, setDiag] = useState<{ text: string; error: boolean } | null>(null)
  const path = accountPath(site, account)
  const on = site.enabled && account.enabled
  const working = ui.busy.get(path)?.kind === 'run' || running(todayState(site, account.account_id))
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
        <div className="inline-switch ml-auto">
          <Enabled on={account.enabled} />
          <Switch
            checked={account.enabled}
            disabled={busy}
            aria-label={(account.enabled ? '暂停' : '启用') + '账号 ' + account.name}
            onCheckedChange={() => toggle(ui, site, account)}
          />
        </div>
      </div>
      <dl className="account-info">
        {site.kind === 'agentrouter' && <>
          <div><dt>登录会话</dt><dd>{label(account.session_status)}</dd></div>
          {account.verified_user_id && <div><dt>已核实用户 ID</dt><dd className="inline-copy">{account.verified_user_id}<CopyButton value={account.verified_user_id} label="复制用户 ID" /></dd></div>}
          {account.last_login_result && <div><dt>上次登录结果</dt><dd>{label(account.last_login_result)}</dd></div>}
          <div><dt>最近成功登录</dt><dd>{account.last_login_at ? clock(account.last_login_at, site.timezone, 'full') : '尚无记录'}</dd></div>
        </>}
        {site.kind === 'anyrouter' && <>
          <div><dt>账号凭据</dt><dd>Access Token · {label(account.session_status)}</dd></div>
          <div><dt>站点用户 ID</dt><dd className="inline-copy">{account.remote_user_id || '待填写'}{account.remote_user_id && <CopyButton value={account.remote_user_id} label="复制站点用户 ID" />}<small> · New-Api-User</small></dd></div>
          {account.verified_user_id && <div><dt>已核实用户 ID</dt><dd className="inline-copy">{account.verified_user_id}<CopyButton value={account.verified_user_id} label="复制已核实用户 ID" /></dd></div>}
          {account.credential_updated_at && <div><dt>凭据更新</dt><dd>{clock(account.credential_updated_at, site.timezone, 'full')}</dd></div>}
        </>}
        {site.kind === 'sub2api' && <>
          <div><dt>会话续期</dt><dd>{account.needs_credentials ? '需更换凭据' : account.has_refresh_token ? '自动刷新' : '手动续期'}</dd></div>
          <div><dt>令牌到期</dt><dd>{account.token_expires_at ? clock(account.token_expires_at / 1000, site.timezone, 'full') : '未知'}</dd></div>
          {account.refresh_result && <div><dt>会话状态</dt><dd>{label(account.refresh_result)}{account.last_refresh_at && <small> · 上次刷新 {clock(account.last_refresh_at / 1000, site.timezone, true)}</small>}</dd></div>}
        </>}
        {site.kind === 'custom-http' && <>
          <div><dt>账号凭据</dt><dd>{(site.custom_http?.credential_fields ?? []).map(field => (field.label || field.name) + (account.custom_credential_fields?.includes(field.name) ? ' · 已配置' : field.required ? ' · 待填写' : ' · 可选')).join('、') || '无需凭据'}</dd></div>
          <div><dt>提交前检查</dt><dd>{site.custom_http?.status ? '本地记录和远端状态' : '本地记录'}</dd></div>
        </>}
        <div><dt>代理配置</dt><dd>{proxy?.name ?? '默认网络'}{!account.proxy_id && <small> · 继承</small>}</dd></div>
        <div>
          <dt>今日状态</dt>
          <dd>
            <TodayStatus site={site} id={account.account_id} />
          </dd>
        </div>
        <div>
          <dt>余额（USD）</dt>
          <dd>
            <BalanceValue site={site} reading={reading} />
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
      {diag && (
        <div className={diag.error ? 'account-diag is-error' : 'account-diag'} role="status">
          <span>{diag.text}</span>
          <div className="head-actions">
            <CopyButton value={diag.text} label="复制测试结果" />
            <Button type="button" variant="ghost" size="icon-sm" aria-label="清除测试结果" onClick={() => setDiag(null)}>
              <X size={13} />
            </Button>
          </div>
        </div>
      )}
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
          onClick={() => runAccountTest(ui, site, account, setDiag)}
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
        <ResourceMenu site={site} account={account} disabled={busy}
          action={<><PauseIcon enabled={account.enabled} />{account.enabled ? '暂停账号' : '启用账号'}</>}
          onAction={() => toggle(ui, site, account)} />
      </div>
    </article>
  )
}

function SiteAccountsTable({ site, accounts, balances }: { site: SiteView; accounts: Account[]; balances: Record<string, AccountBalance> }) {
  const ui = useControls()
  return (
    <div className="table-scroll">
      <Table aria-label="站内账号列表">
        <TableHeader>
          <TableRow>
            <TableHead>账号名</TableHead>
            <TableHead>状态</TableHead>
            <TableHead>今日状态</TableHead>
            <TableHead>余额（USD）</TableHead>
            <TableHead>下次执行</TableHead>
            <TableHead aria-label="操作" />
          </TableRow>
        </TableHeader>
        <TableBody>
          {accounts.map(account => {
            const path = accountPath(site, account)
            const on = site.enabled && account.enabled
            const working = ui.busy.get(path)?.kind === 'run' || running(todayState(site, account.account_id))
            const busy = working || resourceBusy(ui.busy, path)
            return (
              <TableRow key={account.account_id}>
                <TableCell>
                  <strong>{account.name}</strong>
                  <small>凭据 v{account.credential_version}</small>
                </TableCell>
                <TableCell>
                  <div className="inline-switch">
                    <Switch
                      checked={account.enabled}
                      disabled={busy}
                      aria-label={(account.enabled ? '暂停' : '启用') + '账号 ' + account.name}
                      onCheckedChange={() => toggle(ui, site, account)}
                    />
                    <Enabled on={account.enabled} />
                  </div>
                </TableCell>
                <TableCell><TodayStatus site={site} id={account.account_id} /></TableCell>
                <TableCell><BalanceValue site={site} reading={balances[account.account_id]} /></TableCell>
                <TableCell className="numeric">{account.next_due_at && on ? clock(account.next_due_at, site.timezone, true) : <span className="muted">已暂停</span>}</TableCell>
                <TableCell>
                  <div className="head-actions justify-end">
                    <Button variant="outline" size="sm" disabled={!on || working || resourceBusy(ui.busy, path, runOperation(site, account))} onClick={() => execute(ui, site, account)}>
                      <Play />
                      {working ? '签到中…' : '签到'}
                    </Button>
                    <Button variant="ghost" size="sm" disabled={busy} onClick={() => runAccountTest(ui, site, account)}>
                      <Unplug />
                      {ui.busy.get(path)?.kind === 'test' ? '测试中…' : '测试'}
                    </Button>
                    <Button variant="ghost" size="sm" disabled={busy} onClick={() => ui.open({ kind: 'token', site, account })}>
                      <KeyRound />
                      凭据
                    </Button>
                    <ResourceMenu site={site} account={account} disabled={busy}
                      action={<><PauseIcon enabled={account.enabled} />{account.enabled ? '暂停账号' : '启用账号'}</>}
                      onAction={() => toggle(ui, site, account)} />
                  </div>
                </TableCell>
              </TableRow>
            )
          })}
        </TableBody>
      </Table>
    </div>
  )
}

export function SiteDetail({ site }: { site: SiteView }) {
  const ui = useControls()
  const proxy = useProxy(site.proxy_id)
  const balances = useBalances()
  const [view, setView] = useState<'cards' | 'table'>('cards')
  const paging = usePagination(site.accounts.length)
  const path = sitePath(site)
  const working = siteRunning(site)
  const busy = working || resourceBusy(ui.busy, path)
  const visibleAccounts = site.accounts.slice(paging.offset, paging.offset + paging.pageSize)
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
        sub={<span className="inline-copy">{site.base_url}<CopyButton value={site.base_url} label="复制站点地址" /></span>}
      >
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
        <ResourceMenu site={site} disabled={busy}
          action={<><PauseIcon enabled={site.enabled} />{site.enabled ? '暂停站点' : '启用站点'}</>}
          onAction={() => toggle(ui, site)} />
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
          <div className="inline-switch">
            <Switch
              checked={site.enabled}
              disabled={busy}
              aria-label={(site.enabled ? '暂停' : '启用') + '站点 ' + site.name}
              onCheckedChange={() => toggle(ui, site)}
            />
            <Enabled on={site.enabled} />
          </div>
        </div>
      </section>
      <Card asChild><section className="panel">
        <PanelHead title={'站内账号 · ' + site.accounts.length} icon={UsersRound}>
          <div className="head-actions">
            {site.accounts.length > 0 && (
              <div className="theme-switch" role="group" aria-label="视图模式">
                <Button type="button" variant="ghost" size="sm" aria-pressed={view === 'cards'} aria-label="卡片视图" title="卡片视图" onClick={() => setView('cards')}>
                  <LayoutGrid size={14} />
                </Button>
                <Button type="button" variant="ghost" size="sm" aria-pressed={view === 'table'} aria-label="列表视图" title="列表视图" onClick={() => setView('table')}>
                  <List size={14} />
                </Button>
              </div>
            )}
            <Button variant="outline" size="sm" disabled={busy} onClick={() => ui.open({ kind: 'account', site })}>
              <Plus />
              添加账号
            </Button>
          </div>
        </PanelHead>
        {site.kind === 'agentrouter' && <p className="inline-note">AgentRouter 登录可能发放当日额度。「测试会话」和余额查询只使用已保存的会话。</p>}
        {site.kind === 'new-api' && Object.keys(site.today_retries ?? {}).length > 0 && <p className="inline-note">
          原站换日时间可能与 {site.timezone} 不一致。请核对站点时区，或将签到计划调到原站换日后。「立即签到」会先重新查询原站记录。
        </p>}
        {!site.enabled && <div className="inline-note">站点已暂停，所属账号的签到计划已暂停执行。</div>}
        {site.accounts.length ? (
          view === 'cards' ? (
            <div className="account-grid">
              {visibleAccounts.map((account) => (
                <AccountCard key={account.account_id + ':' + site.base_url} site={site} account={account} reading={balances[account.account_id]} />
              ))}
            </div>
          ) : (
            <SiteAccountsTable site={site} accounts={visibleAccounts} balances={balances} />
          )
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
