import { useEffect } from 'react'
import { pageActive } from '../lib/polling'
import { startSessionActivity } from '../lib/session-activity'
import { startSessionSync } from '../lib/session-sync'
import { useSessionStore } from '../stores/session'

export function useSessionActivity() {
  const session = useSessionStore(state => state.session)
  const loggingOut = useSessionStore(state => state.loggingOut)
  const check = useSessionStore(state => state.check)
  const renew = useSessionStore(state => state.renew)
  const enabled = !!session?.authenticated && session.protected && !loggingOut
  useEffect(() => {
    const stopSync = startSessionSync(() => { void check(true) })
    function resume() {
      if (pageActive()) void check()
    }
    document.addEventListener('visibilitychange', resume)
    window.addEventListener('online', resume)
    return () => {
      stopSync()
      document.removeEventListener('visibilitychange', resume)
      window.removeEventListener('online', resume)
    }
  }, [check])
  useEffect(() => {
    if (enabled) return startSessionActivity(renew)
  }, [enabled, renew])
  useEffect(() => {
    if (!enabled || session?.server_time === undefined || session.expires_at === undefined) return
    // Check with the server before expiring: another tab may have renewed this
    // cookie. Relative server times also tolerate an incorrect browser clock.
    const delay = Math.max(1000, (session.expires_at - session.server_time + 1) * 1000)
    const timer = setTimeout(() => { if (pageActive()) void check() }, delay)
    return () => clearTimeout(timer)
  }, [enabled, session, check])
}
