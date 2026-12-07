import { pageActive } from './polling'

const controls = 'a[href],button,input,textarea,select,summary,label,[contenteditable="true"],[role="button"],[role="tab"],[role="checkbox"],[role="switch"],[role="menuitem"],[role="option"],[role="combobox"],[role="slider"]'
const ignored = '[data-session-logout],[disabled],[aria-disabled="true"],[inert]'
const scrollKeys = new Set(['ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight', 'PageUp', 'PageDown', 'Home', 'End', ' '])

export function isSessionActivity(event: Event) {
  if (!event.isTrusted || !(event.target instanceof Element) || event.target.closest(ignored)) return false
  if (event.type === 'wheel') {
    const wheel = event as WheelEvent
    return !wheel.ctrlKey && (wheel.deltaX !== 0 || wheel.deltaY !== 0)
  }
  if (event.type === 'touchmove') return true
  if (event.type === 'keydown') {
    const key = event as KeyboardEvent
    if (key.repeat || key.ctrlKey || key.metaKey || key.altKey || ['Shift', 'Control', 'Alt', 'Meta', 'CapsLock'].includes(key.key)) return false
    return key.key === 'Tab' || scrollKeys.has(key.key) || !!event.target.closest(controls)
  }
  return ['click', 'input', 'change'].includes(event.type) && !!event.target.closest(controls)
}

export function startSessionActivity({ renew, check }: {
  renew: () => Promise<void>
  check: () => Promise<void>
}) {
  const events = ['click', 'input', 'change', 'keydown', 'wheel', 'touchmove']
  const options = { capture: true, passive: true }
  function activity(event: Event) {
    if (pageActive() && document.hasFocus() && isSessionActivity(event)) void renew()
  }
  function resume() {
    if (pageActive()) void check()
  }
  for (const event of events) document.addEventListener(event, activity, options)
  document.addEventListener('visibilitychange', resume)
  window.addEventListener('online', resume)
  return () => {
    for (const event of events) document.removeEventListener(event, activity, options)
    document.removeEventListener('visibilitychange', resume)
    window.removeEventListener('online', resume)
  }
}
