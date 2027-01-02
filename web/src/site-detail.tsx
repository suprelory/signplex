import { Card } from '@/components/ui/card'
import { useState } from 'react'
import {
  ArrowLeft,
  ChevronDown,
  LayoutGrid,
  List,
  LoaderCircle,
  Pencil,
  Play,
  Plus,
  Unplug,
  UserRound,
  UsersRound,
  X,
} from 'lucide-react'
import { accountPath, api, clock, eligible, label, nextDue, planLabel, resultLabel, running, siteKindLabels, sitePath, siteRunning, todayState } from './api'
import type { Account, AccountBalance, AccountTest, SiteView } from './api'
import { execute, runOperation } from '@/lib/site-actions'
import { AccountActions } from '@/components/account-actions'
import { BalanceValue } from '@/components/balance-value'
import { CopyButton } from '@/components/copy-button'
import { ResourceMenu } from '@/components/resource-menu'
import { ResourceSwitch } from '@/components/resource-switch'
import { Pagination, usePagination } from './pagination'
import { Empty, PageHead, PanelHead, RouteLink, SiteIcon, TodayStatus } from './ui'
import { resourceBusy, useControls, type Controls } from '@/stores/ui'
import { useBalances, useProxy } from '@/stores/workspace'
import { Button } from '@/components/ui/button'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'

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

function SiteAccountActions({ site, account, busy, setDiag }: {
  site: SiteView
  account: Account
  busy: boolean
  setDiag?: (diag: { text: string; error: boolean }) => void
}) {
  const ui = useControls()
  const testing = ui.busy.get(accountPath(site, account))?.kind === 'test'
  return <AccountActions site={site} account={account}>
    <Button variant="ghost" size="sm" className="max-tablet:min-h-10" disabled={busy}
      onClick={() => runAccountTest(ui, site, account, setDiag)}>
      {testing ? <LoaderCircle className="spin" /> : <Unplug />}
      {testing ? '测试中' : site.kind === 'agentrouter' ? '测试会话' : '测试连接'}
    </Button>
  </AccountActions>
}

function NextExecution({ site, account }: { site: SiteView; account: Account }) {
  const at = nextDue(site, account)
  if (at == null) return <span className="muted">{site.enabled && account.enabled ? '暂无计划' : '—'}</span>
  return <time dateTime={new Date(at * 1000).toISOString()} title={clock(at, site.timezone, 'full') + ' · ' + site.timezone}>
    {clock(at, site.timezone, true)}
  </time>
}

