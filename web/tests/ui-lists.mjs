import assert from 'node:assert/strict'

async function checkDashboardMetrics(page, overview) {
  const metrics = page.locator('.metrics')
  const balance = metrics.locator('.metric').filter({ hasText: '账户总余额' })
  const amount = balance.locator('.metric-value')
  async function refresh(usd, expected) {
    overview.balances.a.balance_usd = usd
    await page.getByRole('button', { name: '刷新数据', exact: true }).tap()
    await amount.getByText(expected, { exact: true }).waitFor()
  }
  async function checkLayout(width, expectedRows) {
    await page.setViewportSize({ width, height: 844 })
    const cards = await metrics.evaluate(async grid => {
      await document.fonts.ready
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
      return [...grid.children].map(card => {
        const icon = card.querySelector('.metric-icon').getBoundingClientRect()
        const value = card.querySelector('.metric-value')
        const number = value.getBoundingClientRect()
        const style = getComputedStyle(value)
        const bounds = card.getBoundingClientRect()
        return {
          top: bounds.top,
          width: bounds.width,
          fits: icon.right <= bounds.right && (icon.bottom <= number.top || icon.left >= number.right) &&
            value.scrollWidth <= value.clientWidth && parseFloat(style.fontSize) >= 16 &&
            number.height <= parseFloat(style.lineHeight) + 1,
        }
      })
    })
    assert.equal(cards.length, 4)
    assert.ok(cards.every(card => card.fits), JSON.stringify(cards))
    assert.equal(new Set(cards.map(card => card.top)).size, expectedRows)
    if (expectedRows === 3) {
      assert.equal(cards[0].top, cards[1].top)
      assert.ok(cards[2].width > cards[0].width && cards[3].width === cards[2].width)
    }
  }
  await refresh('1234567.89', '$1,234,567.89')
  await checkLayout(390, 2)
  await checkLayout(320, 2)
  await refresh('1234567890.12', '$1,234,567,890.12')
  await checkLayout(320, 3)
  await checkLayout(430, 2)
  await checkLayout(1081, 1)
  await checkLayout(320, 3)
  await refresh('12.50', '$12.50')
  await checkLayout(320, 2)
  assert.equal(await amount.evaluate(el => getComputedStyle(el).fontSize), '24px')
  await page.setViewportSize({ width: 390, height: 844 })
}

