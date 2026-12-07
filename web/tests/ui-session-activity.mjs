import assert from 'node:assert/strict'

export async function checkSessionActivity(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL, viewport: { width: 1440, height: 1000 } })
  let activities = 0
  const errors = []
  // Keep real cookies, authentication, and routes. The Go tests cover server
  // deadlines; removing the client wait lets real input exercise the collector.
  await context.route('**/api/v1/session', async route => {
    if (route.request().method() === 'DELETE') return route.continue()
    const response = await route.fetch()
    await route.fulfill({ response, json: { ...await response.json(), renew_after_seconds: 0 } })
  })
  await context.route('**/api/v1/session/activity', async route => {
    activities++
    const response = await route.fetch()
    assert.equal(response.status(), 200)
    assert.equal(response.headers()['set-cookie'], undefined)
    await route.fulfill({ response, json: { ...await response.json(), renew_after_seconds: 0 } })
  })
  try {
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    page.on('pageerror', error => errors.push(String(error)))
    await page.clock.install()
    await page.goto('/#/sites')
    await page.getByLabel('管理令牌', { exact: true }).fill(adminToken)
    await page.getByRole('button', { name: '登录工作区', exact: true }).click()
    await page.getByRole('button', { name: '添加站点', exact: true }).waitFor()
    assert.equal(activities, 0, 'login and initial requests must not count as activity')

    await page.evaluate(() => {
      const target = document.querySelector('main')
      for (const type of ['click', 'input', 'change', 'keydown', 'wheel', 'touchmove']) {
        target.dispatchEvent(new Event(type, { bubbles: true }))
      }
      window.dispatchEvent(new Event('focus'))
      window.scrollTo(0, 100)
      document.dispatchEvent(new Event('visibilitychange'))
    })
    await page.mouse.move(400, 250)
    await page.clock.fastForward(120000)
    await page.waitForTimeout(100)
    assert.equal(activities, 0, 'polls, programmatic events, focus and hover must not renew')

    async function active(work) {
      await page.clock.fastForward(61000)
      const response = page.waitForResponse(response => response.url().endsWith('/api/v1/session/activity'))
      await work()
      assert.equal((await response).status(), 200)
      // Let the response update the client's renewal allowance before next input.
      await page.waitForTimeout(100)
    }
    await active(() => page.getByRole('button', { name: '添加站点', exact: true }).click())
    const dialog = page.getByRole('dialog')
    const name = dialog.getByLabel('站点名称', { exact: true })
    await active(() => name.fill('续期保留草稿'))
    assert.equal(await name.inputValue(), '续期保留草稿')
    assert.ok(await dialog.isVisible(), 'renewal reset the dialog')
    await active(() => page.keyboard.press('Tab'))
    await dialog.getByRole('heading').hover()
    await active(() => page.mouse.wheel(0, 100))

    const beforeHidden = activities
    await page.evaluate(() => Object.defineProperty(document, 'hidden', { configurable: true, value: true }))
    await page.clock.fastForward(61000)
    await name.fill('隐藏页面草稿')
    await page.waitForTimeout(100)
    assert.equal(activities, beforeHidden, 'hidden page input must not renew')
    await page.evaluate(() => {
      delete document.hidden
      Object.defineProperty(document, 'hasFocus', { configurable: true, value: () => false })
    })
    await page.clock.fastForward(61000)
    await name.fill('后台页面草稿')
    await page.waitForTimeout(100)
    assert.equal(activities, beforeHidden, 'unfocused page input must not renew')
    await page.evaluate(() => { delete document.hasFocus })

    // The second tab restores the shared cookie without resetting the first
    // tab's draft. Its logout notification must then clear both workspaces.
    const other = await context.newPage()
    other.on('pageerror', error => errors.push(String(error)))
    await other.goto('/#/sites')
    await other.getByRole('button', { name: '添加站点', exact: true }).waitFor()
    const beforeLogout = activities
    await other.locator('.sidebar').getByRole('button', { name: '退出登录', exact: true }).click()
    await other.getByRole('heading', { name: '登录管理面板', exact: true }).waitFor()
    await page.getByRole('heading', { name: '登录管理面板', exact: true }).waitFor()
    assert.equal(activities, beforeLogout, 'logout must not send an activity request')
    assert.equal(await dialog.count(), 0)
    assert.equal((await (await context.request.get('/api/v1/session')).json()).authenticated, false)
    assert.deepEqual(errors, [])
    console.log('Session activity checks passed: real input, polling exclusion, draft preservation, background exclusion and shared logout.')
  } finally {
    await context.close()
  }
}
