import { ChevronRight, Clock3 } from 'lucide-react'
import { completed, dailyTime, eligible, planLabel, siteKindLabels, sitePath, siteRunning } from '../api'
import type { SiteView } from '../api'
import { execute, runOperation } from '../lib/site-actions'
import { resourceBusy, useControls } from '../stores/ui'
import { RouteLink, SiteIcon } from '../ui'
import { CheckinButton } from './checkin-button'
import { ResourceSwitch } from './resource-switch'
import { ValueDetails } from './time-value'
import { Button } from './ui/button'
import { Table, TableHeader, TableRow, TableHead, TableBody, TableCell } from './ui/table'

function SitePlan({ site }: { site: SiteView }) {
  const delay = site.random_delay_minutes
  const plan = planLabel(site.default_cron, delay)
  const start = dailyTime(site.default_cron)
  let short = start || 'Cron'
  if (start && delay > 0) {
    const [h, m] = start.split(':').map(Number)
    const end = h * 60 + m + delay
    const days = Math.floor(end / 1440)
    short += days > 1 ? '–' + days + ' 天后 ' : days === 1 ? '–次日 ' : '–'
    short += String(Math.floor(end / 60) % 24).padStart(2, '0') + ':' + String(end % 60).padStart(2, '0')
  }
  return <ValueDetails label={'默认计划，' + plan + '，' + site.timezone} detail={plan + ' · ' + site.timezone}
    title="默认计划" items={[{ label: '时间', value: plan }, { label: '时区', value: site.timezone }]}>
    <Clock3 size={14} aria-hidden="true" />{short}
  </ValueDetails>
}

export function SiteTable({ sites, showKind = false }: { sites: SiteView[]; showKind?: boolean }) {
  const ui = useControls()
  return <div className="table-scroll">
    <Table className="site-table" aria-label="站点">
      <TableHeader><TableRow>
        <TableHead>站点</TableHead>
        <TableHead column="switch">启用</TableHead>
        <TableHead column="count" aria-label="今日已签 / 启用账号" title="今日已签 / 启用账号">今日已签</TableHead>
        <TableHead className="site-plan">默认计划</TableHead>
        <TableHead column="actions">操作</TableHead>
      </TableRow></TableHeader>
      <TableBody>{sites.map(site => {
        const accounts = eligible(site)
        const done = accounts.filter(a => completed(site.today[a.account_id])).length
        const path = sitePath(site)
        const working = ui.busy.get(path)?.kind === 'run' || siteRunning(site)
        const busy = working || resourceBusy(ui.busy, path)
        const disabled = !site.enabled || !accounts.length || resourceBusy(ui.busy, path, runOperation(site))
        return <TableRow key={site.site_id}>
          <TableCell className="site-summary"><RouteLink className="identity" href={path} title={site.name + ' · ' + site.base_url}>
            <SiteIcon site={site} />
            <span>
              <span className="site-name"><strong>{site.name}</strong>{showKind && <span>{siteKindLabels[site.kind]}</span>}</span>
              <small>{site.base_url}</small>
            </span>
          </RouteLink></TableCell>
          <TableCell column="switch" data-label="启用">
            <ResourceSwitch site={site} disabled={busy} />
          </TableCell>
          <TableCell column="count" data-label="今日已签">
            {site.enabled ? <>
              <span className="count-prefix" aria-hidden="true">今日 </span><strong>{done}</strong><span className="muted"> / {accounts.length}</span>
              <span className="metric-bar" aria-hidden="true"><span style={{ width: (accounts.length ? done / accounts.length * 100 : 0) + '%' }} /></span>
            </> : <span className="muted">已暂停</span>}
          </TableCell>
          <TableCell className="site-plan"><SitePlan site={site} /></TableCell>
          <TableCell column="actions">
            <div className="row-actions">
              <CheckinButton
                working={working}
                disabled={disabled}
                title={!site.enabled ? '站点已暂停' : !accounts.length ? '暂无启用账号' : undefined}
                aria-label={(working ? '签到中 ' : '立即签到 ') + site.name}
                onClick={() => execute(ui, site)}
              >
                签到
              </CheckinButton>
              <Button asChild variant="ghost" size="icon-sm" className="max-tablet:size-10">
                <RouteLink aria-label={'管理 ' + site.name} href={path}><ChevronRight size={17} /></RouteLink>
              </Button>
            </div>
          </TableCell>
        </TableRow>
      })}</TableBody>
    </Table>
  </div>
}