export async function checkLists(browser, baseURL) {
  const context = await browser.newContext({ baseURL, viewport: { width: 1440, height: 1000 }, reducedMotion: 'reduce' })
  try {
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    const errors = []
    page.on('pageerror', error => errors.push(String(error)))
    const now = Math.floor(Date.now() / 1000)
    const account = { account_id: 'a', name: '备用账号和个人工作区'.repeat(4), enabled: true, site_id: 's', proxy_id: '', credential_version: 1, last_run_at: now - 400, next_due_at: now + 7500 }
    const site = { site_id: 's', name: 'AgentRouter 实验室'.repeat(5), base_url: 'https://very-long-subdomain.example/sites/long-path',
      timezone: 'UTC', kind: 'new-api', proxy_id: '', default_cron: '0 8 * * *', random_delay_minutes: 0, enabled: true,
      accounts: [account, { ...account, account_id: 'b', name: '已签账号' }], today: { a: 'failed', b: 'signed' }, today_run_ids: { a: 11, b: 2 } }
    const activity = [...Array.from({ length: 6 }, () => ({ total: 2, completed: 1 })), { total: 5, completed: 2, failed: 1, attention: 1 }]
    const overview = { as_of: now, sites: [site], balances: { a: { balance_usd: '12.345678', balance_at: now, rate_source: 'site' } }, proxies: [], activity }
    const runs = Array.from({ length: 21 }, (_, i) => ({ run_id: i + 1, account_id: 'a', account_name: '历史账号 ' + (i + 1), site_id: 's', site_kind: 'new-api',
      target_day: '2026-11-30', timezone: 'UTC', first_trigger: 'manual', state: i === 10 ? 'failed' : 'signed', reward_value: null, next_try_at: null }))
    // The manual run returns at once; the second progress read reports the finished batch.
    const manualBatch = (state, running) => ({ batch_id: 'manual-1', running, total: 1, completed: 0, newly_signed: 0, new_quota: 0, new_reward_usd: null, accounts: [{ ...runs[10], state }] })
    let hold, fail = false, checks = 0, progressReads = 0
    const serve = async route => {
      const { pathname, searchParams } = new URL(route.request().url())
      const path = pathname.slice('/api/v1'.length)
      if (path === '/session' || path === '/session/activity') return route.fulfill({ json: { authenticated: true, protected: true } })
      if (path === '/overview') return route.fulfill({ json: overview })
      if (path === '/system/update') return route.fulfill({ json: { current_version: 'v0.3.6', raw_version: '0.3.6', started_at: now, repository_url: 'https://github.com/suprelory/SignPlex/releases', auto_check: false, comparison: 'up_to_date', has_update: false, last_checked_at: now, last_attempt_at: now, next_check_at: 0, release: null } })
      if (path.endsWith('/icon')) return route.fulfill({ status: 204 })
      if (path === '/settings/history-cleanup') return route.fulfill({ json: { enabled: false, retention_days: 30, active_job: null, last_job: null } })
      if (path === '/sites/s/accounts/a/runs') { checks++; return route.fulfill({ status: 202, json: manualBatch('checking', true) }) }
      if (path === '/runs/batches/manual-1') return route.fulfill({ json: ++progressReads > 1 ? manualBatch('failed', false) : manualBatch('submitting', true) })
      if (path.startsWith('/runs/')) return route.fulfill({ json: runs[Number(path.split('/').pop()) - 1] })
      assert.equal(path, '/runs')
      if (hold) await hold.promise
      if (fail) return route.fulfill({ status: 503, json: { error: '读取暂时失败' } })
      const filtered = runs.filter(run => !searchParams.get('state') || run.state === searchParams.get('state'))
      const offset = Number(searchParams.get('offset')), limit = Number(searchParams.get('limit'))
      return route.fulfill({ json: { items: filtered.slice(offset, offset + limit), total: filtered.length, has_more: offset + limit < filtered.length } })
    }
    await page.route('**/api/v1/**', serve)

    await page.goto('/accounts')
    const table = page.getByRole('table', { name: '全部账号' })
    await table.waitFor()
    assert.equal(await table.locator('tbody tr').count(), 2)
    assert.equal(await page.getByRole('navigation', { name: '分页' }).count(), 0)
    const clipped = await table.locator('tr').filter({ hasText: account.name }).locator('[title]').evaluateAll(elements =>
      elements.filter(e => e.matches('.account-name, .account-site-text > *')).map(e => ({
        full: e.title === e.textContent, clipped: e.scrollWidth > e.clientWidth,
        single: getComputedStyle(e).whiteSpace === 'nowrap', ellipsis: getComputedStyle(e).textOverflow === 'ellipsis',
      })))
    assert.equal(clipped.length, 3)
    assert.ok(clipped.every(c => c.full && c.clipped && c.single && c.ellipsis))
    assert.ok(await table.evaluate(e => e.parentElement.scrollWidth <= e.parentElement.clientWidth + 1))
    const row = table.locator('tbody tr').filter({ hasText: account.name })
    const balance = row.getByRole('button', { name: /余额明细/ })
    await balance.getByText('$12.35', { exact: true }).waitFor()
    await balance.click()
    await page.locator('[popover]:popover-open').filter({ hasText: '站点公布比例' }).waitFor()
    await page.locator('[popover]:popover-open').getByText('$12.345678', { exact: true }).waitFor()
    await page.keyboard.press('Escape')
    const relative = row.locator('[data-label="下次运行时间"] button')
    assert.match(await relative.innerText(), /2\s*小时后/)
    await relative.press('Enter')
    await page.locator('[popover]:popover-open').filter({ hasText: 'UTC' }).waitFor()
    await page.keyboard.press('Escape')
    assert.equal(await row.getByRole('button', { name: /删除/ }).count(), 0)
    const motion = () => row.evaluate(el => [el, document.querySelector('.page-heading')].map(node => getComputedStyle(node).animationName))
    assert.deepEqual(await motion(), ['none', 'none'])
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    assert.deepEqual(await motion(), ['row-enter', 'page-enter'])
    await page.emulateMedia({ reducedMotion: 'reduce' })
    const more = row.getByRole('button', { name: /更多操作/ })
    await more.click()
    await page.getByRole('menuitem', { name: '编辑签到计划' }).click()
    await page.getByRole('dialog').waitFor()
    await page.keyboard.press('Escape')
    await more.and(page.locator(':focus')).waitFor()
    const search = page.getByRole('searchbox', { name: '搜索账号' })
    await search.dispatchEvent('compositionstart')
    await search.fill('beiyong')
    assert.equal(await table.locator('tbody tr').count(), 2)
    await search.fill('备用')
    await search.dispatchEvent('compositionend', { data: '备用' })
    await table.locator('tbody tr').nth(1).waitFor({ state: 'detached' })
    const accountsLength = await page.evaluate(() => history.length)
    await page.getByRole('button', { name: '需处理 1' }).click()
    await search.fill('')
    assert.equal(await table.locator('tbody tr').count(), 1)
    assert.equal(page.url(), baseURL + '/accounts?status=attention')
    assert.equal(await page.evaluate(() => history.length), accountsLength)

    await page.locator('.side-nav a[href="/"]').click()
    const attention = page.locator('.attention-panel')
    await attention.getByText(account.name, { exact: true }).waitFor()
    await page.locator('a.metric[href="/accounts?status=done"]').click()
    await table.getByText('已签账号', { exact: true }).waitFor()
    assert.equal(await table.locator('tbody tr').count(), 1)
    assert.equal(page.url(), baseURL + '/accounts?status=done')
    await page.goBack()
    await attention.waitFor()
    runs[10].verification_tasks = [
      { provider: 'p1', platform_name: '验证服务', result_code: 'site_failure_limit', http_status: 200, started_at: now - 6, finished_at: now },
    ]
    await attention.getByRole('button', { name: '查看记录' }).click()
    await page.getByRole('dialog').getByRole('heading', { name: '任务 #11' }).waitFor()
    await page.getByRole('dialog').getByText('该站点当日验证失败次数过多，北京时间次日 00:00 恢复', { exact: true }).waitFor()
    await page.keyboard.press('Escape')
    delete runs[10].verification_tasks
    await attention.getByRole('button', { name: '更换凭据' }).click()
    await page.getByRole('dialog').getByRole('button', { name: '更新凭据' }).waitFor()
    await page.keyboard.press('Escape')
    // The open dialog hides the page from the accessibility tree.
    const rerun = attention.getByRole('button', { name: '重新签到', includeHidden: true })
    await rerun.click()
    const progress = page.getByRole('dialog')
    await progress.getByRole('heading', { name: '正在签到' }).waitFor()
    await progress.getByRole('status').filter({ hasText: '已处理 0 / 1 个账号' }).waitFor()
    assert.ok(await rerun.isDisabled())
    await progress.getByRole('heading', { name: '签到结果' }).waitFor()
    assert.ok(await progress.getByRole('button', { name: /历史账号 11/ }).getByText('失败', { exact: true }).isVisible())
    assert.equal(checks, 1)
    assert.equal(progressReads, 2)
    await page.keyboard.press('Escape')
    await rerun.and(page.locator(':enabled')).waitFor()

    // Each day's counts are reachable by keyboard and touch, and the bars use the theme tokens.
    const today = page.locator('.plot-column').last()
    assert.equal(await today.getAttribute('aria-label'), '今天：共 5 次，已完成 2，进行中 1，需处理 1，失败 1')
    assert.equal(await today.evaluate(element => element.tabIndex), 0)
    const tip = today.locator('.plot-tip')
    assert.equal(await tip.isVisible(), false)
    await today.focus()
    await tip.waitFor()
    const bars = await today.evaluate(column => {
      const probe = document.body.appendChild(document.createElement('i'))
      const parts = [...column.querySelectorAll('.bars > div')].map(bar => {
        const part = bar.className.replace('bar-', '')
        probe.style.color = 'var(--chart-' + part + ')'
        return { part, color: getComputedStyle(bar).backgroundColor, token: getComputedStyle(probe).color }
      })
      probe.remove()
      return parts
    })
    assert.deepEqual(bars.map(bar => bar.part), ['completed', 'running', 'attention', 'failed'])
    assert.ok(bars.every(bar => bar.color === bar.token) && new Set(bars.map(bar => bar.color)).size === 4, JSON.stringify(bars))
    await page.keyboard.press('Shift+Tab')
    await tip.waitFor({ state: 'hidden' })
    const touch = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true, reducedMotion: 'reduce' })
    try {
      await touch.route('**/api/v1/**', serve)
      const phone = await touch.newPage()
      await phone.goto('/')
      await checkDashboardMetrics(phone, overview)
      const first = phone.locator('.plot-column').first()
      await first.tap()
      await first.locator('.plot-tip').waitFor()
      const box = await first.locator('.plot-tip').boundingBox()
      assert.ok(box && box.x >= 0 && box.x + box.width <= 390, 'tip bounds: ' + JSON.stringify(box))
    } finally { await touch.close() }

    await page.goto('/runs')
    await page.getByText('历史账号 1', { exact: true }).waitFor()
    const historyLength = await page.evaluate(() => history.length)
    const pager = page.getByRole('navigation', { name: '分页' })
    const pagerOffset = () => pager.evaluate(el => el.getBoundingClientRect().top - el.closest('section').getBoundingClientRect().top)
    const y = await pagerOffset()
    hold = Promise.withResolvers()
    await pager.getByRole('button', { name: '下一页' }).click()
    await page.getByText('正在更新记录…').waitFor()
    assert.ok(await page.getByText('历史账号 1', { exact: true }).isVisible())
    assert.ok(await page.locator('.history-results').evaluate(e => e.inert))
    const pendingY = await pagerOffset()
    assert.ok(Math.abs(y - pendingY) <= 1, `pager moved within panel from ${y} to ${pendingY}`)
    hold.resolve(); hold = null
    await page.getByText('历史账号 11', { exact: true }).waitFor()
    assert.equal(page.url(), baseURL + '/runs?page=2')
    assert.equal(await page.evaluate(() => history.length), historyLength)

    await page.setViewportSize({ width: 390, height: 844 })
    const detail = page.getByRole('table', { name: '签到记录' }).getByRole('button', { name: '详情' }).first()
    const box = await detail.boundingBox()
    assert.ok(box.x >= 0 && box.x + box.width <= 390)
    runs[10].verification_tasks = [
      { provider: 'p2', platform_name: '主平台', result_code: 'task_not_found', http_status: 200, started_at: now - 10, finished_at: now - 6 },
      { provider: 'p1', platform_name: '备用平台', result_code: 'task_expired', http_status: 200, started_at: now - 6, finished_at: now },
    ]
    await detail.click()
    const historyDetail = page.getByRole('dialog', { name: '任务 #11' })
    await historyDetail.getByText('主平台', { exact: true }).waitFor()
    await historyDetail.getByText('备用平台', { exact: true }).waitFor()
    await historyDetail.getByText('验证任务不存在或不属于当前平台账号', { exact: true }).waitFor()
    await historyDetail.getByText('验证任务不存在或已过期', { exact: true }).waitFor()
    assert.ok(await historyDetail.evaluate(el => el.scrollWidth <= el.clientWidth))
    await page.keyboard.press('Escape')
    delete runs[10].verification_tasks
    await page.getByRole('button', { name: '筛选（0）' }).click()
    const sheet = page.getByRole('dialog', { name: '筛选执行记录' })
    const bounds = await sheet.boundingBox()
    assert.ok(bounds.x >= 0 && bounds.x + bounds.width <= 391 && Math.abs(bounds.y + bounds.height - 844) <= 2,
      `bottom sheet bounds: ${JSON.stringify(bounds)}`)
    const selector = sheet.getByLabel('按签到状态筛选')
    assert.equal(await selector.evaluate(e => getComputedStyle(e).fontSize), '16px')
    await selector.selectOption('failed')
    fail = true
    await sheet.getByRole('button', { name: '应用筛选' }).click()
    await page.getByRole('alert').filter({ hasText: '读取暂时失败' }).waitFor()
    assert.ok(await page.getByText('历史账号 11', { exact: true }).isVisible())
    await page.getByRole('button', { name: '筛选（1）' }).waitFor()
    fail = false
    await page.getByRole('button', { name: '重试', exact: true }).click()
    await pager.waitFor({ state: 'detached' })
    assert.equal(await page.locator('.history-table tbody tr').count(), 1)
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    assert.equal(page.url(), baseURL + '/runs?state=failed')
    assert.equal(await page.evaluate(() => history.length), historyLength)
    const filteredURL = page.url()
    await page.reload()
    await page.getByText('历史账号 11', { exact: true }).waitFor()
    await page.locator('.mobile-nav a[href="/accounts"]').click()
    await table.waitFor()
    await page.goBack()
    await page.getByRole('button', { name: '筛选（1）' }).waitFor()
    assert.equal(page.url(), filteredURL)
    await page.goForward()
    await table.waitFor()
    await page.goto('/runs?page=99')
    await page.getByText('历史账号 21', { exact: true }).waitFor()
    assert.match(page.url(), /page=3/)
    await pager.getByLabel('每页条数').selectOption('20')
    await page.getByText('历史账号 1', { exact: true }).waitFor()
    assert.match(page.url(), /size=20/)
    await page.goto('/runs')
    await page.reload()
    assert.equal(await pager.getByLabel('每页条数').inputValue(), '20')
    assert.equal(await page.locator('.history-table tbody tr').count(), 20)
    // The server remains free to process this account while no request is in flight.
    site.today.a = 'verifying'
    site.today_retries = { a: now + 900 }
    Object.assign(runs[10], {
      state: 'verifying', reason: 'no_record', next_try_at: now + 900, remote_day: '2026-11-29', submit_attempted: true,
      new_api_day: { waiting: true, last_signed_at: now - 900, first_unsigned_at: now },
    })
    await page.reload()
    const waitingRow = page.locator('.history-table tbody tr').filter({ hasText: '等待换日核对' })
    await waitingRow.getByRole('button', { name: '详情' }).click()
    const run = page.getByRole('dialog')
    await run.getByText('下次核对', { exact: true }).waitFor()
    await run.getByText(/原站签到计入 2026-11-29/).waitFor()
    await run.getByText(/已变为未签/).waitFor()
    assert.ok(await run.getByRole('button', { name: '只读核对' }).isEnabled())
    await page.keyboard.press('Escape')
    await page.goto('/accounts')
    await row.getByText('等待换日核对').waitFor()
    assert.ok(await row.getByRole('button', { name: '立即签到' }).isEnabled())
    await page.goto('/sites/s')
    await page.getByText(/原站换日时间可能/).waitFor()
    assert.ok(await page.getByRole('button', { name: '编辑站点' }).isEnabled())
    const card = page.locator('.account-card').filter({ hasText: '等待换日核对' })
    assert.ok(await card.getByRole('button', { name: '立即签到' }).isEnabled())
    assert.ok(await card.getByRole('button', { name: '测试连接' }).isEnabled())
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    assert.deepEqual(errors, [])
    console.log('PASS: account truncation, IME and status counts, attention actions, stable history paging, mobile filters, detail and retry')
  } finally {
    await context.close()
  }
}
