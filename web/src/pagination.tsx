import { useEffect, useState } from 'react'
import { ChevronLeft, ChevronRight } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { replaceRouteParams } from '@/lib/route'

const pageSizes = [10, 20, 50, 100]
const sizeKey = 'signplex:page-size'

function preferredSize() {
  try {
    const size = Number(localStorage.getItem(sizeKey))
    if (pageSizes.includes(size)) return size
  } catch { /* Storage can be unavailable in private browsing. */ }
  return pageSizes[0]
}

export function usePagination(total?: number, params?: URLSearchParams) {
  const [localPage, setLocalPage] = useState(1)
  const [localSize, setSize] = useState(preferredSize)
  const rawPage = params?.get('page')
  const urlSize = Number(params?.get('size'))
  const pageSize = pageSizes.includes(urlSize) ? urlSize : localSize
  const fromURL = Number(rawPage)
  const validPage = Number.isSafeInteger(fromURL) && fromURL > 0 && Number.isSafeInteger((fromURL - 1) * pageSize)
  const requestedPage = params ? (validPage ? fromURL : 1) : localPage
  const pageCount = total === undefined ? requestedPage : Math.max(1, Math.ceil(total / pageSize))
  const page = Math.min(requestedPage, pageCount)

  useEffect(() => {
    if (rawPage && rawPage !== String(page)) replaceRouteParams('/runs', { page: page > 1 ? String(page) : '' })
    else if (!rawPage && localPage !== page) setLocalPage(page)
  }, [rawPage, localPage, page])

  function setPage(next: number) {
    if (params) replaceRouteParams('/runs', { page: next > 1 ? String(next) : '' })
    else setLocalPage(next)
  }
  function setPageSize(size: number) {
    if (!pageSizes.includes(size)) return
    try { localStorage.setItem(sizeKey, String(size)) } catch { /* Use the in-memory preference. */ }
    setSize(size)
    if (params) replaceRouteParams('/runs', { size: String(size), page: '' })
    else setLocalPage(1)
  }
  return { total: total ?? 0, page, pageCount, pageSize, offset: (page - 1) * pageSize, setPage, setPageSize }
}

export function Pagination({ total, page, pageCount, pageSize, setPage, setPageSize }: ReturnType<typeof usePagination>) {
  const [jump, setJump] = useState('')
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
        {pageCount > 2 && (
          <form className="pager-jump" onSubmit={e => {
            e.preventDefault()
            const target = Number(jump)
            if (Number.isInteger(target) && target >= 1 && target <= pageCount) {
              setPage(target)
              setJump('')
            }
          }}>
            <Input
              aria-label="跳转到页码"
              type="number"
              min={1}
              max={pageCount}
              placeholder="页码"
              value={jump}
              onChange={e => setJump(e.target.value)}
            />
            <Button type="submit" variant="ghost" size="sm">跳转</Button>
          </form>
        )}
      </div>
    </nav>
  )
}
