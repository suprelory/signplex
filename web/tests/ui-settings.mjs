import assert from 'node:assert/strict'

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
    let platform = { provider: 'pigeonw', enabled: false, has_api_key: false, snapshot: null }
    const solver = { provider: 'solverq', enabled: true, has_api_key: true, snapshot: { balance: '27.25' }, last_result: 'site_failure_limit', last_http: 429 }
    let selfHosted = { provider: 'cloudflare-solver', enabled: false, has_api_key: false, snapshot: null }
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
        platform = { ...platform, last_result: 'rpm_limit', last_http: 429 }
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
    await page.route('**/api/v1/notification-deliveries?*', route => route.fulfill({ json: {
      items: [{ id: 'settings-delivery', channel_name: channel.name, kind: 'batch.summary', state: 'sent', attempts: 1, created_at: 1795914000, http_status: 200, can_retry: false }], total: 1, has_more: false,
    } }))

    // Category navigation keeps drafts in memory and supports history/deep links.
    await page.goto('/#/settings')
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
    const platformForm = page.getByRole('form', { name: 'PigeonW', exact: true })
    const platformSwitch = platformForm.getByRole('switch', { name: '启用 PigeonW' })
    const platformHeading = platformForm.locator('.platform-heading')
    const pending = platformHeading.getByText('待保存', { exact: true })
    assert.equal(await platformSwitch.isChecked(), false)
    assert.doesNotMatch(await platformHeading.innerText(), /未启用|已启用|待保存/)
    await platformSwitch.check()
    await pending.waitFor()
    assert.equal(platformWrite, undefined)
    assert.equal(await platformForm.evaluate(form => form.checkValidity()), false)
    await platformForm.getByLabel('API Key', { exact: true }).fill('fictional-settings-key')
    await page.getByRole('tab', { name: '网络设置', exact: true }).click()
    assert.equal(await ua.inputValue(), 'Settings-Draft/1.0')
    assert.equal(await page.getByRole('tabpanel').count(), 1)
    await page.goBack()
    await platformForm.waitFor()
    assert.equal(await platformForm.getByLabel('API Key', { exact: true }).inputValue(), 'fictional-settings-key')
    await page.goForward()
    await ua.waitFor()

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
    await page.getByRole('switch', { name: '启用自动清理' }).check()
    await page.getByRole('button', { name: '保存清理设置', exact: true }).click()
    await page.getByRole('button', { name: '保存清理设置', exact: true }).waitFor({ state: 'hidden' })
    const cleanup = await (await context.request.get('/api/v1/settings/history-cleanup')).json()
    assert.equal(cleanup.enabled, true)
    assert.equal(cleanup.retention_days, 90)
    await page.getByRole('button', { name: '清理规则与执行详情', exact: true }).click()
    await page.getByText('严格清理截止日期之前的记录', { exact: false }).waitFor()
    await page.getByRole('tab', { name: '验证平台', exact: true }).click()
    assert.equal(await platformForm.evaluate(form => form.checkValidity()), true)
    await platformForm.getByRole('button', { name: '保存修改', exact: true }).click()
    await platformForm.getByText('密钥已配置', { exact: true }).waitFor()
    assert.equal(await platformSwitch.isChecked(), true)
    assert.doesNotMatch(await platformHeading.innerText(), /未启用|已启用|待保存/)
    await platformForm.getByText('尚未测试', { exact: true }).waitFor()
    assert.deepEqual(platformWrite, { enabled: true, api_key: 'fictional-settings-key' })
    await platformForm.getByRole('button', { name: '测试并查询额度', exact: true }).click()
    await platformForm.getByText('已达到每分钟请求上限', { exact: true }).waitFor()
    await platformForm.getByRole('button', { name: '更换密钥', exact: true }).click()
    assert.equal(await platformForm.getByLabel('API Key', { exact: true }).inputValue(), '')
    await platformForm.getByLabel('API Key', { exact: true }).fill('discarded-draft')
    await platformForm.getByRole('button', { name: '取消修改', exact: true }).click()
    assert.equal(await platformForm.getByLabel('API Key', { exact: true }).count(), 0)

    // Cloudflare Solver needs an address and a key, and tests its connection instead of a balance.
    const selfHostedForm = page.getByRole('form', { name: 'Cloudflare Solver', exact: true })
    const address = selfHostedForm.getByLabel('API 地址', { exact: true })
    assert.equal(await page.locator('.platform-form').first().getAttribute('aria-label'), 'Cloudflare Solver')
    assert.equal(await selfHostedForm.getByText(/剩余额度|剩余积分/).count(), 0)
    assert.equal(await selfHostedForm.getByRole('button', { name: '测试连接', exact: true }).isDisabled(), true)
    await selfHostedForm.getByRole('switch', { name: '启用 Cloudflare Solver' }).check()
    assert.equal(await address.evaluate(input => input.validity.valueMissing), true)
    await address.fill('http://cloudflare-solver:3000/')
    assert.equal(await selfHostedForm.evaluate(form => form.checkValidity()), false)
    await selfHostedForm.getByLabel('API Key', { exact: true }).fill('fictional-solver-key')
    assert.equal(await selfHostedForm.evaluate(form => form.checkValidity()), true)
    await selfHostedForm.getByRole('button', { name: '保存修改', exact: true }).click()
    await selfHostedForm.getByText('密钥已配置', { exact: true }).waitFor()
    assert.deepEqual(selfHostedWrite, { enabled: true, base_url: 'http://cloudflare-solver:3000/', api_key: 'fictional-solver-key' })
    assert.equal(await address.inputValue(), 'http://cloudflare-solver:3000')
    await selfHostedForm.getByRole('button', { name: '测试连接', exact: true }).click()
    await selfHostedForm.getByText('未找到 Solver 接口，请检查 API 地址', { exact: true }).waitFor()
    assert.equal(selfHostedTests, 1)
    await address.fill('http://solver.internal:3000')
    assert.equal(await selfHostedForm.getByRole('button', { name: '测试连接', exact: true }).isDisabled(), true)
    await selfHostedForm.getByRole('button', { name: '取消修改', exact: true }).click()
    assert.equal(await address.inputValue(), 'http://cloudflare-solver:3000')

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
    await page.getByRole('button', { name: '返回渠道', exact: true }).click()
    for (const label of ['网络设置', '记录清理', '验证平台', '消息通知']) {
      await page.getByRole('tab', { name: label, exact: true }).click()
      if (label === '网络设置') await checkTableWrapping(proxyTable)
      if (label === '验证平台') {
        const solverForm = page.getByRole('form', { name: 'SolverQ', exact: true })
        await solverForm.getByText('27.25', { exact: true }).waitFor()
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
    await page.waitForURL('**/#/settings/cleanup')
    await page.getByRole('switch', { name: '启用自动清理' }).waitFor()
    assert.deepEqual(errors, [])
    console.log('PASS: settings draft retention, history/deep links, keyboard tabs, real saves, failed-save recovery, credential validation/reset and mobile notification actions/history.')
  } finally {
    await context.close()
  }
}
