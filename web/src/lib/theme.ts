import { useLayoutEffect, useState } from 'react'

export type ThemeMode = 'system' | 'light' | 'dark'

const THEME_KEY = 'signplex:theme'

function readStoredTheme(): ThemeMode {
  try {
    const raw = localStorage.getItem(THEME_KEY)
    if (raw === 'light' || raw === 'dark') return raw
  } catch { /* Ignore storage restrictions in private mode. */ }
  return 'system'
}

export function applyTheme(mode: ThemeMode) {
  if (typeof document === 'undefined') return
  const root = document.documentElement
  if (mode === 'system') root.removeAttribute('data-theme')
  else root.setAttribute('data-theme', mode)
}

export function useThemeMode() {
  const [mode, setMode] = useState<ThemeMode>(readStoredTheme)

  useLayoutEffect(() => {
    applyTheme(mode)
  }, [mode])

  function update(next: ThemeMode) {
    try {
      // Keep storage clean when returning to system default so fresh/logged-out state leaves zero keys.
      if (next === 'system') localStorage.removeItem(THEME_KEY)
      else localStorage.setItem(THEME_KEY, next)
    } catch { /* Ignore storage restrictions. */ }
    setMode(next)
  }

  return [mode, update] as const
}
