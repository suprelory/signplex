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
    await page.route('**/api/v1/session/activity', route => route.fulfill({
      status: 200, contentType: 'application/json', body: '{"authenticated":tru',
    }), { times: 1 })
    await active(() => name.fill('续期响应异常时保留草稿'))
    assert.equal(await name.inputValue(), '续期响应异常时保留草稿')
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
  await checkLoginDuringLoad(browser, baseURL, adminToken)
  await checkLoginOnResume(browser, baseURL, adminToken)
  await checkWorkspaceSwitch(browser, baseURL, adminToken)
}

async function checkLoginDuringLoad(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL })
  let releaseInitial, initialFetched
  const responseGate = new Promise(resolve => { releaseInitial = resolve })
  const initialReady = new Promise(resolve => { initialFetched = resolve })
  let checks = 0, activities = 0
  context.on('request', request => { if (request.url().endsWith('/session/activity')) activities++ })
  try {
    const slow = await context.newPage()
    slow.setDefaultTimeout(10000)
    await slow.addInitScript(() => {
      window.sessionChanges = 0
      window.sessionChannel = new BroadcastChannel('signplex:session')
      window.sessionChannel.onmessage = () => window.sessionChanges++
    })
    await slow.route('**/api/v1/session', async route => {
      checks++
      const response = await route.fetch()
      if (checks === 1) {
        assert.equal((await response.json()).authenticated, false)
        initialFetched()
        await responseGate
      }
      await route.fulfill({ response })
    })
    await slow.goto('/#/sites')
    await initialReady
    const other = await context.newPage()
    other.setDefaultTimeout(10000)
    await other.goto('/#/sites')
    await other.getByLabel('管理令牌', { exact: true }).fill(adminToken)
    await other.getByRole('button', { name: '登录工作区', exact: true }).click()
    await other.getByRole('button', { name: '添加站点', exact: true }).waitFor()
    await slow.waitForFunction(() => window.sessionChanges > 0)
    releaseInitial()
    await slow.getByRole('button', { name: '添加站点', exact: true }).waitFor()
    assert.equal(checks, 2, 'the login notification must recheck after the stale initial response')
    assert.equal(activities, 0, 'shared login recovery must not renew the session')
    console.log('Session synchronization check passed: login received during initial loading.')
  } finally {
    releaseInitial()
    await context.close()
  }
}

async function checkLoginOnResume(browser, baseURL, adminToken) {
  for (const scenario of [
    { broadcast: false, event: 'visibilitychange' },
    { broadcast: false, event: 'online' },
    { broadcast: true, event: 'online' },
    { broadcast: true, event: 'visibilitychange', overlap: true },
  ]) {
    const context = await browser.newContext({ baseURL })
    let checks = 0, activities = 0
    const gate = Promise.withResolvers()
    context.on('request', request => { if (request.url().endsWith('/session/activity')) activities++ })
    try {
      if (!scenario.broadcast) await context.addInitScript(() => { window.BroadcastChannel = undefined })
      const waiting = await context.newPage()
      waiting.setDefaultTimeout(10000)
      await waiting.route('**/api/v1/session', async route => {
        checks++
        if (scenario.broadcast && checks === 2) {
          if (scenario.overlap) await gate.promise
          return route.fulfill({ status: 503, json: { error: 'temporarily unavailable' } })
        }
        await route.continue()
      })
      await waiting.goto('/#/sites')
      await waiting.getByRole('heading', { name: '登录管理面板', exact: true }).waitFor()
      await waiting.getByLabel('管理令牌', { exact: true }).fill('unsent-login-draft')
      await waiting.evaluate(() => Object.defineProperty(document, 'hidden', { configurable: true, value: true }))
      const notificationCheck = scenario.broadcast
        ? scenario.overlap
          ? waiting.waitForRequest(request => request.url().endsWith('/api/v1/session'))
          : waiting.waitForResponse(response => response.url().endsWith('/api/v1/session') && response.status() === 503)
        : Promise.resolve()
      const other = await context.newPage()
      other.setDefaultTimeout(10000)
      await other.goto('/#/sites')
      await other.getByLabel('管理令牌', { exact: true }).fill(adminToken)
      await other.getByRole('button', { name: '登录工作区', exact: true }).click()
      await other.getByRole('button', { name: '添加站点', exact: true }).waitFor()
      await notificationCheck
      // For an overlapping check the request event may precede the route
      // handler. Verify its count after the resumed page has loaded.
      if (!scenario.overlap) {
        await waiting.waitForTimeout(100)
        assert.equal(checks, scenario.broadcast ? 2 : 1)
      }
      assert.equal(await waiting.getByLabel('管理令牌', { exact: true }).inputValue(), 'unsent-login-draft')
      await waiting.evaluate(event => {
        delete document.hidden
        if (event === 'visibilitychange') document.dispatchEvent(new Event(event))
        else window.dispatchEvent(new Event(event))
      }, scenario.event)
      gate.resolve()
      await waiting.getByRole('button', { name: '添加站点', exact: true }).waitFor()
      assert.equal(checks, scenario.broadcast ? 3 : 2, 'the login page must recheck the shared cookie on resume')
      assert.equal(activities, 0, 'resume checks must not renew the session')
    } finally {
      gate.resolve()
      await context.close()
    }
  }
  console.log('Session recovery checks passed for missing broadcasts and resumes during or after failed checks.')
}

async function checkWorkspaceSwitch(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL })
  const gate = Promise.withResolvers()
  try {
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    await context.request.post('/api/v1/session', { data: { token: adminToken } })
    let checks = 0, snapshots = 0
    await page.route('**/api/v1/session', async route => {
      const response = await route.fetch()
      if (++checks === 1) return route.fulfill({ response })
      const state = await response.json()
      // Simulate a different shared login after the resume poll has completed.
      await gate.promise
      await route.fulfill({ response, json: { ...state, absolute_expires_at: state.absolute_expires_at + 60 } })
    })
    await page.route('**/api/v1/overview', async route => {
      snapshots++
      await route.continue()
    })
    await page.goto('/#/sites')
    const add = page.getByRole('button', { name: '添加站点', exact: true })
    await add.click()
    const dialog = page.getByRole('dialog')
    await dialog.waitFor()
    const poll = page.waitForResponse(response => response.url().endsWith('/api/v1/overview'))
    await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
    await (await poll).finished()
    const fresh = page.waitForResponse(response => response.url().endsWith('/api/v1/overview'))
    gate.resolve()
    await fresh
    await dialog.waitFor({ state: 'detached' })
    await add.waitFor()
    assert.equal(snapshots, 3, 'expected an immediate new overview after the session changed')
    console.log('Shared login switch cleared the old draft and loaded a new workspace immediately.')
  } finally {
    gate.resolve()
    await context.close()
  }
}
