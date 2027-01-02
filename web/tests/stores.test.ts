import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { toast } from 'sonner'
import { api, clock } from '../src/api'
import type { Batch, Run, SiteView } from '../src/api'
import { execute } from '../src/lib/site-actions'
import { useSessionStore } from '../src/stores/session'
import { useUIStore } from '../src/stores/ui'
import { useWorkspaceStore } from '../src/stores/workspace'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn(), dismiss: vi.fn() } }))

const fetchMock = vi.fn<typeof fetch>()
function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(done => { resolve = done })
  return { promise, resolve }
}
const overview = (as_of = 1) => ({ as_of, sites: [], proxies: [], balances: {}, activity: [] })
const authenticated = { authenticated: true, protected: true }
const loggedOut = { authenticated: false, protected: true }

beforeEach(() => {
  vi.stubGlobal('fetch', fetchMock)
  const location = new URL('https://signplex.test/sites')
  const pushState = vi.fn((_state, _title, url: URL) => { location.href = url.href })
  vi.stubGlobal('window', { location, history: { pushState }, dispatchEvent: vi.fn() })
  fetchMock.mockReset()
  useSessionStore.getState().expire()
  vi.clearAllMocks()
})
afterEach(() => {
  useSessionStore.getState().expire()
  vi.unstubAllGlobals()
})

