import assert from 'node:assert/strict'
import platforms from '../../internal/verification/verificationtest/fixtures.json' with { type: 'json' }

const widths = [1440, 1280, 1081, 1080, 1024, 801, 800, 768, 611, 610, 390, 320]
const layoutWidths = [...widths, 540, 480, 430, 375]

function fixtures() {
  const now = Math.floor(Date.now() / 1000)
  const account = (account_id, name, extra) => ({
    account_id, name, site_id: 's', enabled: true, credential_version: 1, proxy_id: '',
    session_status: 'session_valid', last_run_at: now - 4500, next_due_at: now + 3600, ...extra,
  })
  const site = {
    site_id: 's', name: '示例站', base_url: 'https://demo.example', kind: 'agentrouter', timezone: 'UTC',
    enabled: true, default_cron: '0 8 * * *', random_delay_minutes: 0, proxy_id: '',
    accounts: [account('a', 'A'), account('b', 'B 项目组备用账号'.repeat(3), {
      verified_user_id: '80342', last_login_at: now - 4500, last_login_result: 'signed',
    }), account('c', 'C 暂停', { enabled: false, last_run_at: null }), account('d', 'D 运行中')],
    today: { a: 'signed', b: 'failed', d: 'checking' }, today_run_ids: { a: 1, b: 2, d: 4 },
  }
  const other = {
    ...site, site_id: 't', name: '备用工作区', base_url: 'https://second.example/' + 'long-url-'.repeat(7), kind: 'new-api',
    default_cron: '55 23 * * *', random_delay_minutes: 15,
    accounts: [account('e', 'E 失败', { site_id: 't' }), account('f', 'F 复核', { site_id: 't' })],
    today: { e: 'failed', f: 'verifying' }, today_run_ids: { e: 5, f: 6 }, today_retries: { f: now + 1250 },
  }
  const amounts = ['1.20', '12345.67', null, '0.123456', '1000000', '自定义积分']
  const accounts = [...site.accounts, ...other.accounts]
  const balances = {
    a: { balance_usd: amounts[0], balance_at: now, rate_source: 'site' },
    b: { balance_usd: amounts[1] }, c: { balance_usd: null }, d: { balance_usd: amounts[3] },
    e: { balance_usd: null, reason: 'scope_denied' },
  }
  const runs = accounts.map((a, i) => ({
    run_id: i + 1, site_id: a.site_id, account_id: a.account_id, account_name: a.name, target_day: '2026-12-24',
    timezone: 'UTC', first_trigger: 'manual', state: 'signed', next_try_at: null, reward_value: amounts[i],
    reward_source: ['log_usd', 'quota_usd', 'quota', 'current_rate_usd', 'quota', 'custom_raw'][i],
  }))
  const proxies = [1, 2].map(i => ({
    name: '代理 ' + i, proxy_id: 'p' + i, revision: 1, notification_channels: 0, address: 'https://proxy' + i + '.example:8080',
    location: { refresh_at: now + 86400, attempted_at: now, country_code: 'US', exit_ip: '192.0.2.' + i },
  }))
  const channels = [1, 2].map(i => ({
    name: '渠道 ' + i, id: 'ch' + i, kind: 'webhook', enabled: true, revision: 1, site_scope: 'all', site_ids: [],
    triggers: ['manual', 'schedule'], events: ['run.alert', 'batch.summary'], target_summary: 'channel' + i + '.example',
    last_success_at: now, last_error_code: i === 2 ? 'timeout' : '',
  }))
  const deliveries = channels.map((c, i) => ({
    id: 'd' + i, channel_id: c.id, channel_name: c.name, kind: 'run.alert', state: i ? 'failed' : 'sent',
    attempts: 1, created_at: now, http_status: i ? 500 : 200, can_retry: !!i,
  }))
  return {
    '/session': { protected: false, authenticated: true },
    '/overview': { system: { version: 'v0.3.6', started_at: now }, as_of: now, sites: [site, other], balances, proxies, activity: Array(7).fill({ total: 3, completed: 2, failed: 1 }) },
    '/system/update': { current_version: 'v0.3.6', started_at: now, auto_check: false, comparison: 'up_to_date', has_update: false },
    '/settings': { user_agent: 'Layout' }, '/settings/history-cleanup': { enabled: false, retention_days: 30, active_job: null, last_job: null },
    '/runs': { items: runs, total: runs.length, has_more: false },
    '/sites/s/accounts/a/test': { status: 'session_valid', detail: '验证结果'.repeat(16) },
    '/notification-channels': channels, '/notification-deliveries': { items: deliveries, total: 2, has_more: false },
    '/notification-deliveries/d1': deliveries[1],
    '/verification-platforms': platforms.map(p => ({ ...p, revision: 1, enabled: false, has_api_key: false,
      balance: p.config.balance ? '12345678901234567890.123456' : null })),
  }
}

