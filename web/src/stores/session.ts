import { create } from 'zustand'
import { api, APIError, invalidateSessionRequests, message } from '../api'
import type { Session } from '../api'
import { publishSessionChange } from '../lib/session-sync'
import { useUIStore } from './ui'
import { useUpdateStore } from './update'
import { useWorkspaceStore } from './workspace'

interface SessionState {
  session: Session | null
  error: string
  loading: boolean
  loggingOut: boolean
  load: () => Promise<void>
  check: (replace?: boolean) => Promise<void>
  renew: () => Promise<void>
  login: (token: string) => Promise<void>
  logout: () => Promise<void>
  expire: () => void
  cancelRequest: () => void
}

function validSeconds(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
}

function readSession(value: unknown, current?: Session | null): Session {
  const session = value as Partial<Session> | null
  function invalid(): never { throw new Error('会话响应无效，请重试') }
  if (typeof session?.authenticated !== 'boolean' || typeof session.protected !== 'boolean' ||
      (!session.authenticated && !session.protected)) invalid()
  const { server_time: now, expires_at: expires, absolute_expires_at: limit, renew_after_seconds: wait } = session
  // Older servers only return the two flags. Once deadlines are known, a
  // partial response must never look like a switch to a different login.
  const managed = session.authenticated && session.protected
  if (now === undefined && wait === undefined && expires === undefined && limit === undefined) {
    if (managed && current?.absolute_expires_at !== undefined) invalid()
  } else {
    if (!validSeconds(now) || !validSeconds(wait)) invalid()
    if (managed) {
      if (!validSeconds(expires) || !validSeconds(limit) || expires < now || expires > limit) invalid()
    } else if (expires !== undefined || limit !== undefined) invalid()
  }
  return session as Session
}

export const useSessionStore = create<SessionState>()((set, get) => {
  let request: AbortController | undefined
  let checkPending = false
  let maintenance: { controller: AbortController; promise: Promise<void>; renew: boolean; recheck: boolean } | undefined
  let renewNotBefore = 0
  function cancelMaintenance() {
    maintenance?.controller.abort()
    maintenance = undefined
  }
  function beginRequest() {
    checkPending = false
    cancelMaintenance()
    request?.abort()
    const controller = new AbortController()
    request = controller
    return controller
  }
  function establish(session: Session) {
    invalidateSessionRequests()
    useWorkspaceStore.getState().reset(session.authenticated)
    useUpdateStore.getState().reset(session.authenticated)
    useUIStore.getState().reset()
    renewNotBefore = 0
    update(session)
    set({ error: '', loading: false, loggingOut: false })
  }
  function update(session: Session) {
    renewNotBefore = Math.max(renewNotBefore, performance.now() + (session.renew_after_seconds ?? 60) * 1000)
    set({ session })
  }
  function cancelRequest() {
    checkPending = false
    cancelMaintenance()
    request?.abort()
    request = undefined
    set({ loading: false, loggingOut: false })
  }
  async function finishRequest(controller: AbortController) {
    if (request !== controller) return
    request = undefined
    set({ loading: false, loggingOut: false })
    if (checkPending) {
      checkPending = false
      await maintain(false, true)
    }
  }
  function maintain(renew: boolean, replace = false): Promise<void> {
    // A notification or resume can arrive after the server handled an older
    // request. Recheck once it finishes, including failed initial loads.
    if (request) {
      if (!renew) checkPending = true
      return Promise.resolve()
    }
    const current = get().session
    if (current?.protected === false || get().loggingOut || (renew && !current?.authenticated)) return Promise.resolve()
    if (renew && performance.now() < renewNotBefore) return maintenance?.promise ?? Promise.resolve()
    // A real interaction takes priority over a read-only check, so a slow
    // visibility check cannot swallow the user's only activity after a long idle.
    if (replace || (renew && maintenance && !maintenance.renew)) cancelMaintenance()
    if (maintenance) {
      // A resume can follow a cookie change while an older check is still
      // in flight. Coalesce all such events into one subsequent read.
      if (!renew) maintenance.recheck = true
      return maintenance.promise
    }
    // Failed attempts also wait for a later interaction; no retry heartbeat can
    // keep an abandoned page alive. A slow request has a bounded lifetime.
    if (renew) renewNotBefore = performance.now() + 60000
    const controller = new AbortController()
    const timeout = setTimeout(() => controller.abort(), 15000)
    const task = { controller, promise: Promise.resolve(), renew, recheck: false }
    maintenance = task
    task.promise = (async () => {
      try {
        const result = await api(renew ? '/session/activity' : '/session', renew ? 'POST' : 'GET',
          renew ? {} : undefined, controller.signal)
        if (maintenance !== task) return
        const session = readSession(result, current)
        // Wait for the fresh read before accepting a stale login, but honor
        // a confirmed logout immediately even if the next read fails.
        if (task.recheck && !renew && session.authenticated) return
        if (session.authenticated !== current?.authenticated || session.protected !== current?.protected ||
            session.absolute_expires_at !== current?.absolute_expires_at) {
          establish(session)
        } else {
          // Renewal and visibility checks preserve forms, locks, and snapshots.
          update(session)
        }
        if (renew) publishSessionChange()
      } catch (error) {
        if (maintenance === task && error instanceof APIError && error.status === 401) {
          establish({ authenticated: false, protected: true })
        }
      } finally {
        clearTimeout(timeout)
        if (maintenance === task) {
          maintenance = undefined
          if (task.recheck) await maintain(false)
        }
      }
    })()
    return task.promise
  }
  return {
    session: null,
    error: '',
    loading: false,
    loggingOut: false,
    check: (replace = false) => maintain(false, replace),
    renew: () => maintain(true),
    async load() {
      const controller = beginRequest()
      set({ error: '', loading: true })
      try {
        const result = await api('/session', 'GET', undefined, controller.signal)
        if (request === controller) establish(readSession(result))
      } catch (error) {
        if (request === controller) set({ error: message(error) })
      } finally {
        await finishRequest(controller)
      }
    },
    async login(token) {
      const controller = beginRequest()
      try {
        const result = await api('/session', 'POST', { token }, controller.signal)
        if (request === controller) {
          establish(readSession(result))
          publishSessionChange()
        }
      } catch (error) {
        if (request === controller) throw error
      } finally {
        await finishRequest(controller)
      }
    },
    async logout() {
      if (get().loggingOut) return
      const notify = useUIStore.getState().notify
      const controller = beginRequest()
      set({ loggingOut: true })
      try {
        await api('/session', 'DELETE', undefined, controller.signal)
        if (request === controller) {
          establish({ authenticated: false, protected: true })
          publishSessionChange()
        }
      } catch (error) {
        if (request === controller) notify(message(error), true)
      } finally {
        await finishRequest(controller)
      }
    },
    expire() {
      // A business request may have used the old cookie. Immediately discard
      // its workspace, then repeat any interrupted check with the new version.
      const recheck = maintenance !== undefined
      cancelRequest()
      establish({ authenticated: false, protected: true })
      if (recheck) void maintain(false)
    },
    cancelRequest,
  }
})
