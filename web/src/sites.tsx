import { useState } from 'react'
import { Globe2, Plus, RotateCcw } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { SiteTable } from '@/components/site-table'
import { Pagination, usePagination } from './pagination'
import { Empty, ListSearch, PageHead } from './ui'
import { useControls } from '@/stores/ui'
import { useSites } from '@/stores/workspace'

export function Sites() {
  const sites = useSites()
  const ui = useControls()
  const [search, setSearch] = useState('')
  const query = search.trim().toLowerCase()
  const matches = sites.filter((s) => (s.name + ' ' + s.base_url).toLowerCase().includes(query))
  const paging = usePagination(matches.length)
  return (
    <>
      <PageHead title="站点与账号" count={sites.length || undefined}>
        {sites.length > 0 && (
          <ListSearch label="搜索站点" placeholder="搜索站点或地址" value={search} onChange={(value) => {
            setSearch(value)
            paging.setPage(1)
          }} />
        )}
        <Button variant="default" onClick={() => ui.open({ kind: 'site' })}>
          <Plus />
          添加站点
        </Button>
      </PageHead>
      <Card asChild><section className="panel">
        {matches.length ? (
          <SiteTable sites={matches.slice(paging.offset, paging.offset + paging.pageSize)} showKind />
        ) : (
          <Empty icon={Globe2} title={query ? '无匹配结果' : '暂无站点'}>
            {query && <Button variant="outline" size="sm" onClick={() => { setSearch(''); paging.setPage(1) }}>
              <RotateCcw />清除搜索
            </Button>}
          </Empty>
        )}
        <Pagination {...paging} />
      </section></Card>
    </>
  )
}
