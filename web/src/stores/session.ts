import { create } from 'zustand'
import { api, invalidateSessionRequests, message } from '../api'
import type { Session } from '../api'
import { useUIStore } from './ui'
import { useWorkspaceStore } from './workspace'

interface SessionState {
  session: Session | null
  error: string
  loading: boolean
  loggingOut: boolean
  load: () => Promise<void>
  login: (token: string) => Promise<void>
  logout: () => Promise<void>
  expire: () => void
  cancelRequest: () => void
}

export const useSessionStore = create<SessionState>()((set, get) => {
  let request: AbortController | undefined
  function beginRequest() {
    request?.abort()
    const controller = new AbortController()
    request = controller
    return controller
  }
  function establish(session: Session) {
    invalidateSessionRequests()
    useWorkspaceStore.getState().reset(session.authenticated)
    useUIStore.getState().reset()
    set({ session, error: '', loading: false, loggingOut: false })
  }
  function cancelRequest() {
    request?.abort()
    request = undefined
    set({ loading: false, loggingOut: false })
  }
  return {
    session: null,
    error: '',
    loading: false,
    loggingOut: false,
    async load() {
      const controller = beginRequest()
      set({ error: '', loading: true })
      try {
        const session = await api<Session>('/session', 'GET', undefined, controller.signal)
        if (request === controller) establish(session)
      } catch (error) {
        if (request === controller) set({ error: message(error) })
      } finally {
        if (request === controller) { request = undefined; set({ loading: false }) }
      }
    },
    async login(token) {
      const controller = beginRequest()
      try {
        const session = await api<Session>('/session', 'POST', { token }, controller.signal)
        if (request === controller) establish(session)
      } catch (error) {
        if (request === controller) throw error
      } finally {
        if (request === controller) request = undefined
      }
    },
    async logout() {
      if (get().loggingOut) return
      const notify = useUIStore.getState().notify
      const controller = beginRequest()
      set({ loggingOut: true })
      try {
        await api('/session', 'DELETE', undefined, controller.signal)
        if (request === controller) establish({ authenticated: false, protected: true })
      } catch (error) {
        if (request === controller) notify(message(error), true)
      } finally {
        if (request === controller) { request = undefined; set({ loggingOut: false }) }
      }
    },
    expire() {
      cancelRequest()
      establish({ authenticated: false, protected: true })
    },
    cancelRequest,
  }
})
