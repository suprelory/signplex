import assert from 'node:assert/strict'

export async function checkChunkLoading(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL, reducedMotion: 'reduce' })
  try {
    await context.request.post('/api/v1/session', { data: { token: adminToken } })
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    const sessionGate = Promise.withResolvers()
    await page.route('**/api/v1/session', async route => { await sessionGate.promise; await route.continue() })
    await page.route('**/api/v1/sites/*/icon*', route => route.fulfill({ status: 204 }))
    const accountsChunk = page.waitForRequest('**/assets/accounts-*.js')
    await page.goto('/#/accounts', { waitUntil: 'domcontentloaded' })
    await accountsChunk
    sessionGate.resolve()
    await page.getByRole('heading', { name: '账号总览' }).waitFor()

    const slow = Promise.withResolvers()
    await page.route('**/assets/sites-*.js', async route => { await slow.promise; await route.continue() })
    await page.clock.install()
    await page.clock.pauseAt(await page.evaluate(() => Date.now()))
    await page.evaluate(() => { location.hash = '/sites' })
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
    const replacement = '/assets/updated-entry.js'
    let probes = 0, reloads = 0
    await page.route(url => url.pathname === '/', async route => {
      if (route.request().isNavigationRequest()) reloads++
      else probes++
      await route.fulfill({ contentType: 'text/html', body: index.replace(entry, replacement) })
    })
    await page.route('**' + replacement, route => route.continue({ url: new URL(entry, baseURL).href }))
    await page.route('**/assets/history-*.js', route => reloads ? route.continue() : route.abort())
    await page.evaluate(() => { location.hash = '/runs' })
    await page.getByRole('heading', { name: '签到记录', exact: true }).waitFor()
    assert.equal(probes, 1)
    assert.equal(reloads, 1)
    assert.equal(await page.locator('script[type="module"][src]').getAttribute('src'), replacement)
    await page.route('**/assets/accounts-*.js', route => route.abort())
    await page.evaluate(() => { location.hash = '/accounts' })
    await page.getByRole('button', { name: '重新加载', exact: true }).waitFor()
    await page.waitForLoadState('networkidle')
    assert.equal(reloads, 1)
    console.log('PASS: initial route download during session lookup, delayed progress, reduced-motion skeleton and one-time deployment reload')
  } finally { await context.close() }
}
