import assert from 'node:assert/strict'

export async function checkPerformance(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL, viewport: { width: 1440, height: 1000 }, reducedMotion: 'reduce' })
  try {
    await context.request.post('/api/v1/session', { data: { token: adminToken } })
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    const scripts = new Set()
    page.on('request', request => { if (request.resourceType() === 'script') scripts.add(new URL(request.url()).pathname) })
    await page.route('**/api/v1/sites/*/icon*', route => route.fulfill({ status: 204 }))
    await page.goto('/#/sites')
    const add = page.getByRole('button', { name: '添加站点', exact: true })
    await add.waitFor()
    assert.ok(![...scripts].some(path => /\/(editors|settings|history|proxies|accounts|site-detail|resource-menu)-/.test(path)))
    const initial = await page.evaluate(paths => performance.getEntriesByType('resource')
      .filter(entry => paths.includes(new URL(entry.name).pathname))
      .map(entry => ({ encoded: entry.encodedBodySize, decoded: entry.decodedBodySize })), [...scripts])
    assert.equal(initial.length, scripts.size)
    const encoded = initial.reduce((sum, entry) => sum + entry.encoded, 0)
    const decoded = initial.reduce((sum, entry) => sum + entry.decoded, 0)
    assert.ok(encoded > 0 && encoded < decoded)

    // A pending import must be cancellable without reopening the dialog later.
    let releaseEditor
    const editorGate = new Promise(resolve => { releaseEditor = resolve })
    await page.route('**/assets/editors-*.js', async route => { await editorGate; await route.continue() })
    await add.click()
    await page.getByRole('dialog').getByRole('heading', { name: '正在加载…', exact: true }).waitFor()
    await page.keyboard.press('Escape')
    await page.getByRole('dialog').waitFor({ state: 'detached' })
    await add.and(page.locator(':focus')).waitFor()
    const loaded = page.waitForResponse(response => /\/editors-.*\.js$/.test(response.url()))
    releaseEditor()
    await loaded
    assert.equal(await page.getByRole('dialog').count(), 0)
    await add.click()
    await page.getByRole('dialog').getByLabel('站点名称', { exact: true }).waitFor()
    await page.keyboard.press('Escape')
    await page.getByRole('dialog').waitFor({ state: 'detached' })
    await add.and(page.locator(':focus')).waitFor()

    // Catch even a short committed fallback on a warm mount or after preloading.
    await page.evaluate(() => {
      window.loadingFlashes = []
      const observer = new MutationObserver(() => {
        for (const node of document.querySelectorAll('[role="status"], [role="dialog"] h2')) {
          if (['正在加载…', '正在加载页面…', '正在加载内容…'].includes(node.textContent)) window.loadingFlashes.push(node.textContent)
        }
      })
      observer.observe(document.body, { subtree: true, childList: true })
    })
    await add.click()
    await page.getByRole('dialog').getByLabel('站点名称', { exact: true }).waitFor()
    await page.keyboard.press('Escape')
    await page.getByRole('dialog').waitFor({ state: 'detached' })

    const historyLink = page.locator('.side-nav').getByRole('link', { name: '执行记录', exact: true })
    const dataRequests = []
    page.on('request', request => { if (new URL(request.url()).pathname === '/api/v1/runs') dataRequests.push(request) })
    const historyChunk = page.waitForResponse(response => /\/assets\/history-[^/]+\.js$/.test(new URL(response.url()).pathname) && !response.url().includes('history-cleanup'))
    await historyLink.hover()
    await (await historyChunk).finished()
    await page.waitForLoadState('networkidle')
    assert.equal(dataRequests.length, 0)
    await historyLink.click()
    await page.getByRole('heading', { name: '执行记录', exact: true }).waitFor()
    await page.locator('.side-nav').getByRole('link', { name: '站点与账号', exact: true }).click()
    await add.waitFor()
    assert.deepEqual(await page.evaluate(() => window.loadingFlashes), [])

    // Failed chunks leave navigation available and expose recovery controls.
    await page.route('**/assets/accounts-*.js', route => route.abort())
    await page.locator('.side-nav').getByRole('link', { name: '账号总览', exact: true }).click()
    await page.getByRole('alert').filter({ hasText: '内容加载失败' }).waitFor()
    await page.unroute('**/assets/accounts-*.js')
    await page.getByRole('button', { name: '重新加载', exact: true }).click()
    await page.getByRole('heading', { name: '账号总览', exact: true }).waitFor()
    console.log(`PASS: deferred assets, warm navigation/dialogs, code-only preload, cancellation, focus and chunk retry. Initial sites JS: ${encoded} bytes gzip / ${decoded} bytes decoded.`)
    await page.close()

    const pollPage = await context.newPage()
    pollPage.setDefaultTimeout(10000)
    const errors = []
    pollPage.on('pageerror', error => errors.push(String(error)))
    await pollPage.addInitScript(() => {
      window.testHidden = false
      Object.defineProperty(document, 'hidden', { get: () => window.testHidden })
    })
    await pollPage.clock.install()
    const counts = new Map()
    const historyQueries = []
    const count = path => counts.get(path) ?? 0
    const emptyOverview = { as_of: 1, sites: [], proxies: [], balances: {}, activity: [] }
    const cleanupSettings = { enabled: false, retention_days: 30, revision: 1, next_run_at: null, active_job: null, last_job: null }
    const delivery = { id: 'delivery-test', channel_id: 'channel-test', channel_name: '轮询测试', kind: 'channel.test', batch_id: null, run_id: null, state: 'sending', attempts: 1, next_attempt_at: 0, http_status: null, error_code: '', created_at: 1, sent_at: null, can_retry: false }
    let releaseChannels, channelGate
    await pollPage.route('**/api/v1/**', async route => {
      const url = new URL(route.request().url())
      const path = url.pathname.slice('/api/v1'.length)
      counts.set(path, count(path) + 1)
      let json
      if (path === '/session' || path === '/session/activity') json = { authenticated: true, protected: true }
      else if (path === '/overview') json = emptyOverview
      else if (path === '/system/update') json = { current_version: 'v0.3.6', raw_version: '0.3.6', started_at: 1, repository_url: 'https://github.com/suprelory/SignPlex/releases', auto_check: false, comparison: 'up_to_date', has_update: false, last_checked_at: 1, last_attempt_at: 1, next_check_at: 0, release: null }
      else if (path === '/settings') json = { user_agent: 'Polling-Test/1.0' }
      else if (path === '/settings/history-cleanup') json = cleanupSettings
      else if (path === '/verification-platforms') json = []
      else if (path === '/notification-channels') {
        if (channelGate) await channelGate
        json = []
      } else if (path === '/notification-deliveries') { historyQueries.push(url.searchParams); json = { items: [{ ...delivery }], total: 1, has_more: false } }
      else if (path === '/notification-deliveries/delivery-test') json = delivery
      else if (path === '/runs') json = { items: [], total: 0, has_more: false }
      else throw new Error('Unexpected request: ' + path)
      await route.fulfill({ json })
    })
    async function navigate(path) {
      await pollPage.evaluate(path => { location.hash = path }, path)
    }
    async function visibility(hidden) {
      await pollPage.evaluate(hidden => { window.testHidden = hidden; document.dispatchEvent(new Event('visibilitychange')) }, hidden)
    }
    async function advance(milliseconds) {
      await pollPage.clock.runFor(milliseconds)
      // Let routed responses and React effects settle before observing counts.
      await pollPage.waitForTimeout(50)
    }
    await pollPage.goto('/#/settings')
    await pollPage.getByLabel('User-Agent', { exact: true }).and(pollPage.locator(':enabled')).waitFor()
    assert.equal(count('/settings/history-cleanup'), 0)
    assert.equal(count('/verification-platforms'), 0)
    assert.equal(count('/notification-channels'), 0)
    await pollPage.getByRole('tab', { name: '记录清理', exact: true }).click()
    await pollPage.getByRole('switch', { name: '启用自动清理' }).and(pollPage.locator(':enabled')).waitFor()
    await pollPage.clock.pauseAt(await pollPage.evaluate(() => Date.now()))
    assert.equal(count('/settings/history-cleanup'), 1)
    assert.equal(count('/notification-deliveries'), 0)
    await advance(20000)
    assert.equal(count('/notification-channels'), 0)
    assert.equal(count('/settings/history-cleanup'), 1)
    await pollPage.clock.resume()
    await pollPage.getByRole('tab', { name: '消息通知', exact: true }).click()
    await pollPage.getByText('还没有通知渠道', { exact: true }).waitFor()
    await pollPage.clock.pauseAt(await pollPage.evaluate(() => Date.now()))
    assert.equal(count('/notification-channels'), 1)

    await pollPage.getByRole('button', { name: '投递历史', exact: true }).click()
    await pollPage.locator('.notification-history').getByText('轮询测试', { exact: true }).waitFor()
    assert.equal(count('/notification-deliveries'), 1)
    await advance(5100)
    assert.equal(count('/notification-deliveries'), 2)
    const channelsBeforeFilter = count('/notification-channels')
    const batchFilter = pollPage.getByLabel('批次编号', { exact: true })
    await batchFilter.fill('1')
    await batchFilter.fill('12')
    await batchFilter.fill('123')
    await advance(299)
    assert.equal(count('/notification-deliveries'), 2)
    await advance(51)
    assert.equal(count('/notification-deliveries'), 3)
    assert.equal(historyQueries.at(-1).get('batch_id'), '123')
    assert.equal(count('/notification-channels'), channelsBeforeFilter)
    await pollPage.locator('.notification-history').getByRole('button', { name: '详情', exact: true }).click()
    await pollPage.getByRole('dialog').getByText('轮询测试', { exact: true }).waitFor()
    delivery.state = 'sent'
    delivery.sent_at = 2
    await advance(5100)
    await pollPage.getByRole('dialog').getByText('轮询测试', { exact: true }).waitFor()
    const finalCount = count('/notification-deliveries/delivery-test')
    assert.equal(finalCount, 2)
    await advance(12000)
    assert.equal(count('/notification-deliveries/delivery-test'), finalCount)
    await pollPage.keyboard.press('Escape')
    await pollPage.getByRole('dialog').waitFor({ state: 'detached' })
    await pollPage.getByRole('button', { name: '返回渠道', exact: true }).click()
    const collapsed = count('/notification-deliveries')
    await advance(35000)
    assert.equal(count('/notification-deliveries'), collapsed)

    await visibility(true)
    const hiddenCounts = [...counts.entries()]
    await advance(180000)
    assert.deepEqual([...counts.entries()], hiddenCounts)
    await visibility(false)
    await pollPage.waitForTimeout(100)
    assert.equal(count('/overview'), new Map(hiddenCounts).get('/overview') + 1)
    assert.equal(count('/notification-channels'), new Map(hiddenCounts).get('/notification-channels') + 1)
    assert.equal(count('/settings/history-cleanup'), new Map(hiddenCounts).get('/settings/history-cleanup'))
    assert.equal(count('/settings'), new Map(hiddenCounts).get('/settings'))
    await context.setOffline(true)
    await pollPage.waitForFunction(() => navigator.onLine === false)
    const offlineCounts = [...counts.entries()]
    await advance(65000)
    assert.deepEqual([...counts.entries()], offlineCounts)
    await context.setOffline(false)
    await pollPage.waitForFunction(() => navigator.onLine)
    await pollPage.waitForTimeout(100)
    assert.equal(count('/overview'), new Map(offlineCounts).get('/overview') + 1)

    // Repeated wake events cannot start a second request while one is pending.
    channelGate = new Promise(resolve => { releaseChannels = resolve })
    const beforeSlow = count('/notification-channels')
    const slowRequest = pollPage.waitForRequest(request => request.url().endsWith('/notification-channels'))
    await visibility(true)
    await visibility(false)
    await slowRequest
    await advance(65000)
    assert.equal(count('/notification-channels'), beforeSlow + 1)
    releaseChannels()
    channelGate = undefined
    await pollPage.waitForTimeout(100)

    const historyLoaded = pollPage.waitForResponse(response => /\/history-.*\.js$/.test(new URL(response.url()).pathname) && !response.url().includes('history-cleanup'))
    await navigate('/runs')
    await historyLoaded
    await pollPage.waitForTimeout(50)
    await advance(1000)
    await pollPage.getByRole('heading', { name: '执行记录', exact: true }).waitFor()
    await pollPage.getByText('还没有执行记录', { exact: true }).waitFor()
    const leftSettings = count('/notification-channels')
    const idle = count('/settings/history-cleanup')
    await advance(20000)
    assert.equal(count('/notification-channels'), leftSettings)
    assert.equal(count('/settings/history-cleanup'), idle)
    cleanupSettings.active_job = { id: 'cleanup-test', trigger: 'manual', state: 'running', scope: {}, cutoffs: [], matched: 10, eligible: 10, deleted: 0, skipped: 0, skip_reasons: {}, created_at: 1, started_at: 1, finished_at: null, error_code: '' }
    await pollPage.getByRole('button', { name: '刷新数据', exact: true }).click()
    await pollPage.locator('.cleanup-details').filter({ hasText: '正在清理' }).waitFor()
    const active = count('/settings/history-cleanup')
    await advance(2100)
    assert.equal(count('/settings/history-cleanup'), active + 1)
    cleanupSettings.last_job = { ...cleanupSettings.active_job, state: 'succeeded', deleted: 10, finished_at: 2 }
    cleanupSettings.active_job = null
    await advance(2100)
    await pollPage.locator('.cleanup-details').filter({ hasText: '清理完成' }).waitFor()
    const completed = count('/settings/history-cleanup')
    await advance(10000)
    assert.equal(count('/settings/history-cleanup'), completed)
    assert.deepEqual(errors, [])
    console.log('PASS: lazy settings categories, hidden category/page and offline polling, slow-request deduplication, demand-loaded delivery history, terminal detail stop and adaptive cleanup cadence')
  } finally {
    await context.close()
  }
}