// Measure painted text and controls. Cell edges alone cannot detect padding or a displaced button.
async function measure(selector) {
  await document.fonts.ready
  await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
  const issues = []
  const rect = e => e.getBoundingClientRect()
  const text = e => {
    const range = document.createRange()
    range.selectNodeContents(e)
    return range.getBoundingClientRect()
  }
  const aligned = (name, values) => {
    if (Math.max(...values) - Math.min(...values) > 1) issues.push(name + ' ' + values.join(', '))
  }
  const fits = e => {
    if (e.scrollWidth > e.clientWidth + 1) issues.push((e.className || e.tagName) + ' overflow ' + (e.scrollWidth - e.clientWidth))
  }
  fits(document.documentElement)
  const elements = [...document.querySelectorAll(selector)]
  if (!elements.length) return ['missing ' + selector]
  if (elements[0].matches('table')) {
    const table = elements[0]
    fits(table.parentElement)
    const rows = [...table.tBodies[0].rows]
    if (rows.length < 2) return ['missing comparison rows']
    const grid = getComputedStyle(rows[0]).display === 'grid'
    if ((innerWidth === 1440 && grid) || (innerWidth <= 390 && !grid)) issues.push('unexpected table mode')
    for (const row of rows) {
      for (const cell of row.cells) {
        fits(cell)
        for (const item of cell.querySelectorAll('button, a, [data-slot=badge]')) {
          if (rect(item).right > rect(cell).right + 1 || rect(item).left < rect(cell).left - 1) issues.push('outside cell: ' + item.innerText)
        }
      }
      const action = row.querySelector('[data-column=actions]')
      const controls = [...action.querySelectorAll('button, a')].map(rect)
      aligned('action centers', controls.map(b => b.top + b.height / 2))
      if (grid) {
        const style = getComputedStyle(row)
        aligned('action right', [rect(action).right, rect(row).right - parseFloat(style.paddingRight)])
        if (table.matches('.accounts-table, .site-table, .history-table')) {
          const neighbors = [...row.cells].filter(cell => cell !== action && rect(cell).bottom > rect(action).top && rect(cell).top < rect(action).bottom)
          if (!neighbors.length || neighbors.some(e => rect(e).right > rect(action).left + 1)) issues.push('overlapping or isolated actions')
        } else {
          aligned('action width', [rect(action).width, row.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight)])
        }
        if (table.matches('.accounts-table')) {
          const next = row.querySelector('[data-column=time][data-label="下次执行"]')
          if (!next || !row.querySelector('[aria-label^="账号详情"]')) issues.push('missing time or account details')
          else aligned('account info centers', [next, action, row.querySelector('[data-column=amount]')].map(e => rect(e).top + rect(e).height / 2))
        }
      }
    }
    for (const head of table.tHead.rows[0].cells) {
      const cells = rows.map(row => row.cells[head.cellIndex])
      const column = head.dataset.column
      const edges = grid ? [] : [text(head).right]
      if (column === 'actions') {
        aligned('last action', [...edges, ...cells.map(e => rect([...e.querySelectorAll('button, a')].at(-1)).right)])
      } else if (column === 'count') {
        if (table.matches('.site-table') && grid) {
          aligned('progress', cells.map(e => rect(e.querySelector('.metric-bar')).left))
          if (cells.some(e => rect(e.querySelector('.metric-bar')).height < 2)) issues.push('missing progress bar')
        } else aligned('count', [...edges, ...cells.map(e => text(e.querySelector('button') || e).right)])
      } else if (column === 'amount') {
        const amounts = cells.map(e => e.querySelector('.numeric')).filter(e => e && rect(e).width)
        if (amounts.length < 2) issues.push('missing comparison amounts')
        const amountEdge = table.matches('.accounts-table, .site-accounts-table') && grid ? 'left' : 'right'
        aligned('amount', [...edges, ...amounts.map(e => rect(e)[amountEdge])])
      } else if (column === 'switch' && !grid) {
        const center = b => b.left + b.width / 2
        aligned('switch', [center(text(head)), ...cells.map(e => center(rect(e.querySelector('[role=switch]'))))])
      } else if (column === 'status') {
        const badges = cells.map(e => e.querySelector('[data-slot=badge]')).filter(Boolean)
        const start = badges.map(e => rect(e).left)
        if (start.length && !grid) start.push(text(head).left)
        aligned('badges and heading', start)
      }
    }
    const attention = [...document.querySelectorAll('.attention-panel li [data-slot=badge]')]
    if (table.matches('.site-table') && location.pathname === '/' && attention.length < 2) issues.push('missing attention rows')
    aligned('attention badges', attention.map(e => rect(e).left))
  } else {
    const rows = []
    for (const card of elements) {
      fits(card)
      if (!rows.length || Math.abs(rect(card).top - rect(rows.at(-1)[0]).top) > 1) rows.push([])
      rows.at(-1).push(card)
    }
    if (innerWidth === 1440 && rows[0].length < 2) issues.push('missing adjacent cards')
    const fields = selector === '.platform-form'
      ? { '.platform-heading': 1, '.platform-connection > span:first-child': 2, '.platform-balance > strong': 1, ':scope > .head-actions': 1, '.settings-details': 1 }
      : { '.account-head': 1, '.account-common > div > dt': 3, '.account-details summary': 1, ':scope > .row-actions': 1 }
    for (const row of rows) {
      for (const [field, count] of Object.entries(fields)) {
        const groups = row.map(card => [...card.querySelectorAll(field)].map(child => rect(child).top - rect(card).top))
        if (groups.some(group => group.length !== count)) issues.push('missing ' + field)
        else groups[0].forEach((_, i) => aligned(field, groups.map(values => values[i])))
      }
    }
  }
  return issues
}

