import { useSyncExternalStore } from 'react'
import { pageActive } from '../lib/polling'

function subscribe(change: () => void) {
  document.addEventListener('visibilitychange', change)
  window.addEventListener('online', change)
  window.addEventListener('offline', change)
  return () => {
    document.removeEventListener('visibilitychange', change)
    window.removeEventListener('online', change)
    window.removeEventListener('offline', change)
  }
}
export const usePageActive = () => useSyncExternalStore(subscribe, pageActive)
