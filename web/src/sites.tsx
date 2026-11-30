import { useState } from 'react'
import { Globe2, Plus } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { SiteTable } from '@/components/site-table'
import { Pagination, usePagination } from './pagination'
import { Empty, ListSearch, PageHead, PanelHead } from './ui'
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
