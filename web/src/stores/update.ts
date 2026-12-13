import { useEffect } from 'react'
import { create } from 'zustand'
import { api, message, updateErrorMessage } from '../api'
import type { SystemUpdateStatus } from '../api'
import { usePageActive } from '../hooks/use-page-active'
import { useUIStore } from './ui'
import { useWorkspaceStore } from './workspace'

const IGNORED_STORAGE_KEY = 'signplex:update-ignored'
const MIN_POLL_INTERVAL_MS = 60_000
const DEFAULT_POLL_INTERVAL_MS = 60 * 60 * 1000

function readIgnoredTags(): string[] {
  try {
    if (typeof localStorage === 'undefined') return []
    const raw = localStorage.getItem(IGNORED_STORAGE_KEY)
    if (!raw) return []
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return Array.from(
      new Set(parsed.filter((item): item is string => typeof item === 'string' && item.trim().length > 0)),
    )
  } catch {
    return []
  }
}

function writeIgnoredTags(tags: string[]): void {
  try {
    if (typeof localStorage === 'undefined') return
    if (tags.length === 0) localStorage.removeItem(IGNORED_STORAGE_KEY)
    else localStorage.setItem(IGNORED_STORAGE_KEY, JSON.stringify(tags))
  } catch {
    // Keep in-memory preferences working when storage is restricted.
  }
}

function nextPollDelay(status: SystemUpdateStatus): number | false {
  if (!status.auto_check) return false
  if (!status.next_check_at) return DEFAULT_POLL_INTERVAL_MS
  const remaining = status.next_check_at * 1000 - Date.now()
  return Math.min(DEFAULT_POLL_INTERVAL_MS, Math.max(MIN_POLL_INTERVAL_MS, remaining))
}

interface UpdateState {
  snapshot: SystemUpdateStatus | null
  checking: boolean
  ignoredTags: string[]
  poll: (signal: AbortSignal) => Promise<number | false>
  checkNow: () => Promise<SystemUpdateStatus | null>
  setIgnored: (tag: string, ignored: boolean) => void
  syncIgnored: () => void
  reset: (authenticated?: boolean) => void
}

export const useUpdateStore = create<UpdateState>()((set, get) => {
  let active = false
  let request: AbortController | undefined
  let manualPromise: Promise<SystemUpdateStatus | null> | undefined

  function cancel() {
    request?.abort()
    request = undefined
    manualPromise = undefined
    set({ checking: false })
  }

  return {
    snapshot: null,
    checking: false,
    ignoredTags: readIgnoredTags(),
    async poll(signal) {
      if (!active || signal.aborted) return false
      if (manualPromise) {
        const latest = await manualPromise
        return latest ? nextPollDelay(latest) : DEFAULT_POLL_INTERVAL_MS
      }
      const controller = new AbortController()
      const abort = () => controller.abort()
      signal.addEventListener('abort', abort, { once: true })
      request = controller
      try {
        const snapshot = await api<SystemUpdateStatus>('/system/update', 'GET', undefined, controller.signal)
        if (request === controller && active) set({ snapshot })
        return nextPollDelay(snapshot)
      } finally {
        signal.removeEventListener('abort', abort)
        if (request === controller) request = undefined
      }
    },
    checkNow() {
      if (!active) return Promise.resolve(null)
      if (manualPromise) return manualPromise
      if (typeof navigator !== 'undefined' && navigator.onLine === false) {
        useUIStore.getState().notify('当前处于离线状态，恢复网络连接后再试', true)
        return Promise.resolve(get().snapshot)
      }
      request?.abort()
      const controller = new AbortController()
      request = controller
      set({ checking: true })
      const task = (async () => {
        try {
          const snapshot = await api<SystemUpdateStatus>('/system/update/check', 'POST', undefined, controller.signal)
          if (request !== controller || !active) return null
          set({ snapshot })
          // Refresh overview quietly so an open tab notices a backend upgrade.
          void useWorkspaceStore.getState().refresh({ invalidate: false })
          if (snapshot.error_code) {
            useUIStore.getState().notify(updateErrorMessage(snapshot.error_code), true)
          }
          return snapshot
        } catch (error) {
          if (request === controller && active && !(error instanceof DOMException && error.name === 'AbortError')) {
            useUIStore.getState().notify(message(error), true)
          }
          return get().snapshot
        } finally {
          if (request === controller) {
            request = undefined
            manualPromise = undefined
            set({ checking: false })
          }
        }
      })()
      manualPromise = task
      return task
    },
    setIgnored(tag, ignored) {
      const normalized = tag.trim()
      if (!normalized) return
      const current = get().ignoredTags
      const exists = current.includes(normalized)
      if (exists === ignored) return
      const next = ignored ? [...current, normalized] : current.filter(item => item !== normalized)
      writeIgnoredTags(next)
      set({ ignoredTags: next })
    },
    syncIgnored() {
      set({ ignoredTags: readIgnoredTags() })
    },
    reset(authenticated = false) {
      active = authenticated
      cancel()
      set({ snapshot: null, checking: false, ignoredTags: readIgnoredTags() })
    },
  }
})

let storageSubscribers = 0

function handleStorage(event: StorageEvent) {
  if (event.key === IGNORED_STORAGE_KEY || event.key === null) {
    useUpdateStore.getState().syncIgnored()
  }
}

export function useSyncIgnoredVersions() {
  useEffect(() => {
    if (typeof window === 'undefined') return
    if (storageSubscribers++ === 0) {
      window.addEventListener('storage', handleStorage)
      useUpdateStore.getState().syncIgnored()
    }
    return () => {
      if (--storageSubscribers === 0) {
        window.removeEventListener('storage', handleStorage)
      }
    }
  }, [])
}

export function useSystemUpdate() {
  useSyncIgnoredVersions()
  const snapshot = useUpdateStore(state => state.snapshot)
  const checking = useUpdateStore(state => state.checking)
  const ignoredTags = useUpdateStore(state => state.ignoredTags)
  const checkNow = useUpdateStore(state => state.checkNow)
  const setIgnoredTag = useUpdateStore(state => state.setIgnored)
  const system = useWorkspaceStore(state => state.data?.system)
  const online = usePageActive() || (typeof navigator === 'undefined' ? true : navigator.onLine !== false)

  const currentVersion = snapshot?.current_version || system?.version || ''
  const startedAt = snapshot?.started_at || system?.started_at || 0
  const release = snapshot?.release ?? null
  const comparison = snapshot?.comparison ?? 'unknown'
  const hasUpdate = Boolean(snapshot?.has_update)
  const isIgnored = Boolean(release && ignoredTags.includes(release.tag_name))
  const shouldNotify = hasUpdate && !isIgnored

  const setIgnored = (ignored: boolean) => {
    if (!release) return
    setIgnoredTag(release.tag_name, ignored)
  }

  return {
    currentVersion,
    startedAt,
    release,
    comparison,
    hasUpdate,
    isIgnored,
    shouldNotify,
    checking,
    online,
    snapshot,
    checkNow,
    setIgnored,
  }
}
