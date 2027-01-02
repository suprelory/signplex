import type { ReactNode } from 'react'
import { accountPath, completed, needsAttention, running, sitePath, todayState } from '../api'
import type { Account, SiteView } from '../api'
import { execute, runOperation } from '../lib/site-actions'
import { resourceBusy, useControls } from '../stores/ui'
import { RouteLink } from '../ui'
import { CheckinButton } from './checkin-button'
import { ResourceMenu } from './resource-menu'
import { ResourceSwitch } from './resource-switch'
import { Button } from './ui/button'

export function AccountActions({ site, account, overview, children }: {
  site: SiteView
  account: Account
  overview?: boolean
  children?: ReactNode
}) {
  const ui = useControls()
  const path = accountPath(site, account)
  const state = todayState(site, account.account_id)
  const id = site.today_run_ids?.[account.account_id]
  const working = ui.busy.get(path)?.kind === 'run' || running(state)
  const busy = working || resourceBusy(ui.busy, path)
  const enabled = site.enabled && account.enabled
  const canRun = enabled && !working && !resourceBusy(ui.busy, path, runOperation(site, account))
  const retry = needsAttention(state)
  const viewRun = retry && id && !working
  const runInMenu = viewRun || (!overview && completed(state))
  const run = () => execute(ui, site, account)
  const login = site.kind === 'agentrouter'
  const action = login ? '登录并签到' : retry ? '重新签到' : '签到'
  return <div className="row-actions">
    {overview && !enabled && !working ? (
      !site.enabled
        ? <Button asChild size="sm" variant="ghost" className="max-tablet:min-h-10"><RouteLink href={sitePath(site)}>管理站点</RouteLink></Button>
        : <ResourceSwitch site={site} account={account} disabled={busy} />
    ) : viewRun ? (
      <CheckinButton onClick={() => ui.open({ kind: 'run', id })}>查看记录</CheckinButton>
    ) : !completed(state) || working ? (
      <CheckinButton working={working} disabled={!canRun} onClick={run}
        aria-label={!working && action === '签到' ? '立即签到' : undefined}>
        {action}
      </CheckinButton>
    ) : null}
    {children}
    <ResourceMenu site={site} account={account} disabled={busy}
      onRun={runInMenu && canRun ? run : undefined}
      onRecord={id && (!viewRun || (overview && !enabled)) ? () => ui.open({ kind: 'run', id }) : undefined} />
  </div>
}
