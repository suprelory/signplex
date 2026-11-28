import { createContext, useContext, useEffect, useId, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import { ArrowUpRight, Box, Check, CircleAlert, OctagonPause, Search, X } from 'lucide-react'
import type { LucideIcon } from 'lucide-react'
import { completed, label, sitePath } from './api'
import type { Account, Batch, ProxyConfig, SiteView } from './api'

export const ProxiesContext = createContext<ProxyConfig[]>([])
export function useProxy(id: string) {
  return useContext(ProxiesContext).find((p) => p.proxy_id === id)
}

export type DialogState =
  | { kind: 'site'; site?: SiteView }
  | { kind: 'proxy'; proxy?: ProxyConfig }
  | { kind: 'account' | 'token'; site: SiteView; account?: Account }
  | { kind: 'plan'; site: SiteView; account: Account }
  | { kind: 'run'; id: number }
  | { kind: 'batch'; batch: Batch }
export interface Controls {
  open: (dialog: DialogState) => void
  busy: string
  act: (key: string, work: () => Promise<void>) => void
  notify: (text: string, error?: boolean) => void
}
export function Brand() {
  return (
    <span className="brand">
      <img src="/mark.svg" width="36" height="36" alt="" />
      <span>SignPlex</span>
    </span>
  )
}
export function PageHead({
  title,
  sub,
  children,
}: {
  title: ReactNode
  sub?: string
  children?: ReactNode
}) {
  return (
    <header className="page-heading">
      <div>
        <h1>{title}</h1>
        {sub && <p>{sub}</p>}
      </div>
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
    <div className="panel-heading">
      <h2>
        {Icon && <Icon size={19} />} {title}
      </h2>
      {children}
    </div>
  )
}
export function ListSearch({ label, placeholder, value, onChange }: {
  label: string
  placeholder: string
  value: string
  onChange: (value: string) => void
}) {
  return (
    <label className="search">
      <Search size={16} />
      <input type="search" aria-label={label} placeholder={placeholder} value={value} onChange={(e) => onChange(e.target.value)} />
    </label>
  )
}
export function Empty({
  icon: Icon = Box,
  title,
  detail,
  children,
}: {
  icon?: LucideIcon
  title: string
  detail?: string
  children?: ReactNode
}) {
  return (
    <div className="empty">
      <span className="empty-glyph">
        <Icon size={25} strokeWidth={1.6} />
      </span>
      <strong>{title}</strong>
      {detail && <p>{detail}</p>}
      {children}
    </div>
  )
}
export function StateTag({ value, emptyLabel = '未执行' }: { value?: string; emptyLabel?: string }) {
  const tone = completed(value)
    ? 'good'
    : ['failed', 'needs_action', 'unknown', 'expired'].includes(value ?? '')
      ? 'warn'
      : value
        ? 'info'
        : 'neutral'
  return (
    <span className={'tag ' + tone}>
      <i />
      {value ? label(value) : emptyLabel}
    </span>
  )
}
export function Enabled({ on }: { on: boolean }) {
  return (
    <span className={'tag ' + (on ? 'good' : 'neutral')}>
      <i />
      {on ? '已启用' : '已暂停'}
    </span>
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
export function TextLink({ href, children }: { href: string; children: ReactNode }) {
  return (
    <a className="text-link" href={href}>
      {children}
      <ArrowUpRight size={14} />
    </a>
  )
}
export function Problem({ text }: { text: string }) {
  return (
    <div className="problem" role="alert">
      <CircleAlert size={17} />
      {text}
    </div>
  )
}
export function PauseIcon({ enabled }: { enabled: boolean }) {
  return enabled ? <OctagonPause size={15} /> : <Check size={15} />
}
export function Modal({
  title,
  sub,
  children,
  close,
}: {
  title: string
  sub?: string
  children: ReactNode
  close: () => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const id = useId()
  useEffect(() => {
    const dialog = ref.current!
    const previous = document.activeElement
    dialog.showModal()
    return () => {
      dialog.close()
      if (previous instanceof HTMLElement && previous.isConnected) previous.focus()
    }
  }, [])
  return (
    <dialog
      ref={ref}
      className="modal"
      aria-labelledby={id}
      onCancel={(event) => {
        event.preventDefault()
        close()
      }}
      onClick={(event) => {
        if (event.target === ref.current) {
          const { left, right, top, bottom } = ref.current!.getBoundingClientRect()
          if (
            event.clientX < left ||
            event.clientX > right ||
            event.clientY < top ||
            event.clientY > bottom
          )
            close()
        }
      }}
    >
      <div className="modal-head">
        <div>
          <h2 id={id}>{title}</h2>
          {sub && <p>{sub}</p>}
        </div>
        <button type="button" className="icon-button" aria-label="关闭" onClick={close}>
          <X size={19} />
        </button>
      </div>
      {children}
    </dialog>
  )
}