// Hold only the first response so measurements don't depend on network timing.
async function holdResponse(page, path, json) {
  const gate = Promise.withResolvers()
  await page.route('**/api/v1' + path, async route => {
    await gate.promise
    await route.fulfill({ json })
  }, { times: 1 })
  return gate.resolve
}

async function controlPositions(page, viewports, ...selectors) {
  const result = []
  for (const width of viewports) {
    await page.setViewportSize({ width, height: 844 })
    const { boxes, overflow } = await page.evaluate(async selectors => {
      await document.fonts.ready
      // History switches between a filter sheet and inline fields on resize.
      await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)))
      const boxes = selectors.map(selector => {
        const element = document.querySelector(selector)
        if (!element) throw new Error('Missing ' + selector + ' at ' + innerWidth + 'px')
        const { left, top, right, height } = element.getBoundingClientRect()
        return { left, top, right, height }
      })
      return { boxes, overflow: document.documentElement.scrollWidth - innerWidth }
    }, selectors)
    assert.ok(overflow <= 1, 'page overflow at ' + width + 'px: ' + overflow)
    result.push({ width, boxes })
  }
  return result
}

async function checkCleanupLayout(page, api) {
  const button = '.cleanup-toolbar > button'
  const positions = () => controlPositions(page, layoutWidths, button, '.page-heading', '.history-panel .filters :is(button, select)')
  await page.locator('.cleanup-toolbar[aria-busy="false"]').waitFor()
  assert.equal(await page.locator('.cleanup-details').count(), 0)
  const before = await positions()
  for (const { width, boxes: [action, heading] } of before) {
    assert.ok(action.right <= heading.right && heading.right - action.right <= 20, 'cleanup right edge at ' + width + 'px')
  }

  const path = '/settings/history-cleanup'
  const job = { id: 'last', state: 'succeeded', trigger: 'automatic', deleted: 12345678, deliveries_deleted: 87654321, skipped: 123456, skip_reasons: { changed: 123456 }, finished_at: 1 }
  const release = await holdResponse(page, path, { ...api[path], last_job: job })
  await page.reload()
  await page.locator('.cleanup-toolbar[aria-busy="true"]').waitFor()
  assert.deepEqual(await positions(), before, 'cleanup and filter positions while loading')
  release()
  const summary = page.locator('.cleanup-details summary')
  await summary.waitFor()
  assert.match(await summary.innerText(), /签到 12345678 条 · 投递 87654321 条/)
  assert.deepEqual(await positions(), before, 'cleanup and filter positions after loading')
  await summary.click()
  await page.locator('.cleanup-result').filter({ hasText: '投递 87654321 条' }).waitFor()
  const buttons = before.map(({ width, boxes }) => ({ width, boxes: [boxes[0]] }))
  assert.deepEqual(await controlPositions(page, layoutWidths, button), buttons, 'cleanup button with expanded details')

  const failed = { ...api[path], last_job: { ...job, state: 'failed' } }
  await page.route('**/api/v1' + path, route => route.fulfill({ json: failed }), { times: 1 })
  await page.reload()
  await page.locator('.history-toolbar').getByRole('alert').waitFor()
  assert.deepEqual(await controlPositions(page, layoutWidths, button), buttons, 'cleanup button with failure alert')
}

