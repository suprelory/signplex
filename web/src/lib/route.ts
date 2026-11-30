import { useSyncExternalStore } from 'react'

function subscribe(change: () => void) {
  window.addEventListener('hashchange', change)
  window.addEventListener('signplex:route', change)
  return () => {
    window.removeEventListener('hashchange', change)
    window.removeEventListener('signplex:route', change)
  }
}

export function routePath() {
  return location.hash.slice(1).split('?', 1)[0] || '/'
}

function routeSearch() {
  const start = location.hash.indexOf('?')
  return start < 0 ? '' : location.hash.slice(start + 1)
}

export const useRoutePath = () => useSyncExternalStore(subscribe, routePath)
export const useRouteSearch = () => useSyncExternalStore(subscribe, routeSearch)

export function replaceRunParams(values: Record<string, string>) {
  if (routePath() !== '/runs') return
  const params = new URLSearchParams(routeSearch())
  for (const [name, value] of Object.entries(values)) {
    if (value) params.set(name, value)
    else params.delete(name)
  }
  const search = params.toString()
  const hash = '#/runs' + (search ? '?' + search : '')
  if (hash === location.hash) return
  history.replaceState(history.state, '', hash)
  window.dispatchEvent(new Event('signplex:route'))
}
