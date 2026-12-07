import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from '../src/api'
import type { Session } from '../src/api'
import { useSessionStore } from '../src/stores/session'
import { useUIStore } from '../src/stores/ui'
import { useWorkspaceStore } from '../src/stores/workspace'
import { publishSessionChange, startSessionSync } from '../src/lib/session-sync'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn(), dismiss: vi.fn() } }))

const fetchMock = vi.fn<typeof fetch>()
const session: Session = {
  authenticated: true, protected: true, server_time: 1000,
  expires_at: 44200, absolute_expires_at: 605800, renew_after_seconds: 60,
}
const renewed: Session = { ...session, server_time: 1060, expires_at: 44260 }
const loggedOut = { authenticated: false, protected: true }
function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(done => { resolve = done })
  return { promise, resolve }
}
async function login(value = session) {
  fetchMock.mockResolvedValueOnce(Response.json(value))
  await useSessionStore.getState().login('admin')
  fetchMock.mockClear()
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.stubGlobal('fetch', fetchMock)
  vi.stubGlobal('window', { location: { hash: '#/sites' }, dispatchEvent: vi.fn() })
  fetchMock.mockReset()
  useSessionStore.getState().expire()
  vi.clearAllMocks()
})
afterEach(() => {
  useSessionStore.getState().expire()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('activity renewal', () => {
  it('shares in-flight maintenance and preserves drafts, snapshots and pending business responses', async () => {
    await login()
    const snapshot = { as_of: 1, sites: [], proxies: [], balances: {}, activity: [] }
    useWorkspaceStore.setState({ data: snapshot, revision: 4 })
    const dialog = { kind: 'site' } as const
    useUIStore.getState().open(dialog)
    const busy = useUIStore.getState().busy
    const business = deferred<Response>(), pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(business.promise).mockReturnValueOnce(pending.promise)
    const saving = api('/settings', 'PUT', { user_agent: 'draft' })
    await vi.advanceTimersByTimeAsync(60000)
    const first = useSessionStore.getState().renew()
    const second = useSessionStore.getState().renew()
    const check = useSessionStore.getState().check()
    expect(fetchMock).toHaveBeenCalledTimes(2)
    pending.resolve(Response.json(renewed))
    await Promise.all([first, second, check])
    business.resolve(Response.json({ saved: true }))
    await expect(saving).resolves.toEqual({ saved: true })
    expect(useSessionStore.getState().session).toEqual(renewed)
    expect(useWorkspaceStore.getState()).toMatchObject({ data: snapshot, revision: 4 })
    expect(useUIStore.getState().dialog).toBe(dialog)
    expect(useUIStore.getState().busy).toBe(busy)
  })

  it('uses relative server deadlines and never starts a renewal without another interaction', async () => {
    vi.setSystemTime(new Date('2040-01-01'))
    await login()
    await useSessionStore.getState().renew()
    await vi.advanceTimersByTimeAsync(59999)
    await useSessionStore.getState().renew()
    expect(fetchMock).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1)
    expect(fetchMock).not.toHaveBeenCalled()
    fetchMock.mockResolvedValueOnce(Response.json(renewed))
    await useSessionStore.getState().renew()
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/session/activity', expect.objectContaining({ method: 'POST', body: '{}' }))
    await vi.advanceTimersByTimeAsync(12 * 3600000)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('checks without renewing or resetting an authenticated workspace', async () => {
    await login()
    const dialog = { kind: 'site' } as const
    useUIStore.getState().open(dialog)
    fetchMock.mockResolvedValueOnce(Response.json({ ...session, server_time: 2000, renew_after_seconds: 0 }))
    await useSessionStore.getState().check()
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/session', expect.objectContaining({ method: 'GET' }))
    expect(useUIStore.getState().dialog).toBe(dialog)
    expect(useSessionStore.getState().session?.expires_at).toBe(session.expires_at)
  })

  it('keeps the session on network errors and retries only on later activity after the backoff', async () => {
    await login()
    await vi.advanceTimersByTimeAsync(60000)
    fetchMock.mockRejectedValueOnce(new TypeError('offline')).mockResolvedValueOnce(Response.json(renewed))
    await useSessionStore.getState().renew()
    expect(useSessionStore.getState().session).toEqual(session)
    await useSessionStore.getState().renew()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(120000)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    await useSessionStore.getState().renew()
    expect(useSessionStore.getState().session).toEqual(renewed)
  })

  it.each(['renew', 'check'] as const)('clears state when %s confirms expiry', async operation => {
    await login()
    useUIStore.getState().open({ kind: 'site' })
    await vi.advanceTimersByTimeAsync(60000)
    fetchMock.mockResolvedValueOnce(operation === 'renew'
      ? Response.json({ error: '请登录管理面板' }, { status: 401 })
      : Response.json(loggedOut))
    await useSessionStore.getState()[operation]()
    expect(useSessionStore.getState().session?.authenticated).toBe(false)
    expect(useUIStore.getState().dialog).toBeNull()
    expect(useWorkspaceStore.getState().data).toBeNull()
  })

  it.each([200, 401])('ignores a late renewal with status %d after logout and a new login', async status => {
    await login()
    await vi.advanceTimersByTimeAsync(60000)
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise)
    const renewing = useSessionStore.getState().renew()
    const signal = fetchMock.mock.calls[0][1]?.signal
    fetchMock.mockResolvedValueOnce(new Response(null, { status: 204 }))
    await useSessionStore.getState().logout()
    expect(signal?.aborted).toBe(true)
    const next = { ...session, absolute_expires_at: 700000 }
    await login(next)
    pending.resolve(Response.json(status === 200 ? renewed : { error: 'expired' }, { status }))
    await renewing
    expect(useSessionStore.getState().session).toEqual(next)
    expect(window.dispatchEvent).not.toHaveBeenCalled()
  })

  it('replaces stale checks on a tab notification and ignores their late response', async () => {
    await login()
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise).mockResolvedValueOnce(Response.json(renewed))
    const stale = useSessionStore.getState().check()
    await useSessionStore.getState().check(true)
    pending.resolve(Response.json(loggedOut))
    await stale
    expect(useSessionStore.getState().session).toEqual(renewed)
  })

  it('does not lose activity while a visibility check is still in flight', async () => {
    await login()
    await vi.advanceTimersByTimeAsync(60000)
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise).mockResolvedValueOnce(Response.json(renewed))
    const stale = useSessionStore.getState().check()
    await useSessionStore.getState().renew()
    expect(fetchMock.mock.calls[0][1]?.signal?.aborted).toBe(true)
    expect(fetchMock.mock.calls[1][0]).toBe('/api/v1/session/activity')
    pending.resolve(Response.json(loggedOut))
    await stale
    expect(useSessionStore.getState().session).toEqual(renewed)
  })

  it('restores a shared login on a server check and leaves unprotected access alone', async () => {
    fetchMock.mockResolvedValueOnce(Response.json(session))
    await useSessionStore.getState().check(true)
    expect(useSessionStore.getState().session).toEqual(session)
    await login({ authenticated: true, protected: false })
    await useSessionStore.getState().renew()
    await useSessionStore.getState().check()
    expect(fetchMock).not.toHaveBeenCalled()
  })
})

