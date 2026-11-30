import { useEffect, useId, useState } from 'react'
import type { ReactNode } from 'react'
import { clock } from '../api'

export function useVisibleNow() {
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    let timer: number | undefined
    function sync() {
      window.clearInterval(timer)
      if (document.hidden) return
      setNow(Date.now())
      timer = window.setInterval(() => setNow(Date.now()), 30000)
    }
    sync()
    document.addEventListener('visibilitychange', sync)
    return () => {
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', sync)
    }
  }, [])
  return now
}

export function ValueDetails({ children, label, detail }: { children: ReactNode; label: string; detail: string }) {
  const id = useId()
  if (!('popover' in HTMLElement.prototype)) {
    return <details className="value-fallback"><summary className="value-trigger" aria-label={label} title={detail}>{children}</summary>
      <small>{detail}</small></details>
  }
  return <>
    <button type="button" className="value-trigger" popoverTarget={id} title={detail} aria-label={label}>
      {children}
    </button>
    <div id={id} popover="auto" className="value-details">{detail}</div>
  </>
}

const relativeFormat = new Intl.RelativeTimeFormat('zh-CN', { numeric: 'always' })
function relativeTime(seconds: number) {
  const length = Math.abs(seconds)
  if (length < 60) return seconds > 0 ? '1 分钟内' : '刚刚'
  const [unit, step] = length < 3600 ? ['minute', 60] as const :
    length < 86400 ? ['hour', 3600] as const : ['day', 86400] as const
  return relativeFormat.format(Math.trunc(seconds / step), unit)
}

export function RelativeTime({ at, zone, now }: { at: number; zone: string; now: number }) {
  const absolute = clock(at, zone, 'full') + ' · ' + zone
  const relative = relativeTime(at - now / 1000)
  return <ValueDetails detail={absolute} label={relative + '，' + absolute}>
    <time dateTime={new Date(at * 1000).toISOString()}>{relative}</time>
  </ValueDetails>
}
