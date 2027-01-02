import { createContext, useContext, useEffect, useId, useRef, useState } from 'react'
import type { ComponentProps, ReactNode } from 'react'
import { ArrowRight, Box, Check, CircleAlert, Clock3, LoaderCircle, Pause, RotateCw, Search, X } from 'lucide-react'
import type { LucideIcon } from 'lucide-react'
import { completed, label, needsAttention, running, sitePath, todayState } from './api'
import type { SiteView } from './api'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Badge } from '@/components/ui/badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { useDialogFocus } from '@/hooks/use-dialog-focus'
import { CardHeader, CardTitle } from '@/components/ui/card'
import { useProxy } from '@/stores/workspace'
import { navigate } from '@/lib/route'

const brandIcon = new URL('../mark.svg?no-inline', import.meta.url).href

export function Brand() {
  return (
    <span className="brand">
      <img src={brandIcon} width="36" height="36" alt="" />
      <span>SignPlex</span>
    </span>
  )
}
export const PageTools = createContext<ReactNode>(null)

export function PageHead({
  title,
  sub,
  count,
  children,
}: {
  title: ReactNode
  sub?: ReactNode
  count?: number
  children?: ReactNode
}) {
  const tools = useContext(PageTools)
  return (
    <header className="page-heading">
      <div className="topbar">
        <RouteLink href="/" aria-label="SignPlex 首页" className="mobile-brand">
          <img src={brandIcon} width="28" height="28" alt="" />
        </RouteLink>
        <div className="page-title">
          <h1>{title}</h1>
          {count != null && <span className="page-count numeric">{count}</span>}
        </div>
        {tools}
      </div>
      {sub && <div className="page-meta">{sub}</div>}
      {children && <div className="head-actions">{children}</div>}
    </header>
  )
}
export function PanelHead({
  title,
  children,
  icon: Icon,
}: {
  title: string
  children?: ReactNode
  icon?: LucideIcon
}) {
  return (
    <CardHeader className="panel-heading min-h-12 px-5 py-3 max-compact:flex-wrap max-compact:px-3">
      <div className="min-w-0"><CardTitle asChild><h2>
        {Icon && <Icon size={19} />} {title}
      </h2></CardTitle></div>
      {children}
    </CardHeader>
  )
}
export function ListSearch({ label, placeholder, value, onChange }: {
  label: string
  placeholder: string
  value: string
  onChange: (value: string) => void
}) {
  const composing = useRef(false)
  const [composition, setComposition] = useState<string | null>(null)
  return (
    <label className="search">
      <Search size={16} />
      <Input className="min-h-0 border-0 bg-transparent p-0 shadow-none" type="search" aria-label={label} placeholder={placeholder} value={composition ?? value}
        onCompositionStart={e => { composing.current = true; setComposition(e.currentTarget.value) }}
        onCompositionEnd={e => { composing.current = false; setComposition(null); onChange(e.currentTarget.value) }}
        onChange={e => { if (composing.current) setComposition(e.target.value); else if (e.target.value !== value) onChange(e.target.value) }} />
    </label>
  )
}
export function Empty({
  icon: Icon = Box,
  title,
  children,
}: {
  icon?: LucideIcon
  title: string
  children?: ReactNode
}) {
  return (
    <div className="empty">
      <span className="empty-glyph">
        <Icon size={25} strokeWidth={1.6} />
      </span>
      <strong>{title}</strong>
      {children}
    </div>
  )
}
export function TodayStatus({ site, id, paused }: { site: SiteView; id: string; paused?: string }) {
  const state = todayState(site, id)
  const next = site.today_retries?.[id]
  return <>
    <StateTag value={state} paused={paused} retry={next != null && state === 'failed'} />
    {state && paused && <small>{paused}</small>}
  </>
}
export function StateTag({ value, paused, retry }: { value?: string; paused?: string; retry?: boolean }) {
  const idle = !value && paused
  const tone = idle ? 'neutral' : completed(value) ? 'success' : retry || value === 'waiting_day' ? 'warning'
    : value === 'failed' ? 'failure' : needsAttention(value) ? 'warning' : 'info'
  const Icon = idle ? Pause : completed(value) ? Check : retry ? RotateCw
    : running(value) ? LoaderCircle : needsAttention(value) ? CircleAlert : Clock3
  return (
    <Badge variant={tone}>
      <Icon aria-hidden="true" className={running(value) ? 'spin' : undefined} />
      {retry ? '待重试' : value ? label(value) : paused || '待签到'}
    </Badge>
  )
}
export function SiteIcon({ site }: { site: SiteView }) {
  const tone = (site.name.codePointAt(0) ?? 0) % 4
  const proxy = useProxy(site.proxy_id)
  const src = '/api/v1' + sitePath(site) + '/icon?v=' + encodeURIComponent(site.base_url) +
    '&kind=' + site.kind +
    (proxy ? '&proxy=' + proxy.proxy_id + '.' + proxy.revision : '')
  const [loaded, setLoaded] = useState('')
  return (
    <span className={'site-icon tint-' + tone} aria-hidden="true">
      {loaded !== src && Array.from(site.name)[0]?.toUpperCase()}
      <img
        key={src}
        src={src}
        alt=""
        loading="lazy"
        decoding="async"
        data-loaded={loaded === src}
        onLoad={() => setLoaded(src)}
        onError={() => setLoaded('')}
      />
    </span>
  )
}
export function RouteLink({ href, onClick, ...props }: ComponentProps<'a'> & { href: string }) {
  return <a {...props} href={href} onClick={event => {
    onClick?.(event)
    const link = event.currentTarget
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey ||
        (link.target && link.target !== '_self') || link.hasAttribute('download') || link.origin !== window.location.origin || link.hash) return
    event.preventDefault()
    navigate(link.pathname + link.search)
  }} />
}

