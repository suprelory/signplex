import { create } from 'zustand'
import { api, message, running } from '../api'
import type { AccountBalance, Overview, ProxyConfig, SiteView } from '../api'

interface WorkspaceState {
  data: Overview | null
  error: string
  loading: boolean
  revision: number
  refresh: (options?: { invalidate?: boolean }) => Promise<void>
  poll: (signal: AbortSignal, manualRun?: boolean) => Promise<number>
  cancelRefresh: () => void
  reset: (authenticated?: boolean) => void
}

export const useWorkspaceStore = create<WorkspaceState>()((set, get) => {
  let active = false
  let request: { controller: AbortController; promise: Promise<void> } | undefined
  function cancelRefresh() {
    request?.controller.abort()
    request = undefined
    set({ loading: false })
  }
  function load(background: boolean, signal?: AbortSignal, invalidate = !background): Promise<void> {
    if (!active || signal?.aborted) return Promise.resolve()
    // Background checks join an existing refresh. Writes/manual refreshes always
    // replace it so a pre-write response cannot be used as the updated snapshot.
    if (background && request) return request.promise
    request?.controller.abort()
    const controller = new AbortController()
    const abort = () => {
      controller.abort()
      if (request?.controller === controller) { request = undefined; set({ loading: false }) }
    }
    signal?.addEventListener('abort', abort, { once: true })
    const task = { controller, promise: Promise.resolve() }
    request = task
    const foreground = !background || !get().data
    if (foreground) set({ loading: true })
    task.promise = (async () => {
      try {
        const data = await api<Overview>('/overview', 'GET', undefined, controller.signal)
        if (request === task) set(state => ({ data, error: '', revision: state.revision + (invalidate ? 1 : 0) }))
      } catch (error) {
        if (request === task) { set({ error: message(error) }); throw error }
      } finally {
        signal?.removeEventListener('abort', abort)
        if (request === task) {
          request = undefined
          if (foreground) set({ loading: false })
        }
      }
    })()
    return task.promise
  }
  return {
    data: null,
    error: '',
    loading: false,
    revision: 0,
    refresh: options => load(false, undefined, options?.invalidate ?? true).catch(() => { /* The error is displayed by the workspace. */ }),
    async poll(signal, manualRun = false) {
      await load(true, signal)
      const activeRun = get().data?.sites.some(site => Object.values(site.today).some(running))
      const waitingRetry = get().data?.sites.some(site => Object.keys(site.today_retries ?? {}).length > 0)
      return manualRun || activeRun ? 4000 : waitingRetry ? 15000 : 60000
    },
    cancelRefresh,
    reset(authenticated = false) {
      active = authenticated
      request?.controller.abort()
      request = undefined
      set({ data: null, error: '', loading: false, revision: 0 })
    },
  }
})

// Stable empty values keep selectors referentially equal before the first load.
const emptySites: SiteView[] = []
const emptyProxies: ProxyConfig[] = []
const emptyBalances: Record<string, AccountBalance> = {}
export const useSites = () => useWorkspaceStore(state => state.data?.sites ?? emptySites)
export const useProxies = () => useWorkspaceStore(state => state.data?.proxies ?? emptyProxies)
export const useBalances = () => useWorkspaceStore(state => state.data?.balances ?? emptyBalances)
export const useProxy = (id: string) => useWorkspaceStore(state => state.data?.proxies.find(proxy => proxy.proxy_id === id))
