export const pageActive = () => !document.hidden && navigator.onLine !== false

// Schedule after completion, not on a fixed interval: slow requests never overlap.
export function startPolling({ run, onError = () => {}, retryDelay = 5000, maxRetryDelay = 60000 }: {
  run: (signal: AbortSignal) => Promise<number | false>
  onError?: (error: unknown) => void
  retryDelay?: number
  maxRetryDelay?: number
}) {
  let stopped = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let request: AbortController | undefined
  let failures = 0

  function pause() {
    clearTimeout(timer)
    timer = undefined
    request?.abort()
    request = undefined
  }
  async function tick() {
    if (stopped || !pageActive() || request) return
    clearTimeout(timer)
    const controller = new AbortController()
    request = controller
    let delay: number | false = false
    try {
      delay = await run(controller.signal)
      if (request === controller) failures = 0
    } catch (error) {
      if (request !== controller || controller.signal.aborted) return
      delay = Math.min(maxRetryDelay, retryDelay * 2 ** Math.min(failures++, 8))
      onError(error)
    } finally {
      if (request === controller) {
        request = undefined
        if (!stopped && pageActive() && delay !== false) timer = setTimeout(() => void tick(), delay)
      }
    }
  }
  function resume() {
    if (pageActive()) void tick()
    else pause()
  }
  document.addEventListener('visibilitychange', resume)
  window.addEventListener('online', resume)
  window.addEventListener('offline', resume)
  void tick()
  return () => {
    stopped = true
    pause()
    document.removeEventListener('visibilitychange', resume)
    window.removeEventListener('online', resume)
    window.removeEventListener('offline', resume)
  }
}