async function checkUpdateLayout(page, api) {
  const data = api['/overview']
  const version = 'v0.3.6-rc.1+20261225'
  const overview = await holdResponse(page, '/overview', {
    ...data, system: { ...data.system, version }, sites: [{ ...data.sites[0], name: '超长站点名称'.repeat(10) }],
  })
  const update = await holdResponse(page, '/system/update', {
    ...api['/system/update'], current_version: version, comparison: 'outdated', has_update: true, release: { tag_name: 'v0.4.0' },
  })
  // Apply both response gates before navigating so an earlier load cannot consume them.
  await page.goto('/sites/s')
  const trigger = page.locator('.sidebar-version')
  await trigger.waitFor({ state: 'attached' })
  const positions = () => controlPositions(page, layoutWidths,
    '.update-trigger', '.update-trigger svg', '.sidebar-version', '.topbar [aria-label="刷新数据"]')
  const before = await positions()
  overview()
  await trigger.getByText(version, { exact: true }).waitFor({ state: 'attached' })
  assert.ok((await trigger.getAttribute('title')).includes(version), 'full current version in tooltip')
  assert.deepEqual(await positions(), before, 'topbar while waiting for the update check')
  update()
  await trigger.getByText('v0.4.0', { exact: true }).waitFor({ state: 'attached' })
  await page.locator('.update-trigger-dot').waitFor({ state: 'attached' })
  assert.deepEqual(await positions(), before, 'topbar with an update available')
}

async function checkProxyLayout(page, api) {
  const overview = api['/overview']
  const [proxy] = overview.proxies
  await page.route('**/api/v1/overview', route => route.fulfill({ json: { ...overview, proxies: [{ ...proxy, location: null }] } }), { times: 1 })
  const settings = await holdResponse(page, '/settings', api['/settings'])
  const reading = {
    ...proxy.location, observed_at: overview.as_of, region: 'California', city: 'San Francisco',
    exit_ip: '2001:db8:1234:5678:9abc:def0:1234:5678',
  }
  const location = await holdResponse(page, '/proxies/p1/location/refresh', reading)
  await page.reload()
  await page.getByRole('button', { name: '正在定位' }).waitFor()
  assert.ok(await page.locator('#user-agent').isDisabled())
  const positions = () => controlPositions(page, layoutWidths, '.proxy-panel .panel-heading button', '.proxy-table .row-actions button')
  const before = await positions()
  settings()
  await page.locator('#user-agent:enabled').waitFor()
  assert.equal(await page.locator('#user-agent').inputValue(), api['/settings'].user_agent)
  assert.deepEqual(await positions(), before, 'proxy actions after loading request settings')
  location()
  await page.locator('.proxy-location-details').waitFor()
  assert.deepEqual(await positions(), before, 'proxy actions after resolving location')

  await page.setViewportSize({ width: 320, height: 844 })
  await page.locator('.proxy-location-details summary').click()
  const result = page.locator('.proxy-location')
  await result.getByText(reading.exit_ip, { exact: true }).waitFor()
  await result.getByText(reading.city, { exact: false }).waitFor()
  assert.ok(await result.evaluate(element => [...element.children].every(child => child.scrollWidth <= child.clientWidth + 1)),
    'expanded location must show the full city and IPv6 address')
}

