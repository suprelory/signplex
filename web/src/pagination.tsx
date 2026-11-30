import { useEffect, useState } from 'react'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { NativeSelect } from '@/components/ui/native-select'

const pageSizes = [10, 20, 50, 100]

export function usePagination(total?: number) {
  const [requestedPage, setPage] = useState(1)
  const [pageSize, setSize] = useState(pageSizes[0])
  const pageCount = total === undefined ? requestedPage : Math.max(1, Math.ceil(total / pageSize))
  const page = Math.min(requestedPage, pageCount)

  useEffect(() => {
    if (requestedPage !== page) setPage(page)
  }, [requestedPage, page])

  function setPageSize(size: number) {
    setSize(size)
    setPage(1)
  }
  return { total: total ?? 0, page, pageCount, pageSize, offset: (page - 1) * pageSize, setPage, setPageSize }
}

export function Pagination({ total, page, pageCount, pageSize, setPage, setPageSize }: ReturnType<typeof usePagination>) {
  if (total <= pageSizes[0]) return null
  return (
    <nav className="pager" aria-label="分页">
      <span className="pager-total">共 {total} 条</span>
      <label>
        每页
        <NativeSelect aria-label="每页条数" value={pageSize} onChange={(e) => setPageSize(Number(e.target.value))}>
          {pageSizes.map((size) => <option key={size} value={size}>{size} 条</option>)}
        </NativeSelect>
      </label>
      <div className="pager-controls">
        <Button type="button" variant="outline" size="sm" disabled={page === 1} onClick={() => setPage(page - 1)}>
          <ChevronLeft />上一页
        </Button>
        <span aria-live="polite">第 {page} / {pageCount} 页</span>
        <Button type="button" variant="outline" size="sm" disabled={page === pageCount} onClick={() => setPage(page + 1)}>
          下一页<ChevronRight />
        </Button>
      </div>
    </nav>
  )
}
