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
    if (control.matches('[role="switch"]')) {
      const track = parse(style.backgroundColor)
      const thumb = parse(getComputedStyle(control.querySelector('[data-slot="switch-thumb"]')).backgroundColor)
      return Math.min(ratio(track, background(control.parentElement)), ratio(thumb, track))
    }
    if (control.matches('[aria-current="page"]')) {
      const marker = getComputedStyle(control, '::before')
      if (marker.content === 'none' || !(parseFloat(marker.width) > 0 && parseFloat(marker.height) > 0)) return 0
      return ratio(parse(marker.backgroundColor), background(control))
    }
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

async function checkTheme(page, mode, scheme) {
  const actual = await page.evaluate(() => {
    const root = document.documentElement
    const colors = [...document.querySelectorAll('meta[name="theme-color"]')]
    return {
      mode: root.dataset.theme ?? null,
      saved: localStorage.getItem('signplex:theme'),
      scheme: getComputedStyle(root).colorScheme,
      canvas: getComputedStyle(root).backgroundColor,
      chrome: colors.filter(tag => matchMedia(tag.media).matches).map(tag => tag.content),
    }
  })
  assert.deepEqual(actual, {
    mode, saved: mode, scheme: mode ?? 'light dark',
    canvas: scheme === 'dark' ? 'rgb(9, 9, 11)' : 'rgb(255, 255, 255)',
    chrome: [scheme === 'dark' ? '#09090b' : '#ffffff'],
  })
}

// Hold the application bundle so React cannot mask an incorrect first paint.
async function checkFirstFrame(page, mode, scheme) {
  const entry = Promise.withResolvers()
  await page.route(/\/assets\/index-[^/]+\.js$/, async route => {
    await entry.promise
    await route.continue()
  }, { times: 1 })
  try {
    if (mode) await page.reload({ waitUntil: 'commit' })
    else await page.goto('/#/', { waitUntil: 'commit' })
    await page.waitForFunction(() => document.styleSheets.length > 0 && !!document.body)
    await checkTheme(page, mode, scheme)
  } finally {
    entry.resolve()
  }
  await page.getByRole('radiogroup', { name: '界面主题' }).waitFor()
  await checkTheme(page, mode, scheme)
}

async function checkThemeControls(page) {
  const sidebar = page.getByRole('radiogroup', { name: '界面主题' })
  const mobile = page.getByRole('button', { name: /^主题：/ })
  await page.evaluate(() => document.fonts.ready)
  for (const width of [799, 800, 801, 1024, 1080, 1081, 1440]) {
    await page.setViewportSize({ width, height: 1000 })
    assert.equal(await mobile.isVisible(), width <= 800, `mobile theme button at ${width}px`)
    assert.equal(await sidebar.isVisible(), width > 800, `sidebar theme options at ${width}px`)
    if (width > 800) {
      const brand = page.locator('.sidebar .brand span')
      const button = await page.locator('.sidebar-collapse').boundingBox()
      const label = await brand.boundingBox()
      assert.ok(label.width > 0 && label.x + label.width <= button.x, `brand overlaps button at ${width}px`)
      assert.ok(await brand.evaluate(e => e.scrollWidth <= e.clientWidth), `brand truncated at ${width}px`)
    }
  }
  for (const [mode, label, system] of [['dark', '深色', 'light'], ['light', '浅色', 'dark']]) {
    await page.emulateMedia({ colorScheme: system })
    await sidebar.getByRole('radio', { name: label }).click()
    await checkTheme(page, mode, mode)
    await checkFirstFrame(page, mode, mode)
    await sidebar.getByRole('radio', { name: '跟随系统' }).click()
    await checkTheme(page, null, system)
  }
}

// Changing the scheme or focus can cancel and replace a transition. Poll the
// current animations on each frame instead of holding a cancelled finished promise.
async function waitForTransitions(page, selector) {
  await page.waitForFunction(query => {
    const controls = document.querySelectorAll(query)
    return controls.length > 0 && [...controls].every(control =>
      !control.getAnimations().some(animation => animation.playState === 'running' || animation.pending))
  }, selector)
}

async function checkControlContrast(page) {
  await page.goto('/#/settings/cleanup')
  const toggle = page.getByRole('switch', { name: '启用自动清理' })
  await toggle.uncheck()
  const active = page.locator('.side-nav [aria-current="page"]')
  const presets = page.locator('.cleanup-presets button')
  for (const [scheme, days] of [['light', '7'], ['dark', '30']]) {
    await page.emulateMedia({ colorScheme: scheme })
    await page.getByRole('button', { name: days + ' 天', exact: true }).click()
    await page.mouse.move(0, 0)
    await waitForTransitions(page, '.cleanup-presets button, .side-nav a, [role="switch"]')
    assert.ok(await toggle.evaluate(contrastReport) >= 3, `${scheme} unchecked switch contrast`)
    assert.ok(await active.evaluate(contrastReport) >= 3, `${scheme} current page indicator contrast`)
    await page.getByRole('button', { name: '收起侧边栏' }).click()
    assert.ok(await active.evaluate(contrastReport) >= 3, `${scheme} collapsed indicator contrast`)
    await page.getByRole('button', { name: '展开侧边栏' }).click()
    const selected = presets.and(page.locator('[aria-pressed="true"]'))
    assert.equal(await selected.textContent(), days + ' 天')
    assert.ok(await selected.evaluate(contrastReport) >= 3, `${scheme} selected preset border`)
    const fills = await presets.evaluateAll(items => items.map(item => getComputedStyle(item).backgroundColor))
    assert.notEqual(fills[0], fills[1], `${scheme} selected and unselected presets look identical`)
  }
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

    await checkFirstFrame(page, null, 'dark')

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
    assert.deepEqual(surfaces, ['rgb(9, 9, 11)', 'rgb(9, 9, 11)'])

    const input = dialog.getByLabel('站点名称', { exact: true })
    for (const scheme of ['dark', 'light']) {
      await page.emulateMedia({ colorScheme: scheme })
      await dialog.getByLabel('站点类型', { exact: true }).focus()
      await waitForTransitions(page, '[role="dialog"] input')
      const border = await input.evaluate(contrastReport)
      await input.focus()
      await input.and(page.locator(':focus-visible')).waitFor()
      await waitForTransitions(page, '[role="dialog"] input')
      const ring = await input.evaluate(contrastReport)
      assert.ok(Math.min(border, ring) >= 3, `${scheme} input contrast: border ${border}, focus ring ${ring}`)
      console.log(`${scheme} input contrast: border ${border.toFixed(2)}:1, focus ring ${ring.toFixed(2)}:1`)
    }
    await page.keyboard.press('Escape')
    await checkTheme(page, null, 'light')
    await checkThemeControls(page)
    await checkControlContrast(page)
    assert.deepEqual(errors, [])
    console.log('PASS: system and saved themes before React, browser theme color, responsive theme controls, brand layout, text and control contrast, cleanup selection')
  } finally {
    await context.close()
  }
}
