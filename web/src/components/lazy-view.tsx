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

// Recreate React.lazy after failure; its rejected Promise is otherwise cached.
export function lazyView<T extends ComponentType<any>>(loader: () => Promise<{ default: T }>) {
  return function LazyView(props: ComponentProps<T> & { fallback?: ReactNode; failed?: (retry: () => void) => ReactNode }) {
    const [attempt, setAttempt] = useState(0)
    const Loaded = useMemo(() => lazy(loader), [attempt])
    const { fallback, failed, ...contentProps } = props
    return <LoadBoundary key={attempt} retry={() => setAttempt(n => n + 1)} failed={failed}>
      <Suspense fallback={fallback ?? <p className="loading" role="status">正在加载页面…</p>}>
        {createElement(Loaded, contentProps as ComponentProps<T>)}
      </Suspense>
    </LoadBoundary>
  }
}
