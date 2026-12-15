import { ChevronRight, LoaderCircle, Play } from 'lucide-react'
import { completed, eligible, planLabel, siteKindLabels, sitePath, siteRunning } from '../api'
import type { SiteView } from '../api'
import { execute, runOperation } from '../lib/site-actions'
import { resourceBusy, useControls } from '../stores/ui'
import { Enabled, SiteIcon } from '../ui'
import { Button } from './ui/button'
import { Table, TableHeader, TableRow, TableHead, TableBody, TableCell } from './ui/table'

export function SiteTable({ sites, showKind = false }: { sites: SiteView[]; showKind?: boolean }) {
  const ui = useControls()
  return <div className="table-scroll">
    <Table>
      <TableHeader><TableRow>
        <TableHead>站点名称</TableHead>
        {showKind && <TableHead>站点类型</TableHead>}
        <TableHead>状态</TableHead>
        <TableHead>今日完成 / 启用账号</TableHead>
        <TableHead>默认计划</TableHead>
        <TableHead aria-label="操作" />
      </TableRow></TableHeader>
      <TableBody>{sites.map(site => {
        const accounts = eligible(site)
        const path = sitePath(site)
        const working = ui.busy.get(path)?.kind === 'run' || siteRunning(site)
        const disabled = !site.enabled || !accounts.length || working || resourceBusy(ui.busy, path, runOperation(site))
        return <TableRow key={site.site_id}>
          <TableCell><a className="identity" href={'#' + path}>
            <SiteIcon site={site} /><span><strong>{site.name}</strong><small>{site.base_url}</small></span>
          </a></TableCell>
          {showKind && <TableCell>{siteKindLabels[site.kind]}</TableCell>}
          <TableCell><Enabled on={site.enabled} /></TableCell>
          <TableCell className="numeric">{accounts.filter(a => completed(site.today[a.account_id])).length}{' '}<span className="muted">/ {accounts.length}</span></TableCell>
          <TableCell>{planLabel(site.default_cron, site.random_delay_minutes)}</TableCell>
          <TableCell>
            <div className="head-actions justify-end">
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
                <a aria-label={'管理 ' + site.name} href={'#' + path}><ChevronRight size={17} /></a>
              </Button>
            </div>
          </TableCell>
        </TableRow>
      })}</TableBody>
    </Table>
  </div>
}