describe('workspace requests', () => {
  it('keeps the refresh button available during a poll and busy throughout its manual replacement', async () => {
    const { reset, poll, refresh } = useWorkspaceStore.getState()
    reset(true)
    fetchMock.mockResolvedValueOnce(Response.json(overview()))
    await refresh()
    const background = deferred<Response>(), manual = deferred<Response>()
    fetchMock.mockReturnValueOnce(background.promise).mockReturnValueOnce(manual.promise)
    const polling = poll(new AbortController().signal)
    expect(useWorkspaceStore.getState().loading).toBe(false)
    const refreshing = refresh()
    background.resolve(Response.json(overview(2)))
    await polling
    expect(useWorkspaceStore.getState().loading).toBe(true)
    manual.resolve(Response.json(overview(3)))
    await refreshing
    expect(useWorkspaceStore.getState()).toMatchObject({ data: overview(3), loading: false })
  })

  it('reuses time formatters per zone and date detail, including unsupported zones', () => {
    const constructor = vi.spyOn(Intl, 'DateTimeFormat')
    try {
      const at = 1796025600
      const full = clock(at, 'Asia/Shanghai', 'full')
      expect(clock(at, 'Asia/Shanghai', 'full')).toBe(full)
      expect(clock(at, 'Asia/Shanghai')).not.toBe(full)
      expect(constructor).toHaveBeenCalledTimes(2)
      const utc = clock(at, 'UTC', true)
      expect(clock(at, 'Example/Invalid', true)).toBe(utc + ' UTC')
      expect(clock(at + 60, 'Example/Invalid', true)).toMatch(/ UTC$/)
      expect(constructor).toHaveBeenCalledTimes(4)
    } finally { constructor.mockRestore() }
  })

  it('polls every four seconds for manual or observed runs and slows down after completion', async () => {
    const { poll, reset } = useWorkspaceStore.getState()
    reset(true)
    const signal = new AbortController().signal
    const snapshot = (state: string) => Response.json({ ...overview(), sites: [{ today: { account: state } }] })
    fetchMock.mockResolvedValueOnce(snapshot('signed'))
    expect(await poll(signal, true)).toBe(4000)
    for (const state of ['pending', 'checking', 'submitting', 'verifying']) {
      fetchMock.mockResolvedValueOnce(snapshot(state))
      expect(await poll(signal)).toBe(4000)
    }
    const waiting = { kind: 'new-api', today: { account: 'verifying' }, today_retries: { account: 1800000000 } }
    fetchMock.mockResolvedValueOnce(Response.json({ ...overview(), sites: [waiting] }))
    expect(await poll(signal)).toBe(60000)
    fetchMock.mockResolvedValueOnce(Response.json({ ...overview(), sites: [waiting, { today: { other: 'checking' } }] }))
    expect(await poll(signal)).toBe(4000)
    fetchMock.mockResolvedValueOnce(snapshot('failed'))
    expect(await poll(signal)).toBe(60000)
  })

  it('joins a running refresh for background polls without invalidating page queries again', async () => {
    useWorkspaceStore.getState().reset(true)
    const first = deferred<Response>()
    fetchMock.mockReturnValueOnce(first.promise).mockResolvedValueOnce(Response.json(overview(2)))
    const refresh = useWorkspaceStore.getState().refresh()
    const poll = useWorkspaceStore.getState().poll(new AbortController().signal)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock.mock.calls[0][1]?.signal?.aborted).toBe(false)
    first.resolve(Response.json(overview()))
    await Promise.all([refresh, poll])
    await useWorkspaceStore.getState().poll(new AbortController().signal)
    expect(useWorkspaceStore.getState()).toMatchObject({ data: overview(2), revision: 1 })
  })

  it('cancels background work when the poll owner pauses', async () => {
    useWorkspaceStore.getState().reset(true)
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise)
    const controller = new AbortController()
    const poll = useWorkspaceStore.getState().poll(controller.signal)
    controller.abort()
    expect(fetchMock.mock.calls[0][1]?.signal?.aborted).toBe(true)
    expect(useWorkspaceStore.getState().loading).toBe(false)
    pending.resolve(Response.json(overview()))
    await poll
    expect(useWorkspaceStore.getState().data).toBeNull()
  })

  it('keeps the newest refresh when responses arrive out of order', async () => {
    useWorkspaceStore.getState().reset(true)
    const first = deferred<Response>()
    fetchMock.mockReturnValueOnce(first.promise).mockResolvedValueOnce(Response.json(overview(2)))
    const old = useWorkspaceStore.getState().refresh()
    const oldSignal = fetchMock.mock.calls[0][1]?.signal
    await useWorkspaceStore.getState().refresh()
    expect(oldSignal?.aborted).toBe(true)
    first.resolve(Response.json(overview(1)))
    await old
    expect(useWorkspaceStore.getState()).toMatchObject({ data: overview(2), revision: 1, loading: false, error: '' })
  })

  it('keeps cached data on failure and recovers on a later refresh', async () => {
    useWorkspaceStore.getState().reset(true)
    fetchMock.mockResolvedValueOnce(Response.json(overview()))
      .mockResolvedValueOnce(Response.json({ error: '暂时不可用' }, { status: 503 }))
      .mockResolvedValueOnce(Response.json(overview(3)))
    await useWorkspaceStore.getState().refresh()
    await useWorkspaceStore.getState().refresh()
    expect(useWorkspaceStore.getState()).toMatchObject({ data: overview(), error: '暂时不可用', loading: false, revision: 1 })
    await useWorkspaceStore.getState().refresh()
    expect(useWorkspaceStore.getState()).toMatchObject({ data: overview(3), error: '', revision: 2 })
  })

  it('discards a pending request after session expiry and suppresses its late 401', async () => {
    useWorkspaceStore.getState().reset(true)
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise)
    const refresh = useWorkspaceStore.getState().refresh()
    useSessionStore.getState().expire()
    pending.resolve(Response.json({ error: '未登录' }, { status: 401 }))
    await refresh
    await useWorkspaceStore.getState().refresh()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(window.dispatchEvent).not.toHaveBeenCalled()
    expect(useWorkspaceStore.getState()).toMatchObject({ data: null, error: '', loading: false, revision: 0 })
  })
})

