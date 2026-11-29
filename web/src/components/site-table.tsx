import { ChevronRight } from 'lucide-react'
import { completed, eligible, planLabel, siteKindLabels } from '../api'
import type { SiteView } from '../api'
import { Enabled, SiteIcon } from '../ui'
import { Button } from './ui/button'
import { Table, TableHeader, TableRow, TableHead, TableBody, TableCell } from './ui/table'

export function SiteTable({ sites, showKind = false }: { sites: SiteView[]; showKind?: boolean }) {
  return <div className="table-scroll">
    <Table>
      <TableHeader><TableRow>
        <TableHead>站点名称</TableHead>
        {showKind && <TableHead>站点类型</TableHead>}
        <TableHead>状态</TableHead>
        <TableHead>今日完成 / 启用账号</TableHead>
        <TableHead>默认计划</TableHead>
        <TableHead aria-label="站点详情" />
      </TableRow></TableHeader>
      <TableBody>{sites.map(site => {
        const accounts = eligible(site)
        return <TableRow key={site.site_id}>
          <TableCell><a className="identity" href={'#/sites/' + site.site_id}>
            <SiteIcon site={site} /><span><strong>{site.name}</strong><small>{site.base_url}</small></span>
          </a></TableCell>
          {showKind && <TableCell>{siteKindLabels[site.kind]}</TableCell>}
          <TableCell><Enabled on={site.enabled} /></TableCell>
          <TableCell className="numeric">{accounts.filter(a => completed(site.today[a.account_id])).length}{' '}<span className="muted">/ {accounts.length}</span></TableCell>
          <TableCell>{planLabel(site.default_cron, site.random_delay_minutes)}</TableCell>
          <TableCell><Button asChild variant="ghost" size="icon-sm"><a aria-label={'管理 ' + site.name} href={'#/sites/' + site.site_id}><ChevronRight size={17} /></a></Button></TableCell>
        </TableRow>
      })}</TableBody>
    </Table>
  </div>
}