export function TextLink({ href, children }: { href: string; children: ReactNode }) {
  return (
    <RouteLink className="text-link" href={href}>
      {children}
      <ArrowRight size={14} />
    </RouteLink>
  )
}
export function Problem({ text }: { text: string }) {
  return (
    <Alert variant="destructive" className="problem w-auto">
      <CircleAlert size={17} />
      <AlertDescription>{text}</AlertDescription>
    </Alert>
  )
}
function useDesktopDrawer(enabled: boolean) {
  const [wide, setWide] = useState(() =>
    typeof window === 'undefined' || typeof window.matchMedia !== 'function'
      ? true
      : window.matchMedia('(min-width: 610px)').matches
  )
  useEffect(() => {
    if (!enabled || typeof window === 'undefined' || typeof window.matchMedia !== 'function') return
    const media = window.matchMedia('(min-width: 610px)')
    setWide(media.matches)
    const onChange = (event: MediaQueryListEvent) => setWide(event.matches)
    media.addEventListener('change', onChange)
    return () => media.removeEventListener('change', onChange)
  }, [enabled])
  return enabled && wide
}

export function Modal({
  title,
  titleAction,
  sub,
  children,
  close,
  busy = false,
  variant = 'modal',
}: {
  title: string
  titleAction?: ReactNode
  sub?: ReactNode
  children: ReactNode
  close: () => void
  busy?: boolean
  variant?: 'modal' | 'drawer'
}) {
  const restoreFocus = useDialogFocus()
  const descriptionID = useId()
  const drawer = useDesktopDrawer(variant === 'drawer')
  return (
    <Dialog open onOpenChange={open => { if (!open && !busy) close() }}>
      <DialogContent
        placement={drawer ? 'right' : 'center'}
        className={drawer
          ? 'drawer block overflow-y-auto p-0 max-w-2xl'
          : 'modal block max-w-[480px] max-h-[min(90dvh,800px)] overflow-y-auto p-0 has-[.custom-http-fields]:max-w-[860px]'}
        showCloseButton={false}
        aria-describedby={sub ? descriptionID : undefined}
        aria-busy={busy}
        onCloseAutoFocus={restoreFocus}
        onEscapeKeyDown={event => { if (busy) event.preventDefault() }}
        onPointerDownOutside={event => { if (busy) event.preventDefault() }}
      >
        <div className="modal-head">
          <div>
            <div className="flex items-center gap-1">
              <DialogTitle>{title}</DialogTitle>
              {titleAction}
            </div>
            {sub && <DialogDescription asChild><div id={descriptionID}>{sub}</div></DialogDescription>}
          </div>
          <Button variant="ghost" size="icon-sm" aria-label="关闭" disabled={busy} onClick={close}>
            <X size={19} />
          </Button>
        </div>
        {children}
      </DialogContent>
    </Dialog>
  )
}