describe('session lifecycle', () => {
  it('ignores a late 401 from a previous session but dispatches a current 401', async () => {
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise).mockResolvedValueOnce(Response.json(authenticated))
    const stale = api('/settings', 'PUT', { user_agent: 'old' }).catch(error => error)
    await useSessionStore.getState().login('new-token')
    pending.resolve(Response.json({ error: '旧会话已过期' }, { status: 401 }))
    expect(await stale).toMatchObject({ name: 'AbortError' })
    expect(window.dispatchEvent).not.toHaveBeenCalled()
    expect(useSessionStore.getState().session).toEqual(authenticated)
    fetchMock.mockResolvedValueOnce(Response.json({ error: '请重新登录' }, { status: 401 }))
    await expect(api('/settings')).rejects.toThrow('请重新登录')
    expect(window.dispatchEvent).toHaveBeenCalledWith(expect.objectContaining({ type: 'signplex:login' }))
  })

  it('discards successful writes that finish after their session ends', async () => {
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise)
    const stale = api('/sites/old', 'DELETE').catch(error => error)
    useSessionStore.getState().expire()
    pending.resolve(new Response(null, { status: 204 }))
    expect(await stale).toMatchObject({ name: 'AbortError' })
  })

  it('retries initial connection failures and clears state only after successful logout', async () => {
    fetchMock.mockRejectedValueOnce(new Error('断开连接')).mockResolvedValueOnce(Response.json(authenticated))
    await useSessionStore.getState().load()
    expect(useSessionStore.getState().error).toBe('断开连接')
    await useSessionStore.getState().load()
    expect(useSessionStore.getState()).toMatchObject({ session: authenticated, error: '' })
    fetchMock.mockResolvedValueOnce(Response.json(overview()))
    await useWorkspaceStore.getState().refresh()
    const dialog = { kind: 'site' } as const
    useUIStore.getState().open(dialog)
    fetchMock.mockResolvedValueOnce(Response.json({ error: '退出失败' }, { status: 503 }))
    await useSessionStore.getState().logout()
    expect(useSessionStore.getState().session).toEqual(authenticated)
    expect(useWorkspaceStore.getState().data).toEqual(overview())
    expect(useUIStore.getState().dialog).toBe(dialog)
    expect(toast.error).toHaveBeenCalledWith('退出失败')
    fetchMock.mockResolvedValueOnce(new Response(null, { status: 204 }))
    await useSessionStore.getState().logout()
    expect(useSessionStore.getState()).toMatchObject({ session: loggedOut, loggingOut: false })
    expect(useWorkspaceStore.getState().data).toBeNull()
    expect(useUIStore.getState()).toMatchObject({ dialog: null, confirmation: null, busy: new Map() })
  })

  it('rejects invalid credentials and ignores an obsolete login response', async () => {
    fetchMock.mockResolvedValueOnce(Response.json({ error: '令牌错误' }, { status: 401 }))
    await expect(useSessionStore.getState().login('invalid')).rejects.toThrow('令牌错误')
    expect(useSessionStore.getState().session).toEqual(loggedOut)
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise)
    const login = useSessionStore.getState().login('old-token')
    useSessionStore.getState().expire()
    pending.resolve(Response.json(authenticated))
    await login
    expect(useSessionStore.getState().session).toEqual(loggedOut)
    expect(useWorkspaceStore.getState().data).toBeNull()
    expect(useSessionStore.getState()).not.toHaveProperty('token')
  })

  it('prevents duplicate logout requests', async () => {
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise)
    const first = useSessionStore.getState().logout()
    await useSessionStore.getState().logout()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    pending.resolve(new Response(null, { status: 204 }))
    await first
  })
})

