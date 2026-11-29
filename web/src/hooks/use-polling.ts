import { useEffect, useEffectEvent } from 'react'
import type { DependencyList } from 'react'
import { startPolling } from '../lib/polling'

export function usePolling(
  run: (signal: AbortSignal) => Promise<number | false>,
  dependencies: DependencyList,
  { enabled = true, onError }: { enabled?: boolean; onError?: (error: unknown) => void } = {},
) {
  const poll = useEffectEvent(run)
  const report = useEffectEvent((error: unknown) => onError?.(error))
  useEffect(() => {
    if (enabled) return startPolling({ run: poll, onError: report })
  }, [enabled, ...dependencies])
}
