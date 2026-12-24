import { Component, Suspense, createElement, lazy, useEffect, useMemo, useState } from 'react'
import type { ComponentProps, ComponentType, ReactNode } from 'react'
import { Button } from './ui/button'
import { Skeleton } from './loading'

class ChunkLoadError extends Error {}

const reloadKey = 'signplex:chunk-reload'
const entrySelector = 'script[type="module"][src]'
const currentEntry = document.querySelector<HTMLScriptElement>(entrySelector)?.src

try {
  // A stale index must keep the target guard. Older builds used the unscoped value '1'.
  const target = sessionStorage.getItem(reloadKey)
  if (target === currentEntry || target === '1') sessionStorage.removeItem(reloadKey)
} catch { /* Manual retry remains available when browser storage is disabled. */ }

function CheckForUpdate({ retryFailed }: { retryFailed: boolean }) {
  useEffect(() => {
    const controller = new AbortController()
    const timeout = window.setTimeout(() => controller.abort(), 5000)
    async function check() {
      if (!currentEntry) return
      const response = await fetch('/', { cache: 'no-store', signal: controller.signal })
      if (!response.ok) return
      const html = new DOMParser().parseFromString(await response.text(), 'text/html')
      const src = html.querySelector(entrySelector)?.getAttribute('src')
      if (!src || controller.signal.aborted) return
      const next = new URL(src, response.url)
      if (next.origin !== location.origin) return
      if (next.href === currentEntry) {
        // Some browsers cache a rejected import for the lifetime of the document.
        // Only fall back to a fresh document after an explicit retry also failed.
        if (retryFailed) location.reload()
      } else if (sessionStorage.getItem(reloadKey) !== next.href) {
        sessionStorage.setItem(reloadKey, next.href)
        location.reload()
      }
    }
    void check().catch(() => { /* Keep the retry controls when the check is unavailable. */ })
    return () => { controller.abort(); window.clearTimeout(timeout) }
  }, [retryFailed])
  return null
}

class LoadBoundary extends Component<{
  children: ReactNode
  retried: boolean
  retry: () => void
  failed?: (retry: () => void) => ReactNode
}, { failed: boolean; chunk: boolean }> {
  state = { failed: false, chunk: false }
  static getDerivedStateFromError(error: unknown) { return { failed: true, chunk: error instanceof ChunkLoadError } }
  render() {
    if (!this.state.failed) return this.props.children
    return <>{this.state.chunk && <CheckForUpdate retryFailed={this.props.retried} />}
      {this.props.failed?.(this.props.retry) ?? <LoadError retry={this.props.retry} />}
    </>
  }
}

export function LoadError({ retry }: { retry: () => void }) {
  return <div className="form-body" role="alert">
    <p>内容加载失败，请重试。若应用刚刚更新，可刷新页面。</p>
    <div className="head-actions">
      <Button variant="outline" onClick={retry}>重新加载</Button>
      <Button variant="ghost" onClick={() => window.location.reload()}>刷新页面</Button>
    </div>
  </div>
}

export function lazyView<T extends ComponentType<any>>(loader: () => Promise<{ default: T }>) {
  let resolved: T | undefined
  let pending: Promise<{ default: T }> | undefined
  function load() {
    return pending ??= loader().then(module => {
      resolved = module.default
      return module
    }, error => {
      pending = undefined
      throw new ChunkLoadError('模块加载失败', { cause: error })
    })
  }
  function LazyView(props: ComponentProps<T> & { fallback?: ReactNode; failed?: (retry: () => void) => ReactNode }) {
    const [attempt, setAttempt] = useState(0)
    // Keep the component type stable within a mount, including when its import resolves.
    const Loaded = useMemo(() => resolved ?? lazy(load), [attempt])
    const { fallback, failed, ...contentProps } = props
    return <LoadBoundary key={attempt} retried={attempt > 0} retry={() => setAttempt(n => n + 1)} failed={failed}>
      <Suspense fallback={fallback ?? <Skeleton label="正在加载内容…" />}>
        {createElement(Loaded, contentProps as ComponentProps<T>)}
      </Suspense>
    </LoadBoundary>
  }
  LazyView.preload = () => { void load().catch(() => { /* A later visit can retry. */ }) }
  return LazyView
}
