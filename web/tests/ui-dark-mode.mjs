import assert from 'node:assert/strict'

// Contrast of the computed foreground over the nearest opaque background.
function contrastReport(control) {
  const probe = document.createElement('canvas').getContext('2d', { willReadFrequently: true })
  const parse = value => {
    probe.clearRect(0, 0, 1, 1)
    probe.fillStyle = value
    probe.fillRect(0, 0, 1, 1)
    const [r, g, b, alpha] = probe.getImageData(0, 0, 1, 1).data
    return [r, g, b, alpha / 255]
  }
  const luminance = ([r, g, b]) => [r, g, b].reduce((sum, v, i) => {
    const n = v / 255
    return sum + [0.2126, 0.7152, 0.0722][i] * (n <= 0.04045 ? n / 12.92 : ((n + 0.055) / 1.055) ** 2.4)
  }, 0)
  const background = element => {
    for (let node = element; node; node = node.parentElement) {
      const color = parse(getComputedStyle(node).backgroundColor)
      if (color[3] > 0.9) return color
    }
    return parse(getComputedStyle(document.documentElement).backgroundColor)
  }
  const ratio = (a, b) => {
    const blended = a.slice(0, 3).map((v, i) => v * a[3] + b[i] * (1 - a[3]))
    const [x, y] = [luminance(blended), luminance(b)].sort((m, n) => n - m)
    return (x + 0.05) / (y + 0.05)
  }
  if (control) {
    const style = getComputedStyle(control)
    const color = control.matches(':focus-visible')
      ? style.boxShadow.match(/([\w-]+\([^()]*\)) 0px 0px 0px 3px/)?.[1]
      : style.borderLeftColor
    return color ? ratio(parse(color), background(control.parentElement)) : 0
  }
  const failures = []
  const seen = new Set()
  for (const element of document.querySelectorAll('h1, h2, strong, p, small, td, th, a, button, label, [data-slot="badge"]')) {
    if (!element.checkVisibility() || !element.textContent.trim() || element.closest('[aria-hidden="true"], .sr-only, .activity-panel')) continue
    const style = getComputedStyle(element)
    const value = ratio(parse(style.color), background(element))
    const minimum = parseFloat(style.fontSize) >= 24 || (parseFloat(style.fontSize) >= 18.66 && Number(style.fontWeight) >= 700) ? 3 : 4.5
    const key = element.tagName + style.color + style.backgroundColor
    if (value < minimum && !seen.has(key)) {
      seen.add(key)
      failures.push(`${element.tagName.toLowerCase()} "${element.textContent.trim().slice(0, 20)}" ${value.toFixed(2)}`)
    }
  }
  return failures
}

export async function checkDarkMode(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL, viewport: { width: 1440, height: 1000 }, colorScheme: 'dark', reducedMotion: 'reduce' })
  try {
    await context.request.post('/api/v1/session', { data: { token: adminToken } })
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    const errors = []
    page.on('pageerror', error => errors.push(String(error)))
    await page.route('**/api/v1/sites/*/icon*', route => route.fulfill({ status: 204 }))

    // The first frame already uses the dark canvas: the stylesheet decides it before any script runs.
    let releaseEntry
    const entryHeld = new Promise(resolve => { releaseEntry = resolve })
    await page.route(/\/assets\/index-[^/]+\.js$/, async route => { await entryHeld; await route.continue() })
    await page.goto('/#/', { waitUntil: 'commit' })
    await page.waitForFunction(() => document.styleSheets.length > 0 && !!document.body)
    const firstFrame = await page.evaluate(() => [getComputedStyle(document.documentElement).colorScheme, getComputedStyle(document.documentElement).backgroundColor])
    releaseEntry()
    assert.equal(firstFrame[0], 'light dark')
    assert.equal(firstFrame[1], 'rgb(18, 17, 25)', 'the page canvas must be dark before the app script runs')

    for (const [route, heading] of [['/', '签到总览'], ['/sites', '站点与账号'], ['/accounts', '账号总览'], ['/runs', '执行记录'], ['/settings', '全局设置']]) {
      await page.goto('/#' + route)
      await page.getByRole('heading', { name: heading, exact: true }).waitFor()
      await page.waitForLoadState('networkidle')
      const failures = await page.evaluate(contrastReport)
      assert.deepEqual(failures, [], `low contrast on ${route}`)
    }
    await page.goto('/#/sites')
    await page.getByRole('button', { name: '添加站点', exact: true }).click()
    const dialog = page.getByRole('dialog')
    await dialog.getByLabel('站点名称', { exact: true }).waitFor()
    assert.deepEqual(await page.evaluate(contrastReport), [], 'low contrast in the site editor')
    const surfaces = await dialog.evaluate(element => [getComputedStyle(element).backgroundColor, getComputedStyle(element.querySelector('input')).backgroundColor])
    assert.deepEqual(surfaces, ['rgb(34, 33, 44)', 'rgb(27, 26, 36)'])

    const input = dialog.getByLabel('站点名称', { exact: true })
    for (const scheme of ['dark', 'light']) {
      await page.emulateMedia({ colorScheme: scheme })
      await dialog.getByLabel('站点类型', { exact: true }).focus()
      await input.evaluate(e => Promise.all(e.getAnimations().map(a => a.finished)))
      const border = await input.evaluate(contrastReport)
      await input.focus()
      await input.and(page.locator(':focus-visible')).waitFor()
      await input.evaluate(e => Promise.all(e.getAnimations().map(a => a.finished)))
      const ring = await input.evaluate(contrastReport)
      assert.ok(Math.min(border, ring) >= 3, `${scheme} input contrast: border ${border}, focus ring ${ring}`)
      console.log(`${scheme} input contrast: border ${border.toFixed(2)}:1, focus ring ${ring.toFixed(2)}:1`)
    }
    await page.keyboard.press('Escape')
    assert.equal(await page.evaluate(() => getComputedStyle(document.documentElement).backgroundColor), 'rgb(246, 246, 250)')
    assert.deepEqual(errors, [])
    console.log('PASS: dark scheme from the first frame without scripts, 4.5:1 text contrast on every page and the site editor, light scheme restored')
  } finally {
    await context.close()
  }
}
