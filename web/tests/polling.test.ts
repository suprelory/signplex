import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { startPolling } from '../src/lib/polling'

let documentEvents: EventTarget & { hidden: boolean }
let windowEvents: EventTarget
let network: { onLine: boolean }
let stop: (() => void) | undefined

beforeEach(() => {
  vi.useFakeTimers()
  documentEvents = Object.assign(new EventTarget(), { hidden: false })
  windowEvents = new EventTarget()
  network = { onLine: true }
  vi.stubGlobal('document', documentEvents)
  vi.stubGlobal('window', windowEvents)
  vi.stubGlobal('navigator', network)
})
afterEach(() => {
  stop?.()
  stop = undefined
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('poll scheduling', () => {
  it('waits for a slow request before scheduling the next one', async () => {
    let resolve!: (delay: number) => void
    const first = new Promise<number>(done => { resolve = done })
    const run = vi.fn().mockReturnValueOnce(first).mockResolvedValue(2000)
    stop = startPolling({ run })
    await vi.advanceTimersByTimeAsync(10000)
    windowEvents.dispatchEvent(new Event('online'))
    documentEvents.dispatchEvent(new Event('visibilitychange'))
    expect(run).toHaveBeenCalledTimes(1)
    resolve(2000)
    await vi.advanceTimersByTimeAsync(1999)
    expect(run).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(run).toHaveBeenCalledTimes(2)
  })

  it('aborts on hide, pauses offline, and immediately refreshes once on return', async () => {
    const signals: AbortSignal[] = []
    const run = vi.fn((signal: AbortSignal) => {
      signals.push(signal)
      return new Promise<number>(() => {})
    })
    stop = startPolling({ run })
    documentEvents.hidden = true
    documentEvents.dispatchEvent(new Event('visibilitychange'))
    expect(signals[0].aborted).toBe(true)
    await vi.advanceTimersByTimeAsync(120000)
    network.onLine = false
    documentEvents.hidden = false
    documentEvents.dispatchEvent(new Event('visibilitychange'))
    expect(run).toHaveBeenCalledTimes(1)
    network.onLine = true
    windowEvents.dispatchEvent(new Event('online'))
    documentEvents.dispatchEvent(new Event('visibilitychange'))
    expect(run).toHaveBeenCalledTimes(2)
    network.onLine = false
    windowEvents.dispatchEvent(new Event('offline'))
    expect(signals[1].aborted).toBe(true)
  })

  it('defers the initial request when mounted in a hidden tab', async () => {
    documentEvents.hidden = true
    const run = vi.fn().mockResolvedValue(3000)
    stop = startPolling({ run })
    await vi.advanceTimersByTimeAsync(120000)
    expect(run).not.toHaveBeenCalled()
    documentEvents.hidden = false
    documentEvents.dispatchEvent(new Event('visibilitychange'))
    expect(run).toHaveBeenCalledTimes(1)
  })

  it('backs off on failures, caps the delay, and resets it after recovery', async () => {
    const run = vi.fn().mockRejectedValue(new Error('offline'))
    const onError = vi.fn()
    stop = startPolling({ run, onError, maxRetryDelay: 20000 })
    for (const [index, delay] of [5000, 10000, 20000, 20000].entries()) {
      await vi.advanceTimersByTimeAsync(delay - 1)
      expect(run).toHaveBeenCalledTimes(index + 1)
      await vi.advanceTimersByTimeAsync(1)
      expect(run).toHaveBeenCalledTimes(index + 2)
    }
    run.mockResolvedValueOnce(2000)
    await vi.advanceTimersByTimeAsync(20000)
    await vi.advanceTimersByTimeAsync(2000)
    const attempts = run.mock.calls.length
    await vi.advanceTimersByTimeAsync(4999)
    expect(run).toHaveBeenCalledTimes(attempts)
    await vi.advanceTimersByTimeAsync(1)
    expect(run).toHaveBeenCalledTimes(attempts + 1)
    expect(onError).toHaveBeenCalled()
  })

  it('stops after a terminal result but rechecks on return, and removes listeners on cleanup', async () => {
    const run = vi.fn().mockResolvedValue(false)
    stop = startPolling({ run })
    await vi.advanceTimersByTimeAsync(120000)
    expect(run).toHaveBeenCalledTimes(1)
    documentEvents.dispatchEvent(new Event('visibilitychange'))
    expect(run).toHaveBeenCalledTimes(2)
    stop()
    documentEvents.dispatchEvent(new Event('visibilitychange'))
    windowEvents.dispatchEvent(new Event('online'))
    await vi.advanceTimersByTimeAsync(120000)
    expect(run).toHaveBeenCalledTimes(2)
  })

  it('ignores a late result from a cancelled request', async () => {
    let resolve!: (delay: number) => void
    const run = vi.fn().mockReturnValueOnce(new Promise<number>(done => { resolve = done })).mockResolvedValue(false)
    stop = startPolling({ run })
    documentEvents.hidden = true
    documentEvents.dispatchEvent(new Event('visibilitychange'))
    documentEvents.hidden = false
    documentEvents.dispatchEvent(new Event('visibilitychange'))
    resolve(1000)
    await vi.advanceTimersByTimeAsync(60000)
    expect(run).toHaveBeenCalledTimes(2)
  })
})
