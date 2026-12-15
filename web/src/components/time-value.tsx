import { useEffect, useId, useRef, useState } from 'react'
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

const supportsAnchorPosition = typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('position-area', 'bottom')

export function ValueDetails({ children, label, detail }: { children: ReactNode; label: string; detail: string }) {
  const id = useId()
  const triggerRef = useRef<HTMLButtonElement>(null)
  const popoverRef = useRef<HTMLDivElement>(null)

  if (!('popover' in HTMLElement.prototype)) {
    return <details className="value-fallback"><summary className="value-trigger" aria-label={label} title={detail}>{children}</summary>
      <small>{detail}</small></details>
  }

  function handleToggle(event: React.ToggleEvent<HTMLDivElement>) {
    if (supportsAnchorPosition || event.newState !== 'open') return
    const trigger = triggerRef.current
    const pop = popoverRef.current
    if (!trigger || !pop) return
    const rect = trigger.getBoundingClientRect()
    const popRect = pop.getBoundingClientRect()
    const pad = 12
    const left = Math.min(Math.max(pad, rect.left + rect.width / 2 - popRect.width / 2), window.innerWidth - popRect.width - pad)
    const fitsBelow = rect.bottom + 6 + popRect.height <= window.innerHeight - pad
    const top = fitsBelow ? rect.bottom + 6 : Math.max(pad, rect.top - popRect.height - 6)
    pop.style.margin = '0'
    pop.style.left = `${left}px`
    pop.style.top = `${top}px`
  }

  return <>
    <button ref={triggerRef} type="button" className="value-trigger" popoverTarget={id} title={detail} aria-label={label}>
      {children}
    </button>
    <div ref={popoverRef} id={id} popover="auto" className="value-details" onToggle={handleToggle}>{detail}</div>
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
