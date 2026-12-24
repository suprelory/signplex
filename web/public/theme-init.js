// Run before the first paint, even when the application bundle is still loading.
(() => {
  const root = document.documentElement
  try {
    const saved = localStorage.getItem('signplex:theme')
    if (saved === 'light' || saved === 'dark') root.dataset.theme = saved
  } catch {
    // The CSS and media queries still follow the system when storage is unavailable.
  }

  // Browser chrome uses the system preference independently of CSS color-scheme.
  const colors = Array.from(document.querySelectorAll('meta[name="theme-color"]'), tag => [tag, tag.media])
  function syncThemeColor() {
    const mode = root.dataset.theme
    for (const [tag, media] of colors) {
      tag.media = mode ? (media.includes(mode) ? 'all' : 'not all') : media
    }
  }
  syncThemeColor()
  new MutationObserver(syncThemeColor).observe(root, { attributeFilter: ['data-theme'] })
})()