describe('tab synchronization', () => {
  it.each([200, 503])('rechecks shared cookies after an initial request returns %d', async status => {
    useSessionStore.setState({ session: null })
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise).mockResolvedValueOnce(Response.json(session))
    const loading = useSessionStore.getState().load()
    const signal = fetchMock.mock.calls[0][1]?.signal
    await useSessionStore.getState().check(true)
    await useSessionStore.getState().check(true)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(signal?.aborted).toBe(false)
    pending.resolve(Response.json(status === 200 ? loggedOut : { error: 'temporarily unavailable' }, { status }))
    await loading
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(fetchMock.mock.calls[1]).toEqual(['/api/v1/session', expect.objectContaining({ method: 'GET' })])
    expect(useSessionStore.getState()).toMatchObject({ session, loading: false, error: '' })
  })

  it.each(['login', 'logout'] as const)('rechecks notifications received during %s after the write finishes', async operation => {
    if (operation === 'logout') await login()
    const pending = deferred<Response>()
    const latest = operation === 'login' ? loggedOut : session
    fetchMock.mockReturnValueOnce(pending.promise).mockResolvedValueOnce(Response.json(latest))
    const writing = operation === 'login' ? useSessionStore.getState().login('admin') : useSessionStore.getState().logout()
    const signal = fetchMock.mock.calls[0][1]?.signal
    await useSessionStore.getState().check(true)
    await useSessionStore.getState().check()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(signal?.aborted).toBe(false)
    pending.resolve(operation === 'login' ? Response.json(session) : new Response(null, { status: 204 }))
    await writing
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(fetchMock.mock.calls[1]).toEqual(['/api/v1/session', expect.objectContaining({ method: 'GET' })])
    expect(useSessionStore.getState()).toMatchObject({ session: latest, loading: false, loggingOut: false })
  })

  it('discards queued checks when their session request is cancelled', async () => {
    useSessionStore.setState({ session: null })
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise)
    const loading = useSessionStore.getState().load()
    await useSessionStore.getState().check(true)
    useSessionStore.getState().expire()
    pending.resolve(Response.json(session))
    await loading
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(useSessionStore.getState().session).toEqual(loggedOut)
  })

  it('broadcasts only invalidation signals and asks the server to verify received signals', () => {
    const postMessage = vi.fn(), close = vi.fn(), check = vi.fn()
    let receive: ((event: { data: unknown }) => void) | null = null
    vi.stubGlobal('BroadcastChannel', class {
      postMessage = postMessage
      close = close
      set onmessage(value: typeof receive) { receive = value }
    })
    const stop = startSessionSync(check)
    publishSessionChange()
    expect(postMessage).toHaveBeenCalledWith('changed')
    receive?.({ data: { authenticated: true, expires_at: 9999999999 } })
    expect(check).not.toHaveBeenCalled()
    receive?.({ data: 'changed' })
    expect(check).toHaveBeenCalledTimes(1)
    stop()
    publishSessionChange()
    expect(postMessage).toHaveBeenCalledTimes(1)
    expect(close).toHaveBeenCalledTimes(1)
  })

  it('supports browsers where BroadcastChannel is unavailable', () => {
    vi.stubGlobal('BroadcastChannel', undefined)
    expect(() => { startSessionSync(vi.fn())(); publishSessionChange() }).not.toThrow()
  })
})