export async function checkAlignment(browser, baseURL) {
  const context = await browser.newContext({ baseURL, reducedMotion: 'reduce', viewport: { width: 1440, height: 1000 } })
  try {
    const page = await context.newPage()
    page.setDefaultTimeout(8000)
    const api = fixtures(), errors = []
    page.on('pageerror', error => errors.push(String(error)))
    await page.route('**/api/v1/**', route => {
      const path = new URL(route.request().url()).pathname.slice('/api/v1'.length)
      if (path.endsWith('/icon')) return route.fulfill({ status: 204 })
      if (!(path in api)) errors.push('Unexpected request: ' + path)
      return route.fulfill({ json: api[path] ?? {} })
    })
    async function check(selector, width) {
      await page.setViewportSize({ width, height: 1000 })
      const issues = await page.evaluate(measure, selector)
      assert.deepEqual(issues, [], selector + ' at ' + width + 'px: ' + issues.join('; '))
    }
    async function visit(route, selector, button) {
      await page.goto('/' + route)
      if (button) await page.getByRole('button', { name: button, exact: true }).click()
      await page.locator(selector).first().waitFor()
      for (const width of widths) await check(selector, width)
    }
    await visit('accounts', '.accounts-table')
    await check('.accounts-table', 1081)
    await page.emulateMedia({ colorScheme: 'dark' })
    await page.getByRole('button', { name: '收起侧边栏' }).click()
    await page.waitForFunction(() => getComputedStyle(document.querySelector('.accounts-table tbody tr')).display === 'table-row')
    await check('.accounts-table', 1081)
    await page.getByRole('button', { name: '展开侧边栏' }).click()
    await page.emulateMedia({ colorScheme: 'light' })
    await visit('sites', '.site-table')
    const plan = page.locator('.site-table .site-plan button').last()
    assert.match(await plan.innerText(), /23:55–次日 00:10/)
    await plan.click()
    await page.locator('.value-details:popover-open').getByText(/随机延迟 0–15 分钟/).waitFor()
    await page.keyboard.press('Escape')
    await visit('sites/s', '.account-card')
    await page.locator('.account-details summary').nth(1).click()
    await page.locator('.account-details').nth(1).getByText('签到计划').waitFor()
    await check('.account-card', 1440)
    await page.locator('.account-card').first().getByRole('button', { name: '测试会话' }).click()
    await page.locator('.account-diag').waitFor()
    await check('.account-card', 1440)
    await page.getByRole('button', { name: '清除测试结果' }).click()
    await visit('sites/s', '.site-accounts-table', '列表视图')
    await visit('runs', '.history-table')
    const history = await page.locator('.history-table tbody').innerText()
    assert.match(history, /\$0\.12\s*（按当前比例）/)
    assert.match(history, /1,000,000 quota\s*（美元换算比例不可用）/)
    assert.match(history, /自定义积分/)
    const preciseReward = page.getByRole('button', { name: /签到奖励，\$0\.12/ })
    await preciseReward.click()
    await page.locator('[popover]:popover-open').getByText('$0.123456', { exact: true }).waitFor()
    await page.keyboard.press('Escape')
    await checkCleanupLayout(page, api)
    await visit('', '.site-table')
    await visit('settings/network', '.proxy-table')
    await checkProxyLayout(page, api)
    await visit('settings/notifications', '.channel-table')
    await visit('settings/notifications', '.notification-history .notification-table', '投递历史')
    const retry = page.getByRole('button', { name: '重投', exact: true })
    await retry.focus()
    await page.keyboard.press('Tab')
    await page.getByRole('button', { name: '详情', exact: true }).and(page.locator(':focus')).press('Enter')
    await page.getByRole('dialog').getByText('d1', { exact: true }).waitFor()
    await page.keyboard.press('Escape')
    await visit('settings/verification', '.platform-form')
    const form = page.locator('.platform-form').first()
    await form.getByRole('button', { name: '连接详情', exact: true }).click()
    await form.locator('.settings-details-content').waitFor()
    await check('.platform-form', 1440)
    await check('.platform-form', 390)
    await check('.platform-form', 320)
    await checkUpdateLayout(page, api)
    assert.deepEqual(errors, [])
    console.log('PASS: 8 table views at 12 widths, cleanup, update and proxy loading at ' + layoutWidths.length + ' widths, column edges, sidebar resizing, keyboard order and adjacent cards.')
  } finally {
    await context.close()
  }
}
