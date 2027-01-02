import assert from 'node:assert/strict'

export async function checkChunkLoading(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL, reducedMotion: 'reduce' })
  try {
    await context.request.post('/api/v1/session', { data: { token: adminToken } })
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    await page.goto('/mark.svg')
    await page.evaluate(() => sessionStorage.setItem('signplex:chunk-reload', '1'))
    const sessionGate = Promise.withResolvers()
    await page.route('**/api/v1/session', async route => { await sessionGate.promise; await route.continue() })
    await page.route('**/api/v1/sites/*/icon*', route => route.fulfill({ status: 204 }))
    const accountsChunk = page.waitForRequest('**/assets/accounts-*.js')
    await page.goto('/accounts', { waitUntil: 'domcontentloaded' })
    await accountsChunk
    sessionGate.resolve()
    await page.getByRole('heading', { name: '账号总览' }).waitFor()

    const slow = Promise.withResolvers()
    await page.route('**/assets/sites-*.js', async route => { await slow.promise; await route.continue() })
    await page.clock.install()
    await page.clock.pauseAt(await page.evaluate(() => Date.now()))
    // Click without hover or focus so the route isn't preloaded before the test.
    const navigate = path => page.locator(`.side-nav a[href="${path}"]`).evaluate(link => link.click())
    await navigate('/sites')
    await page.getByText('正在加载页面…', { exact: true }).waitFor()
    assert.equal(await page.locator('.skeleton i').first().evaluate(e => getComputedStyle(e).animationName), 'none')
    await page.clock.runFor(199)
    assert.equal(await page.locator('.page-progress').count(), 0)
    await page.clock.runFor(2)
    await page.locator('.page-progress').waitFor()
    slow.resolve()
    await page.clock.resume()
    await page.getByRole('button', { name: '添加站点' }).waitFor()
    assert.equal(await page.locator('.page-progress').count(), 0)

    // Serve a new entry URL only after the running page loses an old chunk.
    const index = await (await context.request.get('/')).text()
    const entry = await page.locator('script[type="module"][src]').getAttribute('src')
    let latest = '/assets/updated-entry-2.js', staleIndex
    let probes = 0, reloads = 0
    await page.route(url => ['/', '/runs', '/accounts', '/settings'].includes(url.pathname), async route => {
      const navigation = route.request().isNavigationRequest()
      if (navigation) reloads++
      else probes++
      await route.fulfill({ contentType: 'text/html', body: index.replace(entry, (navigation && staleIndex) || latest) })
    })
    await page.route('**/assets/updated-entry-*.js', route => route.continue({ url: new URL(entry, baseURL).href }))
    await page.route('**/assets/history-*.js', route => reloads ? route.continue() : route.abort())
    await navigate('/runs')
    await page.getByRole('heading', { name: '执行记录', exact: true }).waitFor()
    await page.locator('.history-panel').waitFor()
    assert.equal(probes, 1)
    assert.equal(reloads, 1)
    const entryScript = page.locator('script[type="module"][src]')
    assert.equal(await entryScript.getAttribute('src'), latest)
    const guard = () => page.evaluate(() => sessionStorage.getItem('signplex:chunk-reload'))
    assert.equal(await guard(), null)
    await page.route('**/assets/accounts-*.js', route => reloads < 2 ? route.abort() : route.continue())
    await navigate('/accounts')
    const retry = page.getByRole('button', { name: '重新加载', exact: true })
    await retry.waitFor()
    await page.waitForLoadState('networkidle')
    assert.equal(reloads, 1)

    latest = '/assets/updated-entry-3.js'
    await retry.click()
    await page.locator('.accounts-panel').waitFor()
    assert.equal(reloads, 2)
    assert.equal(await entryScript.getAttribute('src'), latest)
    assert.equal(await guard(), null)

    // A stale navigation response must keep the guard even if the probe sees the new index.
    staleIndex = latest
    latest = '/assets/updated-entry-4.js'
    await page.route('**/assets/settings-*.js', route => route.abort())
    const navigation = page.waitForEvent('domcontentloaded')
    await navigate('/settings')
    await navigation
    await retry.waitFor()
    await page.waitForLoadState('networkidle')
    assert.equal(await entryScript.getAttribute('src'), staleIndex)
    assert.equal(await guard(), new URL(latest, baseURL).href)
    assert.equal(reloads, 3)
    console.log('PASS: initial route preload, delayed progress, reduced motion and one reload per deployment including stale index recovery')
  } finally { await context.close() }
}
