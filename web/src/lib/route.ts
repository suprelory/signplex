import { useSyncExternalStore } from 'react'

function routeURL(path: string) {
  let url = new URL(path, window.location.href)
  // Convert old bookmarks while keeping document anchors such as #main.
  if (url.pathname === '/' && url.hash.startsWith('#/')) {
    const legacy = new URL(url.origin + url.hash.slice(1))
    if (legacy.pathname === '/' || /^\/(sites|accounts|runs|settings|schedule)(\/|$)/.test(legacy.pathname)) {
      url = legacy
    }
  }
  if (url.pathname.length > 1 && url.pathname.endsWith('/')) url.pathname = url.pathname.slice(0, -1)
  if (url.pathname === '/schedule') url.pathname = '/accounts'
  return url
}

export function normalizeRoute() {
  const { location, history } = window
  const url = routeURL(location.href)
  if (url.href !== location.href) history.replaceState(history.state, '', url)
}

function subscribe(change: () => void) {
  const pop = () => {
    normalizeRoute()
    change()
  }
  window.addEventListener('popstate', pop)
  window.addEventListener('signplex:route', change)
  return () => {
    window.removeEventListener('popstate', pop)
    window.removeEventListener('signplex:route', change)
  }
}

export function routePath() {
  return window.location.pathname
}

function routeSearch() {
  return window.location.search.slice(1)
}

export const currentRoute = () => routePath() + window.location.search
export const useRoutePath = () => useSyncExternalStore(subscribe, routePath)
export const useRouteSearch = () => useSyncExternalStore(subscribe, routeSearch)

function updateRoute(url: URL, replace: boolean) {
  const { history, location } = window
  if (url.href === location.href) return
  if (replace) history.replaceState(history.state, '', url)
  else history.pushState(null, '', url)
  // pushState and replaceState don't emit popstate.
  window.dispatchEvent(new Event('signplex:route'))
}

export function navigate(path: string) {
  updateRoute(routeURL(path), false)
}

export function replaceRouteParams(path: string, values: Record<string, string>) {
  const url = new URL(window.location.href)
  if (url.pathname !== path) return
  for (const [name, value] of Object.entries(values)) {
    if (value) url.searchParams.set(name, value)
    else url.searchParams.delete(name)
  }
  updateRoute(url, true)
}