function AccountCard({ site, account, reading }: { site: SiteView; account: Account; reading?: AccountBalance }) {
  const ui = useControls()
  const proxy = useProxy(account.proxy_id || site.proxy_id)
  const [diag, setDiag] = useState<{ text: string; error: boolean } | null>(null)
  const path = accountPath(site, account)
  const working = ui.busy.get(path)?.kind === 'run' || running(todayState(site, account.account_id))
  const busy = working || resourceBusy(ui.busy, path)
  return (
    <article className="account-card">
      <div className="account-head">
        <span className="account-icon">
          <UserRound size={18} />
        </span>
        <h3>{account.name}</h3>
        <ResourceSwitch className="ml-auto" site={site} account={account} disabled={busy} />
      </div>
      <dl className="account-info account-common">
        <div>
          <dt>今日状态</dt>
          <dd>
            <TodayStatus site={site} id={account.account_id} paused={!site.enabled || !account.enabled ? '已暂停' : undefined} />
          </dd>
        </div>
        <div>
          <dt>余额（USD）</dt>
          <dd>
            <BalanceValue site={site} reading={reading} />
          </dd>
        </div>
        <div>
          <dt>下次执行</dt>
          <dd><NextExecution site={site} account={account} /></dd>
        </div>
      </dl>
      <details className="account-details">
        <summary>
          <ChevronDown size={14} />账号详情
          <small>{account.needs_credentials && <span className="text-destructive">需更换凭据 · </span>}凭据 v{account.credential_version}</small>
        </summary>
        <dl className="account-info">
          <div><dt>代理</dt><dd>{proxy?.name ?? '默认网络'}{!account.proxy_id && <small> · 继承</small>}</dd></div>
          <div><dt>签到计划</dt><dd>
            {planLabel(account.cron_override || site.default_cron, site.random_delay_minutes)}
            {!account.cron_override && <small> · 继承</small>}
          </dd></div>
          <div><dt>上次执行</dt><dd>{account.last_run_at ? clock(account.last_run_at, site.timezone, 'full') : '尚未运行'}</dd></div>
          {site.kind === 'agentrouter' && <>
            <div><dt>登录会话</dt><dd>{label(account.session_status)}</dd></div>
            <div><dt>最近成功登录</dt><dd>{account.last_login_at ? clock(account.last_login_at, site.timezone, 'full') : '尚无记录'}</dd></div>
            {account.verified_user_id && <div><dt>已核实用户 ID</dt><dd className="inline-copy">{account.verified_user_id}<CopyButton value={account.verified_user_id} label="复制用户 ID" /></dd></div>}
            {account.last_login_result && <div><dt>上次登录结果</dt><dd>{label(account.last_login_result)}</dd></div>}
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
        </dl>
      </details>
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
      <SiteAccountActions site={site} account={account} busy={busy} setDiag={setDiag} />
    </article>
  )
}

function SiteAccountsTable({ site, accounts, balances }: { site: SiteView; accounts: Account[]; balances: Record<string, AccountBalance> }) {
  const ui = useControls()
  return (
    <div className="table-scroll">
      <Table className="site-accounts-table" aria-label="站内账号列表">
        <TableHeader>
          <TableRow>
            <TableHead>账号名</TableHead>
            <TableHead column="switch">启用</TableHead>
            <TableHead column="status">今日状态</TableHead>
            <TableHead column="amount">余额（USD）</TableHead>
            <TableHead column="time">下次执行</TableHead>
            <TableHead column="actions">操作</TableHead>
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
                <TableCell column="switch" data-label="启用">
                  <ResourceSwitch site={site} account={account} disabled={busy} />
                </TableCell>
                <TableCell column="status" data-label="今日状态"><TodayStatus site={site} id={account.account_id} paused={on ? undefined : '已暂停'} /></TableCell>
                <TableCell column="amount" data-label="余额（USD）"><BalanceValue site={site} reading={balances[account.account_id]} /></TableCell>
                <TableCell column="time" data-label="下次执行"><NextExecution site={site} account={account} /></TableCell>
                <TableCell column="actions">
                  <SiteAccountActions site={site} account={account} busy={busy} />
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
  const working = siteRunning(site) || ui.busy.get(path)?.kind === 'run'
  const busy = working || resourceBusy(ui.busy, path)
  const visibleAccounts = site.accounts.slice(paging.offset, paging.offset + paging.pageSize)
  return (
    <>
      <PageHead
        title={
          <span className="identity">
            <SiteIcon site={site} />
            <span>{site.name}</span>
          </span>
        }
        sub={<>
          <RouteLink className="back" href="/sites"><ArrowLeft size={15} />全部站点</RouteLink>
          <span className="inline-copy">{site.base_url}<CopyButton value={site.base_url} label="复制站点地址" /></span>
        </>}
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
          {working ? <LoaderCircle className="spin" /> : <Play />}
          {working ? '签到中' : '站点签到'}
        </Button>
        <ResourceMenu site={site} disabled={busy} />
      </PageHead>
      <section className="site-strip">
        <div><span>类型</span><strong>{siteKindLabels[site.kind]}</strong></div>
        <div><span>时区</span><strong>{site.timezone}</strong></div>
        <div><span>代理</span><strong>{proxy?.name ?? '默认网络'}</strong></div>
        <div><span>默认计划</span><strong>{planLabel(site.default_cron, site.random_delay_minutes)}</strong></div>
        <ResourceSwitch site={site} disabled={busy} />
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
        {site.kind === 'agentrouter' && <p className="inline-note">登录可能发放当日额度。测试会话和查余额仅使用已保存的会话。</p>}
        {site.kind === 'new-api' && Object.keys(site.today_retries ?? {}).length > 0 && <p className="inline-note">
          原站换日时间可能与 {site.timezone} 不一致。可调整时区或推迟计划。手动签到会先核对原站记录。
        </p>}
        {!site.enabled && <div className="inline-note">站点已暂停，所有账号停止自动签到。</div>}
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
          <Empty icon={UsersRound} title="暂无账号" />
        )}
        <Pagination {...paging} />
      </section></Card>
    </>
  )
}
