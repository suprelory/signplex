import { Component, Suspense, createElement, lazy, useMemo, useState } from 'react'
import type { ComponentProps, ComponentType, ReactNode } from 'react'
import { Button } from './ui/button'

class LoadBoundary extends Component<{
  children: ReactNode
  retry: () => void
  failed?: (retry: () => void) => ReactNode
}, { error: boolean }> {
  state = { error: false }
  static getDerivedStateFromError() { return { error: true } }
  render() {
    if (!this.state.error) return this.props.children
    return this.props.failed?.(this.props.retry) ?? <LoadError retry={this.props.retry} />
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
      throw error
    })
  }
  function LazyView(props: ComponentProps<T> & { fallback?: ReactNode; failed?: (retry: () => void) => ReactNode }) {
    const [attempt, setAttempt] = useState(0)
    // Keep the component type stable within a mount, including when its import resolves.
    const Loaded = useMemo(() => resolved ?? lazy(load), [attempt])
    const { fallback, failed, ...contentProps } = props
    return <LoadBoundary key={attempt} retry={() => setAttempt(n => n + 1)} failed={failed}>
      <Suspense fallback={fallback ?? <p className="loading" role="status">正在加载页面…</p>}>
        {createElement(Loaded, contentProps as ComponentProps<T>)}
      </Suspense>
    </LoadBoundary>
  }
  LazyView.preload = () => { void load().catch(() => { /* A later visit can retry. */ }) }
  return LazyView
}
