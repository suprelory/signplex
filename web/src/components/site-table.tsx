import { ChevronRight, LoaderCircle, Play } from 'lucide-react'
import { completed, eligible, planLabel, siteKindLabels, sitePath, siteRunning } from '../api'
import type { SiteView } from '../api'
import { execute, runOperation } from '../lib/site-actions'
import { resourceBusy, useControls } from '../stores/ui'
import { RouteLink, SiteIcon } from '../ui'
import { ResourceSwitch } from './resource-switch'
import { Button } from './ui/button'
import { Table, TableHeader, TableRow, TableHead, TableBody, TableCell } from './ui/table'

export function SiteTable({ sites, showKind = false }: { sites: SiteView[]; showKind?: boolean }) {
  const ui = useControls()
  return <div className="table-scroll">
    <Table className="site-table" data-summary={!showKind || undefined}>
      <TableHeader><TableRow>
        <TableHead>站点名称</TableHead>
        {showKind && <TableHead className="site-type">站点类型</TableHead>}
        <TableHead column="switch">启用</TableHead>
        <TableHead column="count">今日完成 / 启用账号</TableHead>
        <TableHead className="site-plan">默认计划</TableHead>
        <TableHead column="actions">操作</TableHead>
      </TableRow></TableHeader>
      <TableBody>{sites.map(site => {
        const accounts = eligible(site)
        const path = sitePath(site)
        const working = ui.busy.get(path)?.kind === 'run' || siteRunning(site)
        const busy = working || resourceBusy(ui.busy, path)
        const disabled = !site.enabled || !accounts.length || working || resourceBusy(ui.busy, path, runOperation(site))
        return <TableRow key={site.site_id}>
          <TableCell><RouteLink className="identity" href={path}>
            <SiteIcon site={site} /><span><strong>{site.name}</strong><small>{site.base_url}</small></span>
          </RouteLink></TableCell>
          {showKind && <TableCell data-label="站点类型">{siteKindLabels[site.kind]}</TableCell>}
          <TableCell column="switch" data-label="启用">
            <ResourceSwitch site={site} disabled={busy} />
          </TableCell>
          <TableCell column="count" data-label="今日完成">{accounts.filter(a => completed(site.today[a.account_id])).length}{' '}<span className="muted">/ {accounts.length}</span></TableCell>
          <TableCell className="site-plan" data-label="默认计划">{planLabel(site.default_cron, site.random_delay_minutes)}</TableCell>
          <TableCell column="actions">
            <div className="row-actions">
              <Button
                variant="outline" size="sm"
                disabled={disabled}
                title={!site.enabled ? '站点已暂停' : !accounts.length ? '暂无启用账号' : undefined}
                aria-label={'立即签到 ' + site.name}
                onClick={() => execute(ui, site)}
              >
                {working ? <LoaderCircle className="spin" /> : <Play />}
                {working ? '签到中…' : '签到'}
              </Button>
              <Button asChild variant="ghost" size="icon-sm">
                <RouteLink aria-label={'管理 ' + site.name} href={path}><ChevronRight size={17} /></RouteLink>
              </Button>
            </div>
          </TableCell>
        </TableRow>
      })}</TableBody>
    </Table>
  </div>
}