describe('shared UI actions', () => {
  it('allows sibling runs, but locks their site and the configuration they share', async () => {
    const { act } = useUIStore.getState()
    const site = '/sites/one'
    const account = site + '/accounts/a'
    const sibling = site + '/accounts/ab'
    const run = { kind: 'run' as const, uses: ['/proxies/p', '/verification-platforms'] }
    const first = deferred<void>()
    const second = deferred<void>()
    const a = act(account, () => first.promise, run)
    const b = act(sibling, () => second.promise, run)
    const blocked = vi.fn(async () => {})
    const independent = vi.fn(async () => {})
    await act(site, blocked, run)
    await act(account, blocked, { kind: 'test' })
    await act('/proxies/p', blocked)
    await act('/verification-platforms/solverq', blocked)
    await act('/sites/one-more', independent, run)
    await act('settings', independent)
    await act('/proxies/p2', independent)
    expect(independent).toHaveBeenCalledTimes(3)
    first.resolve()
    await a
    expect([...useUIStore.getState().busy.keys()]).toEqual([sibling])
    await act(site, blocked)
    await act('/proxies/p', blocked)
    expect(blocked).not.toHaveBeenCalled()
    second.resolve()
    await b
    const wholeSite = act(site, () => first.promise, run)
    await act(account, blocked)
    await wholeSite
    const edit = act('/proxies/p', () => first.promise)
    await act(account, blocked, run)
    await edit
    expect(blocked).not.toHaveBeenCalled()
    expect(useUIStore.getState().busy.size).toBe(0)
  })

  it('locks synchronously against duplicate actions and refreshes once on success', async () => {
    useWorkspaceStore.getState().reset(true)
    fetchMock.mockResolvedValueOnce(Response.json(overview()))
    const pending = deferred<void>()
    const work = vi.fn(() => pending.promise)
    const { act } = useUIStore.getState()
    const first = act('run', work)
    await act('run', work)
    expect(work).toHaveBeenCalledTimes(1)
    expect([...useUIStore.getState().busy.keys()]).toEqual(['run'])
    pending.resolve()
    await first
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(useUIStore.getState().busy.size).toBe(0)
  })

  it('reports a failed action and unlocks for retry', async () => {
    const { act } = useUIStore.getState()
    await act('run', async () => { throw new Error('签到失败') })
    expect(toast.error).toHaveBeenCalledWith('签到失败')
    expect(useUIStore.getState().busy.size).toBe(0)
    expect(fetchMock).not.toHaveBeenCalled()
    const retry = vi.fn(async () => {})
    await act('run', retry)
    expect(retry).toHaveBeenCalledOnce()
  })

  it('prevents an old session action from changing the new session UI or busy state', async () => {
    const oldUI = useUIStore.getState()
    const pending = deferred<void>()
    const oldAction = oldUI.act('old', async () => {
      await pending.promise
      oldUI.open({ kind: 'site' })
      oldUI.notify('旧任务已完成')
      oldUI.navigate('/sites/old')
    })
    useSessionStore.getState().expire()
    const next = deferred<void>()
    const nextAction = useUIStore.getState().act('new', () => next.promise)
    pending.resolve()
    await oldAction
    expect(useUIStore.getState().dialog).toBeNull()
    expect([...useUIStore.getState().busy.keys()]).toEqual(['new'])
    expect(toast.success).not.toHaveBeenCalled()
    expect(fetchMock).not.toHaveBeenCalled()
    expect(window.history.pushState).not.toHaveBeenCalled()
    next.resolve()
    await nextAction
  })

  it('does not close a replacement dialog or navigate back when an old editor finishes', async () => {
    useWorkspaceStore.getState().reset(true)
    const { open, closeDialog, saved, confirm, closeConfirmation } = useUIStore.getState()
    const old = { kind: 'site' } as const
    const next = { kind: 'proxy' } as const
    open(old)
    open(next)
    closeDialog(old)
    expect(useUIStore.getState().dialog).toBe(next)
    fetchMock.mockResolvedValueOnce(Response.json(overview()))
    await saved(old, '站点已创建', 'old')
    expect(useUIStore.getState().dialog).toBe(next)
    expect(window.history.pushState).not.toHaveBeenCalled()
    const first = { resource: '/sites/old', title: '删除', description: '旧请求', actionLabel: '删除', work: async () => {} }
    const second = { ...first, description: '新请求' }
    confirm(first)
    confirm(second)
    closeConfirmation(first)
    expect(useUIStore.getState().confirmation).toBe(second)
  })

  describe('manual batches', () => {
    const account = { account_id: 'a', name: '工作账号', enabled: true, proxy_id: '' }
    const site = { site_id: 's', name: '主站', kind: 'new-api', enabled: true, proxy_id: '', accounts: [account] } as unknown as SiteView
    const run = (state: string) => ({ run_id: 7, account_id: 'a', account_name: account.name, site_id: 's', site_kind: 'new-api', state }) as Run
    const batch = (state: string, running = true): Batch => ({
      batch_id: 'b/1', running, total: 1, completed: state === 'signed' ? 1 : 0, newly_signed: 0, new_quota: 0, new_reward_usd: null, accounts: [run(state)],
    })
    const lock = '/sites/s/accounts/a'
    const settle = () => vi.advanceTimersByTimeAsync(0)
    beforeEach(() => { vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] }) })
    afterEach(() => { vi.useRealTimers() })

    it('shows progress, keeps the lock until the server finishes and reports the end outside the dialog', async () => {
      useWorkspaceStore.getState().reset(true)
      fetchMock.mockResolvedValueOnce(Response.json(batch('pending'), { status: 202 }))
        .mockResolvedValueOnce(Response.json(batch('submitting')))
        .mockResolvedValueOnce(Response.json(batch('signed', false)))
        .mockResolvedValueOnce(Response.json(overview()))
      execute(useUIStore.getState(), site, site.accounts[0])
      await settle()
      const dialog = useUIStore.getState().dialog
      expect(dialog).toEqual({ kind: 'batch', id: 'b/1' })
      expect(useUIStore.getState().busy.get(lock)?.kind).toBe('run')
      await vi.advanceTimersByTimeAsync(2000)
      expect(fetchMock.mock.calls[1][0]).toBe('/api/v1/runs/batches/b%2F1')
      expect(useUIStore.getState().batches.get('b/1')?.accounts[0].state).toBe('submitting')
      useUIStore.getState().closeDialog(dialog!)
      await vi.advanceTimersByTimeAsync(2000)
      await settle()
      expect(useUIStore.getState().batches.get('b/1')).toMatchObject({ running: false, completed: 1 })
      expect(fetchMock.mock.calls[3][0]).toBe('/api/v1/overview')
      expect(useUIStore.getState().busy.size).toBe(0)
      expect(toast.success).toHaveBeenCalledWith('工作账号 签到已结束，可在执行记录中查看结果')
    })

    it('retries progress reads with backoff and stops when the server no longer knows the batch', async () => {
      useWorkspaceStore.getState().reset(true)
      fetchMock.mockResolvedValueOnce(Response.json(batch('pending'), { status: 202 }))
        .mockRejectedValueOnce(new TypeError('网络中断'))
        .mockResolvedValueOnce(Response.json({ error: '找不到指定的资源' }, { status: 404 }))
        .mockResolvedValueOnce(Response.json(overview()))
      execute(useUIStore.getState(), site, site.accounts[0])
      await settle()
      await vi.advanceTimersByTimeAsync(2000)
      expect(fetchMock).toHaveBeenCalledTimes(2)
      await vi.advanceTimersByTimeAsync(3999)
      expect(fetchMock).toHaveBeenCalledTimes(2)
      await vi.advanceTimersByTimeAsync(1)
      await settle()
      expect(useUIStore.getState().batches.get('b/1')).toMatchObject({ running: false, error: expect.stringContaining('服务可能已重启') })
      expect(toast.error).not.toHaveBeenCalled()
      expect(useUIStore.getState().busy.size).toBe(0)
    })

    it('stops following when the session ends', async () => {
      fetchMock.mockResolvedValueOnce(Response.json(batch('pending'), { status: 202 }))
      execute(useUIStore.getState(), site, site.accounts[0])
      await settle()
      useSessionStore.getState().expire()
      await vi.advanceTimersByTimeAsync(2000)
      expect(fetchMock).toHaveBeenCalledTimes(1)
      expect(useUIStore.getState()).toMatchObject({ dialog: null, batches: new Map(), busy: new Map() })
      expect(toast.success).not.toHaveBeenCalled()
    })
  })

  it('does not override navigation while waiting for the post-save refresh', async () => {
    useWorkspaceStore.getState().reset(true)
    const dialog = { kind: 'site' } as const
    useUIStore.getState().open(dialog)
    const pending = deferred<Response>()
    fetchMock.mockReturnValueOnce(pending.promise)
    const save = useUIStore.getState().saved(dialog, '站点已创建', 'created')
    window.location.pathname = '/settings'
    pending.resolve(Response.json(overview()))
    await save
    expect(window.location.pathname).toBe('/settings')
    expect(window.history.pushState).not.toHaveBeenCalled()
  })
})
