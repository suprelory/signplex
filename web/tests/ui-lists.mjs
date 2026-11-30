import assert from 'node:assert/strict'

export async function checkLists(browser, baseURL) {
  const context = await browser.newContext({ baseURL, viewport: { width: 1440, height: 1000 }, reducedMotion: 'reduce' })
  try {
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    const errors = []
    page.on('pageerror', error => errors.push(String(error)))
    const account = { account_id: 'a', name: '备用账号和个人工作区'.repeat(4), enabled: true, site_id: 's', proxy_id: '', credential_version: 1, last_run_at: null, next_due_at: null }
    const site = { site_id: 's', name: 'AgentRouter 实验室'.repeat(5), base_url: 'https://very-long-subdomain.example/sites/long-path',
      timezone: 'UTC', kind: 'new-api', proxy_id: '', default_cron: '0 8 * * *', random_delay_minutes: 0, enabled: true,
      accounts: [account, { ...account, account_id: 'b', name: '已签账号' }], today: { a: 'failed', b: 'signed' }, today_run_ids: { a: 11, b: 2 } }
    const overview = { as_of: 1, sites: [site], balances: {}, proxies: [], activity: Array.from({ length: 7 }, () => ({ total: 2, completed: 1 })) }
    const runs = Array.from({ length: 21 }, (_, i) => ({ run_id: i + 1, account_id: 'a', account_name: '历史账号 ' + (i + 1), site_id: 's', site_kind: 'new-api',
      target_day: '2026-11-30', timezone: 'UTC', first_trigger: 'manual', state: i === 10 ? 'failed' : 'signed', reward_value: null, next_try_at: null }))
    let hold, fail = false, checks = 0
    await page.route('**/api/v1/**', async route => {
      const { pathname, searchParams } = new URL(route.request().url())
      const path = pathname.slice('/api/v1'.length)
      if (path === '/session') return route.fulfill({ json: { authenticated: true, protected: true } })
      if (path === '/overview') return route.fulfill({ json: overview })
      if (path.endsWith('/icon')) return route.fulfill({ status: 204 })
      if (path === '/settings/history-cleanup') return route.fulfill({ json: { enabled: false, retention_days: 30, active_job: null, last_job: null } })
      if (path === '/sites/s/accounts/a/runs') { checks++; return route.fulfill({ json: { completed: 0, total: 1, accounts: [runs[10]] } }) }
      if (path.startsWith('/runs/')) return route.fulfill({ json: runs[Number(path.split('/').pop()) - 1] })
      assert.equal(path, '/runs')
      if (hold) await hold.promise
      if (fail) return route.fulfill({ status: 503, json: { error: '读取暂时失败' } })
      const filtered = runs.filter(run => !searchParams.get('state') || run.state === searchParams.get('state'))
      const offset = Number(searchParams.get('offset')), limit = Number(searchParams.get('limit'))
      return route.fulfill({ json: { items: filtered.slice(offset, offset + limit), total: filtered.length, has_more: offset + limit < filtered.length } })
    })

    await page.goto('/#/accounts')
    const table = page.getByRole('table', { name: '全部账号' })
    await table.waitFor()
    assert.equal(await table.locator('tbody tr').count(), 2)
    assert.equal(await page.getByRole('navigation', { name: '分页' }).count(), 0)
    const clipped = await table.locator('tr').filter({ hasText: account.name }).locator('[title]').evaluateAll(elements =>
      elements.filter(e => e.matches('strong, small')).map(e => ({
        full: e.title === e.textContent, clipped: e.scrollWidth > e.clientWidth,
        single: getComputedStyle(e).whiteSpace === 'nowrap', ellipsis: getComputedStyle(e).textOverflow === 'ellipsis',
      })))
    assert.equal(clipped.length, 3)
    assert.ok(clipped.every(c => c.full && c.clipped && c.single && c.ellipsis))
    assert.ok(await table.evaluate(e => e.parentElement.scrollWidth <= e.parentElement.clientWidth + 1))
    const search = page.getByRole('searchbox', { name: '搜索账号' })
    await search.dispatchEvent('compositionstart')
    await search.fill('beiyong')
    assert.equal(await table.locator('tbody tr').count(), 2)
    await search.fill('备用')
    await search.dispatchEvent('compositionend', { data: '备用' })
    await table.locator('tbody tr').nth(1).waitFor({ state: 'detached' })
    await page.getByRole('button', { name: '需处理 1' }).click()
    await search.fill('')
    assert.equal(await table.locator('tbody tr').count(), 1)

    await page.goto('/#/')
    const attention = page.locator('.attention-panel')
    await attention.getByText(account.name, { exact: true }).waitFor()
    await attention.getByRole('button', { name: '查看记录' }).click()
    await page.getByRole('dialog').getByRole('heading', { name: '任务 #11' }).waitFor()
    await page.keyboard.press('Escape')
    await attention.getByRole('button', { name: '更换凭据' }).click()
    await page.getByRole('dialog').getByRole('button', { name: '更新凭据' }).waitFor()
    await page.keyboard.press('Escape')
    await attention.getByRole('button', { name: '重新签到' }).click()
    await page.getByRole('dialog').getByRole('heading', { name: '签到结果' }).waitFor()
    assert.equal(checks, 1)
    await page.keyboard.press('Escape')

    await page.goto('/#/runs')
    await page.getByText('历史账号 1', { exact: true }).waitFor()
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

    await page.setViewportSize({ width: 390, height: 844 })
    const detail = page.getByRole('table', { name: '签到记录' }).getByRole('button', { name: '详情' }).first()
    const box = await detail.boundingBox()
    assert.ok(box.x >= 0 && box.x + box.width <= 390)
    await detail.click()
    await page.getByRole('dialog').getByRole('heading', { name: '任务 #11' }).waitFor()
    await page.keyboard.press('Escape')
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
    assert.deepEqual(errors, [])
    console.log('PASS: account truncation, IME and status counts, attention actions, stable history paging, mobile filters, detail and retry')
  } finally {
    await context.close()
  }
}
