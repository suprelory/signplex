import assert from 'node:assert/strict'
import fixtures from '../../internal/verification/verificationtest/fixtures.json' with { type: 'json' }

async function checkTableWrapping(table) {
  const result = await table.evaluate(el => {
    const cell = el.tBodies[0].rows[0].cells[0]
    return {
      cell: getComputedStyle(cell).overflowWrap,
      name: getComputedStyle(cell.querySelector('strong')).overflowWrap,
      fits: cell.scrollWidth <= cell.clientWidth + 1 && el.parentElement.scrollWidth <= el.parentElement.clientWidth + 1,
    }
  })
  assert.deepEqual(result, { cell: 'break-word', name: 'break-word', fits: true })
}

export async function checkSettings(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL, viewport: { width: 1440, height: 1000 }, reducedMotion: 'reduce' })
  try {
    await context.request.post('/api/v1/session', { data: { token: adminToken } })
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    const errors = []
    page.on('pageerror', error => errors.push(String(error)))
    page.on('console', event => { if (event.type() === 'warning') errors.push(event.text()) })
    let platform = { ...fixtures[1], revision: 1, enabled: false, has_api_key: false, balance: null }
    const solver = {
      ...fixtures[2], revision: 1, enabled: true, has_api_key: true,
      config: { ...fixtures[2].config, test: { mode: 'custom', request: { method: 'GET', path: '/health', auth: 'none' } } },
      tested_at: 1795914000, last_result: 'site_failure_limit', last_http: 429,
      observed_at: 1795914600, balance: '27.25', balance_result: 'ok',
    }
    let selfHosted = { ...fixtures[0], revision: 1, enabled: false, has_api_key: false, balance: null }
    let platformWrite, selfHostedWrite, selfHostedTests = 0, channelWrite
    const longLabel = 'notificationservice'.repeat(3)
    let channel = { id: 'settings-test', kind: 'webhook', name: '界面回归通知 ' + longLabel, enabled: true, revision: 1, proxy_id: '', site_scope: 'all', site_ids: [], triggers: ['manual', 'scheduled'], events: ['batch.summary', 'run.alert'], target_summary: 'https://' + longLabel + '.example/signplex', has_url: true, has_secret: false, has_bearer: false, last_success_at: null, last_error_code: '' }
    await page.route('**/api/v1/overview', async route => {
      const overview = await (await route.fetch()).json()
      const proxy = { proxy_id: 'settings-proxy', name: longLabel, address: 'https://' + longLabel + '.example:1080', revision: 1,
        authenticated: false, notification_channels: 0, location: { refresh_at: overview.as_of + 3600, attempted_at: overview.as_of } }
      await route.fulfill({ json: { ...overview, proxies: [proxy] } })
    })
    await page.route('**/api/v1/verification-platforms**', async route => {
      const { pathname } = new URL(route.request().url())
      if (pathname.includes('/cloudflare-solver')) {
        if (route.request().method() === 'PATCH') {
          selfHostedWrite = route.request().postDataJSON()
          selfHosted = { ...selfHosted, enabled: selfHostedWrite.enabled ?? selfHosted.enabled,
            base_url: selfHostedWrite.base_url?.replace(/\/+$/, '') ?? selfHosted.base_url, has_api_key: !!selfHostedWrite.api_key || selfHosted.has_api_key }
        } else if (pathname.endsWith('/test')) {
          selfHostedTests++
          selfHosted = { ...selfHosted, last_result: 'endpoint_not_found', last_http: 404, tested_at: 1795914000 }
        }
        return route.fulfill({ json: selfHosted })
      }
      if (route.request().method() === 'PATCH') {
        platformWrite = route.request().postDataJSON()
        platform = { ...platform, enabled: platformWrite.enabled ?? platform.enabled, has_api_key: !!platformWrite.api_key || platform.has_api_key }
      } else if (route.request().url().endsWith('/balance/refresh')) {
        platform = platform.balance === null
          ? { ...platform, balance: '0', observed_at: 1795914000, tested_at: 1795914000, last_result: 'ok', last_http: 200 }
          : { ...platform, tested_at: 1795914600, last_result: 'rpm_limit', last_http: 429 }
      }
      await route.fulfill({ json: pathname.endsWith('/verification-platforms') ? [selfHosted, platform, solver] : platform })
    })
    await page.route('**/api/v1/notification-channels**', async route => {
      if (route.request().method() === 'PATCH') {
        channelWrite = route.request().postDataJSON()
        channel = { ...channel, ...channelWrite, revision: channel.revision + 1 }
      }
      await route.fulfill({ json: new URL(route.request().url()).pathname.endsWith('/notification-channels') ? [channel] : channel })
    })
    const active = { id: 'active-delivery', channel_name: '发送中的通知', kind: 'batch.summary', state: 'sending', attempts: 1, created_at: 1795914000, can_retry: false }
    const sent = { ...active, id: 'settings-delivery', channel_name: channel.name, state: 'sent', http_status: 200 }
    const failed = { ...active, id: 'batch-failed', channel_name: '失败通知', state: 'failed' }
    const canceled = { ...active, id: 'batch-canceled', channel_name: '已取消通知', state: 'canceled' }
    const queued = Array.from({ length: 7 }, (_, index) => ({
      ...active, id: 'queued-' + index, channel_name: '队列通知 ' + index,
      state: index % 2 ? 'pending' : 'retry_wait', next_attempt_at: 1795914300,
    }))
    const later = { ...sent, id: 'next-page', channel_name: '第二页通知' }
    let deliveries = [sent, failed, canceled, active, ...queued, later]
    let deliveryDeleted = false
    let batchConflict = false
    const batchRequests = []
    await page.route('**/api/v1/notification-deliveries/settings-delivery', route => {
      assert.equal(route.request().method(), 'DELETE')
      deliveryDeleted = true
      deliveries = deliveries.filter(delivery => delivery.id !== sent.id)
      return route.fulfill({ status: 204 })
    })
    await page.route('**/api/v1/notification-deliveries/batch-delete', route => {
      batchRequests.push({ method: route.request().method(), body: route.request().postDataJSON() })
      const { ids } = batchRequests.at(-1).body
      if (batchConflict) {
        deliveries = deliveries.map(delivery => ids.includes(delivery.id) ? { ...delivery, state: 'pending' } : delivery)
        return route.fulfill({ status: 409, json: { error: '记录仍在投递中' } })
      }
      deliveries = deliveries.filter(delivery => !ids.includes(delivery.id))
      return route.fulfill({ status: 204 })
    })
    await page.route('**/api/v1/notification-deliveries?*', route => {
      const params = new URL(route.request().url()).searchParams
      const offset = Number(params.get('offset'))
      const limit = Number(params.get('limit'))
      const state = params.get('state')
      const matching = deliveries.filter(delivery => !state || delivery.state === state)
      return route.fulfill({ json: {
        items: matching.slice(offset, offset + limit), total: matching.length, has_more: offset + limit < matching.length,
      } })
    })

    // Category navigation keeps drafts in memory and supports history/deep links.
    await page.goto('/settings')
    const proxyTable = page.locator('.proxy-table')
    await checkTableWrapping(proxyTable)
    const ua = page.getByLabel('User-Agent', { exact: true })
    await ua.and(page.locator(':enabled')).waitFor()
    await ua.fill('Settings-Draft/1.0')
    await page.getByRole('tab', { name: '记录清理', exact: true }).click()
    const days = page.getByLabel('清理多少天前的记录', { exact: true })
    await days.and(page.locator(':enabled')).waitFor()
    await days.fill('90')
    await page.getByRole('tab', { name: '验证平台', exact: true }).click()
    const platformForm = page.getByRole('article', { name: 'PigeonW', exact: true })
    const platformSwitch = platformForm.getByRole('switch', { name: '启用 PigeonW' })
    const platformEditor = page.getByRole('dialog', { name: '编辑平台' })
    assert.equal(await platformSwitch.isChecked(), false)
    const details = platformForm.getByRole('button', { name: '连接详情', exact: true })
    await details.click()
    assert.deepEqual(await platformForm.locator('.detail-list dt').allTextContents(), ['API 地址', 'API Key'])
    await details.click()
    await platformSwitch.click()
    await platformEditor.waitFor()
    assert.equal(platformWrite, undefined)
    assert.equal(await platformEditor.locator('[name="limits"], [name="expires_field"]').count(), 0)
    assert.equal(await platformEditor.locator('form').evaluate(form => form.checkValidity()), false)
    await platformEditor.getByLabel('API Key', { exact: true }).fill('fictional-settings-key')
    await platformEditor.getByRole('button', { name: '取消' }).click()
    await page.getByRole('tab', { name: '网络设置', exact: true }).click()
    assert.equal(await ua.inputValue(), 'Settings-Draft/1.0')
    assert.equal(await page.getByRole('tabpanel').count(), 1)
    await page.goBack()
    await platformForm.waitFor()
    assert.equal(page.url(), baseURL + '/settings/verification')
    assert.equal(await platformSwitch.isChecked(), false)
    await page.goForward()
    await ua.waitFor()
    assert.equal(page.url(), baseURL + '/settings/network')
    assert.equal(await ua.inputValue(), 'Settings-Draft/1.0')

    // Requests keep their existing save contracts; failed writes preserve input.
    await page.route('**/api/v1/settings', async route => {
      if (route.request().method() === 'PUT') await route.fulfill({ status: 503, json: { error: '测试保存失败' } })
      else await route.continue()
    })
    await page.getByRole('button', { name: '保存设置', exact: true }).click()
    await page.locator('[data-sonner-toast]').filter({ hasText: '测试保存失败' }).waitFor()
    assert.equal(await ua.inputValue(), 'Settings-Draft/1.0')
    await page.unroute('**/api/v1/settings')
    await page.getByRole('button', { name: '保存设置', exact: true }).click()
    await page.getByRole('button', { name: '保存设置', exact: true }).waitFor({ state: 'hidden' })
    assert.equal((await (await context.request.get('/api/v1/settings')).json()).user_agent, 'Settings-Draft/1.0')
    await page.getByRole('tab', { name: '记录清理', exact: true }).click()
    assert.equal(await days.inputValue(), '90')
    await page.getByText('每日清理签到记录和通知投递历史。', { exact: true }).waitFor()
    await page.getByRole('link', { name: '批量清理签到记录', exact: true }).waitFor()
    await page.getByRole('switch', { name: '启用自动清理' }).check()
    await page.getByRole('button', { name: '保存清理设置', exact: true }).click()
    await page.getByRole('button', { name: '保存清理设置', exact: true }).waitFor({ state: 'hidden' })
    const cleanup = await (await context.request.get('/api/v1/settings/history-cleanup')).json()
    assert.equal(cleanup.enabled, true)
    assert.equal(cleanup.retention_days, 90)
    await page.getByRole('button', { name: '清理规则与执行详情', exact: true }).click()
    await page.getByText('签到按站点业务日期计算，保留截止日当天。', { exact: false }).waitFor()
    await page.getByText('投递历史按结束时间计算，仅清理已发送、失败和已取消的记录。', { exact: false }).waitFor()
    await page.getByRole('tab', { name: '验证平台', exact: true }).click()
    await platformSwitch.click()
    await platformEditor.getByLabel('API Key', { exact: true }).fill('fictional-settings-key')
    await platformEditor.getByRole('button', { name: '保存平台', exact: true }).click()
    await platformEditor.waitFor({ state: 'hidden' })
    assert.equal(await platformSwitch.isChecked(), true)
    await platformForm.getByText('尚未测试', { exact: true }).waitFor()
    assert.equal(platformWrite.api_key, 'fictional-settings-key')
    assert.equal(platformWrite.config, undefined)
    assert.equal(platformWrite.base_url, undefined)
    assert.deepEqual(await page.locator('.platform-balance .platform-connection > span:first-child').allTextContents(), Array(3).fill('剩余配额'))
    const values = page.locator('.platform-balance > strong')
    assert.deepEqual(await values.allTextContents(), ['∞', '暂无读数', '27.25'])
    assert.ok(await values.evaluateAll(nodes => nodes.every(el => parseFloat(getComputedStyle(el).fontSize) >= 28)))
    const refresh = platformForm.getByRole('button', { name: '测试并查询配额', exact: true })
    const syncReads = []
    const trackReads = req => {
      if (req.method() === 'GET' && /\/(overview|verification-platforms)$/.test(req.url())) syncReads.push(req.url())
    }
    page.on('request', trackReads)
    await refresh.click()
    await platformForm.locator('.platform-balance').getByText('0', { exact: true }).waitFor()
    await refresh.click()
    await platformForm.getByText('已达到每分钟请求上限', { exact: true }).waitFor()
    assert.equal(await platformForm.locator('.platform-balance > strong').textContent(), '0')
    await platformForm.getByRole('button', { name: '编辑', exact: true }).click()
    assert.equal(await platformEditor.getByLabel('API Key', { exact: true }).inputValue(), '')
    await platformEditor.getByLabel('API Key', { exact: true }).fill('discarded-draft')
    await platformEditor.getByRole('button', { name: '取消', exact: true }).click()

    // Cloudflare Solver needs an address and a key, and tests its connection instead of a balance.
    const selfHostedForm = page.getByRole('article', { name: 'Cloudflare Solver', exact: true })
    const address = platformEditor.getByLabel('API 根地址', { exact: true })
    assert.equal(await page.locator('.platform-form').first().getAttribute('aria-label'), 'Cloudflare Solver')
    assert.equal(await selfHostedForm.locator('.platform-balance > strong').textContent(), '∞')
    assert.equal(await selfHostedForm.getByRole('button', { name: '测试连接', exact: true }).isDisabled(), true)
    await selfHostedForm.getByRole('switch', { name: '启用 Cloudflare Solver' }).click()
    assert.equal(await address.evaluate(input => input.validity.valueMissing), true)
    await address.fill('http://cloudflare-solver:3000/')
    assert.equal(await platformEditor.locator('form').evaluate(form => form.checkValidity()), false)
    await platformEditor.getByLabel('API Key', { exact: true }).fill('fictional-solver-key')
    await platformEditor.locator('[name="interval"]').fill('5')
    assert.equal(await platformEditor.locator('form').evaluate(form => form.checkValidity()), true)
    await platformEditor.getByRole('button', { name: '保存平台' }).click()
    await platformEditor.waitFor({ state: 'hidden' })
    assert.equal(selfHostedWrite.api_key, 'fictional-solver-key')
    assert.equal(selfHostedWrite.config.interval, 5)
    assert.equal(selfHostedWrite.config.test.verify.success.value, 'ERROR_WRONG_CAPTCHA_ID')
    await selfHostedForm.getByRole('button', { name: '测试连接', exact: true }).click()
    await selfHostedForm.getByText('未找到接口，请检查 API 地址和路径', { exact: true }).waitFor()
    assert.equal(selfHostedTests, 1)
    page.off('request', trackReads)
    assert.deepEqual(syncReads, [], '查询配额和连接测试应直接采用响应更新卡片')
    await selfHostedForm.getByRole('button', { name: '编辑' }).click()
    assert.equal(await address.inputValue(), 'http://cloudflare-solver:3000')
    await address.fill('http://solver.internal:3000')
    assert.equal(await platformEditor.locator('form').evaluate(form => form.checkValidity()), false)
    await platformEditor.getByRole('button', { name: '取消', exact: true }).click()

    // Mobile channel cards expose every action without horizontal scrolling.
    await page.getByRole('tab', { name: '消息通知', exact: true }).click()
    await page.getByRole('heading', { name: '通知渠道', exact: true }).waitFor()
    await page.locator('.channel-table').getByText(channel.name, { exact: true }).waitFor()
    await checkTableWrapping(page.locator('.channel-table'))
    await page.setViewportSize({ width: 390, height: 844 })
    await checkTableWrapping(page.locator('.channel-table'))
    await page.locator('.channel-table').getByRole('button', { name: '编辑', exact: true }).click()
    const editor = page.getByRole('dialog')
    await editor.locator('summary').filter({ hasText: '消息样例' }).click()
    const preview = editor.locator('.notification-preview')
    const visible = await preview.innerText()
    assert.match(visible, /完成：新签 1 · 已签 1 · 已核实 1\n异常：需处理 1\n本批新领：\$0\.25/)
    assert.match(visible, /站点：星河 API\n账号：工作账号\n状态：⚠️ 需处理\n原因：凭据无效\n任务：#812\n\n账号：主账号\n状态：✅ 新签\n奖励：\$0\.25/)
    assert.match(visible, /\n\n站点：云帆服务\n账号：日常账号\n状态：✅ 已核实\n\n账号：备用账号\n状态：☑️ 已签/)
    const hideAccount = editor.getByRole('checkbox', { name: '使用任务编号代替账号显示名' })
    for (const width of [390, 320]) {
      await page.setViewportSize({ width, height: 844 })
      assert.equal(await preview.evaluate(el => el.scrollWidth <= el.clientWidth), true)
      await hideAccount.check()
      const masked = await preview.innerText()
      assert.doesNotMatch(masked, /账号：|主账号|备用账号|日常账号|工作账号/)
      assert.deepEqual(masked.match(/#\d+/g), ['#812', '#809', '#811', '#810'])
      assert.equal(masked.match(/任务：#\d+\n状态：/g)?.length, 4)
      assert.equal(await preview.evaluate(el => el.scrollWidth <= el.clientWidth), true)
      await hideAccount.uncheck()
      assert.equal(await preview.innerText(), visible)
    }
    await page.setViewportSize({ width: 390, height: 844 })
    await editor.getByRole('button', { name: '取消', exact: true }).click()
    await editor.waitFor({ state: 'detached' })
    const table = page.locator('.channel-table')
    const channelSwitch = table.getByRole('switch', { name: '启用渠道 ' + channel.name, exact: true })
    assert.equal(await channelSwitch.isChecked(), true)
    assert.doesNotMatch(await table.innerText(), /已启用|已暂停|已停用/)
    await channelSwitch.click()
    await channelSwitch.and(page.locator('[aria-checked="false"]:enabled')).waitFor()
    assert.deepEqual(channelWrite, { revision: 1, enabled: false })
    assert.doesNotMatch(await table.innerText(), /已启用|已暂停|已停用/)
    await table.getByText('暂无成功记录', { exact: true }).waitFor()
    await page.getByRole('button', { name: '更多操作：' + channel.name, exact: true }).click()
    const remove = page.getByRole('menuitem', { name: '删除渠道', exact: true })
    await remove.waitFor()
    assert.equal(await page.getByRole('menuitem', { name: /启用|停用/ }).count(), 0)
    await remove.click()
    const confirm = page.getByRole('alertdialog')
    await confirm.getByRole('heading', { name: '删除通知渠道', exact: true }).waitFor()
    await confirm.getByRole('button', { name: '取消', exact: true }).click()
    await confirm.waitFor({ state: 'detached' })
    await page.getByRole('button', { name: '投递历史', exact: true }).click()
    await page.locator('.notification-history tbody').getByText(channel.name, { exact: true }).waitFor()
    assert.equal(await page.locator('.channel-table').count(), 0)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('.table-scroll')].every(e => e.scrollWidth <= e.clientWidth)), true)
    const deliveryRows = page.locator('.notification-history tbody tr')
    const activeDelivery = deliveryRows.filter({ hasText: '发送中的通知' })
    assert.equal(await activeDelivery.getByRole('button', { name: '删除', exact: true }).count(), 0)
    const sentDelivery = deliveryRows.filter({ hasText: channel.name })
    const deleteDelivery = sentDelivery.getByRole('button', { name: '删除', exact: true })
    await deleteDelivery.click()
    await confirm.getByRole('heading', { name: '删除投递记录', exact: true }).waitFor()
    await confirm.getByRole('button', { name: '取消', exact: true }).click()
    await confirm.waitFor({ state: 'detached' })
    assert.equal(deliveryDeleted, false)
    await deleteDelivery.click()
    await confirm.getByRole('button', { name: '确认删除', exact: true }).click()
    await page.locator('[data-sonner-toast]').filter({ hasText: '投递记录已删除' }).waitFor()
    await confirm.waitFor({ state: 'detached' })
    await activeDelivery.waitFor()
    await page.waitForFunction(() => document.activeElement?.getAttribute('aria-label') === '通知投递历史记录')
    assert.equal(await sentDelivery.count(), 0)
    assert.equal(deliveryDeleted, true)

    const history = page.locator('.notification-history')
    const selection = history.locator('.delivery-selection')
    const selectAll = selection.getByRole('checkbox', { name: '全选本页', exact: true })
    const batchDelete = selection.getByRole('button', { name: '批量删除', exact: true })
    const failedDelivery = deliveryRows.filter({ hasText: failed.channel_name })
    const canceledDelivery = deliveryRows.filter({ hasText: canceled.channel_name })
    const laterDelivery = deliveryRows.filter({ hasText: later.channel_name })
    assert.equal(await batchDelete.isDisabled(), true)
    assert.equal(await deliveryRows.locator('[role="checkbox"]:disabled').count(), 8)
    await failedDelivery.getByRole('checkbox').check()
    await selection.getByText('已选 1 条', { exact: true }).waitFor()
    assert.equal(await selectAll.getAttribute('aria-checked'), 'mixed')
    await selectAll.click()
    await selection.getByText('已选 2 条', { exact: true }).waitFor()
    assert.equal(await selectAll.isChecked(), true)
    assert.equal(await deliveryRows.locator('[role="checkbox"][aria-checked="true"]').count(), 2)
    for (const width of [1440, 390, 320]) {
      await page.setViewportSize({ width, height: 844 })
      assert.equal(await selection.evaluate(el => {
        const tableScroll = el.nextElementSibling
        return el.scrollWidth <= el.clientWidth + 1 && tableScroll.scrollWidth <= tableScroll.clientWidth + 1 &&
          document.documentElement.scrollWidth <= innerWidth
      }), true, '投递历史不应在 ' + width + 'px 下横向溢出')
    }
    await page.setViewportSize({ width: 390, height: 844 })
    await batchDelete.click()
    await confirm.getByRole('heading', { name: '批量删除投递记录', exact: true }).waitFor()
    await confirm.getByText(/选中的 2 条/).waitFor()
    await confirm.getByRole('button', { name: '取消', exact: true }).click()
    await confirm.waitFor({ state: 'detached' })
    assert.deepEqual(batchRequests, [])
    assert.equal(await selectAll.isChecked(), true)

    await history.getByRole('button', { name: '下一页', exact: true }).click()
    await laterDelivery.waitFor()
    await selection.getByText('已选 0 条', { exact: true }).waitFor()
    assert.equal(await batchDelete.isDisabled(), true)
    await laterDelivery.getByRole('checkbox').check()
    await history.getByRole('button', { name: '上一页', exact: true }).click()
    await failedDelivery.waitFor()
    await selection.getByText('已选 0 条', { exact: true }).waitFor()

    await selectAll.click()
    const stateFilter = history.getByLabel('状态', { exact: true })
    await stateFilter.selectOption('failed')
    await canceledDelivery.waitFor({ state: 'detached' })
    await failedDelivery.waitFor()
    await selection.getByText('已选 0 条', { exact: true }).waitFor()
    await stateFilter.selectOption('')
    await canceledDelivery.waitFor()
    await selectAll.click()
    await batchDelete.click()
    await confirm.getByRole('button', { name: '确认删除', exact: true }).click()
    await page.locator('[data-sonner-toast]').filter({ hasText: '已删除 2 条投递记录' }).waitFor()
    await confirm.waitFor({ state: 'detached' })
    await activeDelivery.waitFor()
    await laterDelivery.waitFor()
    await page.waitForFunction(() => document.activeElement?.getAttribute('aria-label') === '通知投递历史记录')
    await selection.getByText('已选 0 条', { exact: true }).waitFor()
    assert.equal(await failedDelivery.count() + await canceledDelivery.count(), 0)
    assert.deepEqual(batchRequests, [{ method: 'POST', body: { ids: [failed.id, canceled.id] } }])

    // A delivery can be requeued elsewhere while the confirmation is open.
    await laterDelivery.getByRole('checkbox').check()
    await batchDelete.click()
    batchConflict = true
    await confirm.getByRole('button', { name: '确认删除', exact: true }).click()
    await page.getByText('所选记录已发生变化，本次未删除任何记录。请取消后重新选择。', { exact: true }).first().waitFor()
    await confirm.getByRole('button', { name: '取消', exact: true }).click()
    await confirm.waitFor({ state: 'detached' })
    await laterDelivery.locator('[data-label="状态"]').filter({ hasText: '待发送' }).waitFor()
    await selection.getByText('已选 0 条', { exact: true }).waitFor()
    assert.equal(await laterDelivery.getByRole('checkbox').isDisabled(), true)

    await page.getByRole('button', { name: '返回渠道', exact: true }).click()
    for (const label of ['网络设置', '记录清理', '验证平台', '消息通知']) {
      assert.ok(await page.getByRole('tab', { name: label }).evaluate(tab =>
        tab.scrollWidth <= tab.clientWidth + 1 && tab.offsetHeight <= 44), label + ' tab should fit on one line')
      await page.getByRole('tab', { name: label, exact: true }).click()
      if (label === '网络设置') await checkTableWrapping(proxyTable)
      if (label === '验证平台') {
        const solverForm = page.getByRole('article', { name: 'SolverQ', exact: true })
        await solverForm.getByText('27.25', { exact: true }).waitFor()
        await solverForm.getByRole('button', { name: '连接详情', exact: true }).click()
        assert.deepEqual(await solverForm.locator('.detail-list dt').allTextContents(),
          ['API 地址', 'API Key', '测试时间', 'HTTP 状态', '配额更新时间'])
        const detailValues = await solverForm.locator('.detail-list dd').allTextContents()
        assert.equal(detailValues[1], '密钥已配置')
        assert.equal(detailValues[3], '429')
        assert.equal(detailValues[4], await solverForm.locator('.platform-balance strong').getAttribute('title'))
        const limit = solverForm.getByText('该站点当日验证失败次数过多，北京时间次日 00:00 恢复', { exact: true })
        assert.ok(await limit.evaluate(el => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight))
      }
      assert.equal(await page.getByRole('tabpanel').count(), 1)
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
    }
    await page.reload()
    await page.getByRole('heading', { name: '通知渠道', exact: true }).waitFor()
    assert.equal(await page.getByRole('tab', { name: '消息通知', exact: true }).getAttribute('aria-selected'), 'true')
    await page.getByRole('tab', { name: '网络设置', exact: true }).focus()
    await page.keyboard.press('ArrowRight')
    await page.waitForURL('/settings/cleanup')
    await page.getByRole('switch', { name: '启用自动清理' }).waitFor()
    assert.deepEqual(errors, [])
    console.log('PASS: settings drafts, history/deep links, keyboard tabs, saves, credential validation/reset, and responsive notification history with single and bulk deletion.')
  } finally {
    await context.close()
  }
}
