import { useEffect, useState } from 'react'

type Shape = 'table' | 'form' | 'dashboard' | 'detail'

export function Skeleton({ label, shape = 'form', rows = 3 }: { label: string; shape?: Shape; rows?: number }) {
  return <>
    <span className="sr-only" role="status">{label}</span>
    <div className={'skeleton skeleton-' + shape} aria-hidden="true">
      {shape === 'dashboard' && <div className="skeleton-metrics"><i /><i /><i /></div>}
      {Array.from({ length: rows }, (_, i) => <div className="skeleton-row" key={i}>
        {shape === 'table' ? <><i /><i /><i /><i /></> : <><i /><i /></>}
      </div>)}
    </div>
  </>
}

function PageProgress() {
  const [visible, setVisible] = useState(false)
  useEffect(() => {
    const timer = window.setTimeout(() => setVisible(true), 200)
    return () => window.clearTimeout(timer)
  }, [])
  return visible ? <div className="page-progress" aria-hidden="true" /> : null
}

export function PageSkeleton({ title, shape = 'table', label = '正在加载页面…' }: { title: string; shape?: Shape; label?: string }) {
  return <>
    <PageProgress />
    <div className="page-heading" aria-hidden="true"><div><h1>{title}</h1><div className="skeleton-subtitle" /></div></div>
    <div className="panel"><Skeleton label={label} shape={shape} rows={shape === 'table' ? 10 : 4} /></div>
  </>
}
