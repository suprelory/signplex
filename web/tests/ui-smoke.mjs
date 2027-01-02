import assert from 'node:assert/strict'
import { spawn, execFileSync } from 'node:child_process'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import { checkPerformance } from './ui-performance.mjs'
import { checkLists } from './ui-lists.mjs'
import { checkAlignment } from './ui-alignment.mjs'
import { checkChunkLoading } from './ui-chunk-loading.mjs'
import { checkSettings } from './ui-settings.mjs'
import { checkVerification } from './ui-verification.mjs'
import { checkAnyRouter } from './ui-anyrouter.mjs'
import { checkDarkMode } from './ui-dark-mode.mjs'
import { checkCustomHTTP } from './ui-custom-http.mjs'
import { checkSessionActivity } from './ui-session-activity.mjs'
import { checkSystemUpdate } from './ui-update.mjs'

// Run against the production assets embedded in a fresh, isolated Go instance.
const root = fileURLToPath(new URL('../../', import.meta.url))
const directory = await mkdtemp(join(tmpdir(), 'signplex-ui-'))
const binary = join(directory, process.platform === 'win32' ? 'signplex.exe' : 'signplex')
const adminToken = 'ui-smoke-admin-token'
let server, browser
try {
  execFileSync('go', ['build', '-mod=readonly', '-o', binary, './cmd/signplex'], { cwd: root, stdio: 'inherit' })
  server = spawn(binary, [], {
    cwd: directory,
    windowsHide: true,
    env: {
      ...process.env,
      SIGNPLEX_LISTEN: '127.0.0.1:0',
      SIGNPLEX_DATA_DIR: join(directory, 'data'),
      SIGNPLEX_ADMIN_TOKEN: adminToken,
      SIGNPLEX_KEY_FILE: '',
      SIGNPLEX_UPDATE_CHECK: 'false',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  const baseURL = await new Promise((resolve, reject) => {
    const timeout = setTimeout(() => reject(new Error('Server startup timed out')), 15000)
    let output = ''
    server.stdout.on('data', chunk => {
      output += chunk
      const match = output.match(/http:\/\/127\.0\.0\.1:\d+/)
      if (match) { clearTimeout(timeout); resolve(match[0]) }
    })
    server.once('error', error => { clearTimeout(timeout); reject(error) })
    server.once('exit', code => { clearTimeout(timeout); reject(new Error(`Server exited: ${code}`)) })
  })
  browser = await chromium.launch({
    headless: true,
    ...(process.env.SIGNPLEX_TEST_BROWSER ? { executablePath: process.env.SIGNPLEX_TEST_BROWSER } : {}),
  })
  const context = await browser.newContext({ baseURL, viewport: { width: 1440, height: 1000 }, reducedMotion: 'reduce' })
  const page = await context.newPage()
  page.setDefaultTimeout(10000)
  const errors = [], warnings = [], nativeDialogs = [], styleViolations = []
  await page.exposeFunction('reportStyleViolation', directive => styleViolations.push(directive))
  await page.addInitScript(() => {
    document.addEventListener('securitypolicyviolation', event => {
      if (event.effectiveDirective.startsWith('style-src') || event.effectiveDirective === 'font-src') window.reportStyleViolation(event.effectiveDirective)
    })
  })
  page.on('pageerror', error => errors.push(String(error)))
  page.on('console', event => { if (event.type() === 'warning') warnings.push(event.text()) })
  page.on('dialog', async dialog => { nativeDialogs.push(dialog.message()); await dialog.dismiss() })
  await page.route('**/api/v1/sites/*/icon*', route => route.fulfill({ status: 204 }))
  await page.goto('/sites')
  // A cached pre-upgrade /mark.svg must not be used by the favicon or the login page.
  const favicon = await page.locator('link[rel="icon"]').getAttribute('href')
  assert.match(favicon, /^\/assets\/mark-[\w-]+\.svg$/)
  const loginBrand = page.locator('.brand img').first()
  await loginBrand.evaluate(img => img.decode())
  assert.equal(await loginBrand.evaluate(img => img.currentSrc), new URL(favicon, baseURL).href)
  async function login() {
    await page.getByLabel('管理令牌', { exact: true }).fill(adminToken)
    await page.getByRole('button', { name: '登录工作区', exact: true }).click()
    await page.getByRole('heading', { name: '登录管理面板', exact: true }).waitFor({ state: 'detached' })
  }
  await page.getByLabel('管理令牌', { exact: true }).fill('invalid-token')
  await page.getByRole('button', { name: '登录工作区', exact: true }).click()
  await page.getByRole('alert').filter({ hasText: '管理令牌不正确' }).waitFor()
  await login()
  const sidebarBrand = page.locator('.sidebar .brand img')
  await sidebarBrand.evaluate(img => img.decode())
  assert.equal(await sidebarBrand.evaluate(img => img.currentSrc), new URL(favicon, baseURL).href)
  assert.ok((await context.cookies()).some(cookie => cookie.name === 'signplex_session' && cookie.httpOnly))

  // Native validation and Radix's form input must agree on the HTTP consent value.
  const bodyWidth = () => page.locator('body').evaluate(body => body.clientWidth)
  const unlockedWidth = await bodyWidth()
  await page.getByRole('button', { name: '添加站点', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await page.waitForFunction(() => getComputedStyle(document.body).overflowY === 'hidden')
  assert.equal(await bodyWidth(), unlockedWidth, 'locking scroll moved the page')
  assert.equal(await dialog.locator('form :is(input, select, textarea)').first().getAttribute('id'), 'site-kind')
  await dialog.getByLabel('站点名称', { exact: true }).fill('组件回归站点')
  await dialog.getByLabel('站点地址', { exact: true }).fill('http://ui-test.invalid')
  const cronMode = dialog.getByRole('button', { name: 'Cron', exact: true })
  const cron = dialog.getByLabel('Cron 表达式')
  const delay = dialog.locator('[name=random_delay_minutes]')
  const preview = dialog.locator('.cron-preview')
  const previewPath = '**/api/v1/schedule/preview'
  const requests = []
  let releasePreview
  const previewGate = new Promise(resolve => { releasePreview = resolve })
  await page.route(previewPath, async route => {
    const input = route.request().postDataJSON()
    requests.push(input)
    if (input.cron === '0 8 * * MON-FRI') {
      await previewGate
      return route.fulfill({ status: 400, json: { error: '过期响应' } })
    }
    if (input.cron === '0 0 1 1 *') return route.fulfill({ status: 503, json: {} })
    await route.continue()
  })
  await cronMode.click()
  await cron.fill('0 8')
  await cron.fill('55 23 29 2 *')
  await preview.filter({ hasText: /02\/29 23:55/ }).waitFor()
  assert.deepEqual(requests, [{ cron: '55 23 29 2 *', timezone: 'Asia/Shanghai', random_delay_minutes: 0 }])
  await delay.fill('20')
  await preview.filter({ hasText: /23:55 至 .*03\/01 00:15/ }).waitFor()
  const zone = dialog.getByRole('combobox', { name: '站点时区' })
  await zone.fill('Invalid/Timezone')
  await preview.filter({ hasText: '无效时区' }).waitFor()
  await zone.fill('Asia/Shanghai')
  await dialog.getByRole('option', { name: /^Asia\/Shanghai / }).click()
  await preview.filter({ hasText: /23:55 至 .*03\/01 00:15/ }).waitFor()
  const pending = page.waitForRequest(previewPath)
  await cron.fill('0 8 * * MON-FRI')
  const oldRequest = await pending
  await cron.fill('0 8 * * 7')
  await preview.filter({ hasText: '无效 cron' }).waitFor()
  releasePreview()
  assert.equal(await oldRequest.response(), null, 'obsolete preview was not aborted')
  assert.match(await preview.innerText(), /无效 cron/)
  await dialog.getByRole('button', { name: '每天', exact: true }).click()
  assert.equal(await preview.count(), 0)
  await delay.fill('0')
  await cronMode.click()
  await cron.fill('0 0 1 1 *')
  await preview.filter({ hasText: '预览暂不可用' }).waitFor()
  await page.unroute(previewPath)
  assert.equal(await dialog.locator('form').evaluate(form => form.checkValidity()), false)
  await dialog.getByRole('checkbox', { name: '允许通过明文 HTTP 发送账号凭据' }).check()
  assert.equal(await dialog.locator('form').evaluate(form => new FormData(form).get('allow')), 'on')
  assert.equal(await dialog.locator('form').evaluate(form => form.checkValidity()), true)

  let releaseSave, submitted
  const saveGate = new Promise(resolve => { releaseSave = resolve })
  await page.route('**/api/v1/sites', async route => {
    if (route.request().method() !== 'POST') return route.continue()
    submitted = route.request().postDataJSON()
    await saveGate
    await route.fulfill({ response: await route.fetch() })
  })
  await dialog.getByRole('button', { name: '创建站点', exact: true }).click()
  try {
    await dialog.getByRole('button', { name: '保存中…', exact: true }).waitFor()
    await page.keyboard.press('Escape')
    assert.equal(await dialog.count(), 1)
    assert.equal(await dialog.getByRole('button', { name: '关闭', exact: true }).isDisabled(), true)
  } finally { releaseSave() }
  await dialog.waitFor({ state: 'detached' })
  await page.waitForFunction(() => getComputedStyle(document.body).overflowY !== 'hidden')
  assert.equal(submitted.allow_http, true)
  await page.unroute('**/api/v1/sites')
  await page.locator('[data-sonner-toast]').filter({ hasText: '站点已创建' }).waitFor()
  assert.equal(await page.locator('[data-sonner-toaster]').evaluate(e => getComputedStyle(e).position), 'fixed')
  await page.getByRole('heading', { name: '组件回归站点', exact: true }).waitFor()
  const sitePath = new URL(page.url()).pathname
  assert.ok(sitePath.startsWith('/sites/'))
  const paused = await context.request.patch('/api/v1' + sitePath, { data: { enabled: false } })
  assert.ok(paused.ok())

  // Attached accounts lock the site kind only. HTTP consent is specific to the new address.
  const added = await context.request.post('/api/v1' + sitePath + '/accounts', { data: { name: '改址回归账号', token: 'ui-test-token' } })
  assert.ok(added.ok())
  await page.reload()
  const account = page.getByRole('heading', { name: '改址回归账号', exact: true })
  await account.waitFor()
  const editSite = page.getByRole('button', { name: '编辑站点', exact: true })
  const address = dialog.getByLabel('站点地址', { exact: true })
  const httpConsent = dialog.getByRole('checkbox', { name: '允许通过明文 HTTP 发送账号凭据' })
  await editSite.click()
  assert.ok(await dialog.getByLabel('站点类型', { exact: true }).isDisabled())
  assert.ok(await address.isEditable())
  assert.equal(await httpConsent.count(), 0)
  await address.fill('http://moved.invalid')
  assert.equal(await httpConsent.isChecked(), false)
  assert.equal(await dialog.locator('form').evaluate(form => form.checkValidity()), false)
  await httpConsent.check()
  await address.fill('http://moved.invalid/app')
  assert.equal(await httpConsent.isChecked(), false)
  await address.fill('https://moved.invalid/app/')
  assert.equal(await httpConsent.count(), 0)
  await dialog.getByText(/新地址发送凭据/).waitFor()
  await dialog.getByRole('button', { name: '保存设置', exact: true }).click()
  await dialog.waitFor({ state: 'detached' })
  await page.getByText('https://moved.invalid/app', { exact: true }).waitFor()
  await page.reload()
  await account.waitFor()
  await editSite.click()
  assert.equal(await address.inputValue(), 'https://moved.invalid/app')
  await dialog.getByRole('button', { name: '取消', exact: true }).click()
  await dialog.waitFor({ state: 'detached' })

  // A paused site keeps each account's own setting, across card and table views.
  const siteSwitch = page.getByRole('switch', { name: '启用站点 组件回归站点', exact: true })
  const accountSwitch = page.getByRole('switch', { name: '启用账号 改址回归账号', exact: true })
  const waitForSwitch = (control, checked) => control.and(page.locator(`[aria-checked="${checked}"]:enabled`)).waitFor()
  assert.equal(await siteSwitch.isChecked(), false)
  assert.equal(await accountSwitch.isChecked(), true)
  assert.equal(await page.locator('.account-card').getByRole('button', { name: '立即签到' }).isDisabled(), true)
  assert.doesNotMatch(await page.locator('.account-head').innerText(), /已启用|已暂停/)
  assert.doesNotMatch(await page.locator('.site-strip').innerText(), /已启用|已暂停/)
  await accountSwitch.press('Space')
  await waitForSwitch(accountSwitch, false)
  await page.getByRole('button', { name: '列表视图' }).click()
  const accountTable = page.getByRole('table', { name: '站内账号列表' })
  await accountTable.getByRole('columnheader', { name: '启用', exact: true }).waitFor()
  await accountTable.getByRole('columnheader', { name: '今日状态' }).waitFor()
  assert.equal(await accountTable.locator('[data-label="启用"]').innerText(), '')
  assert.equal(await accountSwitch.isChecked(), false)
  await accountTable.getByRole('button', { name: /更多操作/ }).click()
  await page.getByRole('menuitem', { name: '删除账号' }).waitFor()
  assert.equal(await page.getByRole('menuitem', { name: /启用|暂停/ }).count(), 0)
  await page.keyboard.press('Escape')
  await page.getByRole('menu').waitFor({ state: 'hidden' })

  // Keep the account off while enabling its site, then check the mobile label and detail page.
  await page.goto('/')
  const siteTable = page.locator('.site-table')
  await siteTable.getByRole('columnheader', { name: '启用', exact: true }).waitFor()
  assert.equal(await siteTable.locator('[data-label="启用"]').innerText(), '')
  await siteSwitch.click()
  await waitForSwitch(siteSwitch, true)
  await page.getByRole('link', { name: '管理站点', exact: true }).click()
  await page.getByRole('heading', { name: '站点与账号', exact: true }).waitFor()
  await page.setViewportSize({ width: 390, height: 844 })
  assert.equal(await siteSwitch.isChecked(), true)
  assert.equal(await siteTable.locator('[data-label="启用"]').evaluate(cell => getComputedStyle(cell, '::before').content), 'none')
  assert.equal(await siteSwitch.getAttribute('title'), '暂停站点 组件回归站点')
  assert.ok(await siteTable.evaluate(table => table.parentElement.scrollWidth <= table.parentElement.clientWidth))
  await siteTable.getByRole('link', { name: '管理 组件回归站点' }).click()
  await account.waitFor()
  assert.equal(await siteSwitch.isChecked(), true)
  assert.equal(await accountSwitch.isChecked(), false)
  await siteSwitch.click()
  await waitForSwitch(siteSwitch, false)
  await page.getByText('站点已暂停，所有账号停止自动签到。').waitFor()
  await page.getByRole('button', { name: '列表视图' }).click()
  await accountTable.getByRole('button', { name: /更多操作/ }).waitFor()
  assert.ok(await accountTable.evaluate(table => table.parentElement.scrollWidth <= table.parentElement.clientWidth + 1))
  assert.equal(await accountTable.locator('[data-column="switch"][data-label]').evaluate(cell => getComputedStyle(cell, '::before').content), '"启用"')
  await page.setViewportSize({ width: 1440, height: 1000 })
  await accountTable.getByRole('switch').click()
  await waitForSwitch(accountSwitch, true)
  assert.equal(await accountTable.getByRole('button', { name: '立即签到', exact: true }).isDisabled(), true)
  await accountTable.getByText('已暂停', { exact: true }).waitFor()

  // The cancel button gets focus; a rejected deletion stays open and can be retried.
  const more = page.getByRole('button', { name: '更多操作，组件回归站点', exact: true })
  const remove = page.getByRole('menuitem', { name: '删除站点', exact: true })
  await more.press('ArrowDown')
  await remove.waitFor()
  assert.equal(await page.getByRole('menuitem', { name: /启用|暂停/ }).count(), 0)
  await page.keyboard.press('End')
  await remove.and(page.locator(':focus')).press('Enter')
  const confirm = page.getByRole('alertdialog')
  await confirm.getByRole('button', { name: '取消', exact: true }).and(page.locator(':focus')).waitFor()
  await confirm.getByRole('button', { name: '取消', exact: true }).click()
  await confirm.waitFor({ state: 'detached' })
  await more.and(page.locator(':focus')).waitFor()
  await more.click()
  await remove.click()
  let releaseDelete, deletes = 0
  const deleteGate = new Promise(resolve => { releaseDelete = resolve })
  const deletePattern = '**/api/v1' + sitePath
  await page.route(deletePattern, async route => {
    if (route.request().method() !== 'DELETE') return route.continue()
    deletes++
    await deleteGate
    await route.fulfill({ status: 409, json: { error: '测试：任务正在执行，请稍后重试' } })
  })
  await confirm.getByRole('button', { name: '确认删除站点', exact: true }).click()
  try {
    await confirm.getByRole('button', { name: '处理中…', exact: true }).waitFor()
    await page.keyboard.press('Escape')
    assert.equal(await confirm.count(), 1)
    assert.equal(await confirm.getByRole('button', { name: '取消', exact: true }).isDisabled(), true)
  } finally { releaseDelete() }
  await confirm.getByRole('alert').filter({ hasText: '任务正在执行' }).waitFor()
  assert.equal(deletes, 1)
  await page.unroute(deletePattern)
  await confirm.getByRole('button', { name: '确认删除站点', exact: true }).click()
  await confirm.waitFor({ state: 'detached' })
  await page.getByRole('heading', { name: '站点与账号', exact: true }).waitFor()
  const overview = await context.request.get('/api/v1/overview')
  assert.equal((await overview.json()).sites.length, 0)

  // Sidebar motion is desktop-only. Mobile content needs the full width on the first frame.
  const layoutMotion = () => page.evaluate(() => ['.sidebar', '.workspace'].map(selector =>
    getComputedStyle(document.querySelector(selector)).transitionDuration.split(',').some(value => parseFloat(value) > 0)))
  assert.deepEqual(await layoutMotion(), [false, false])
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  assert.deepEqual(await layoutMotion(), [true, true])
  await page.setViewportSize({ width: 390, height: 844 })
  assert.equal(await page.locator('.workspace').evaluate(el => getComputedStyle(el).marginLeft), '0px')
  assert.deepEqual(await layoutMotion(), [false, false])
  await page.emulateMedia({ reducedMotion: 'reduce' })

  // Mobile portals must stay within the viewport and retain keyboard focus.
  for (const [route, button] of [['/sites', '添加站点'], ['/runs', '批量清理'], ['/settings/notifications', '添加渠道']]) {
    await page.goto(route)
    const trigger = page.getByRole('button', { name: button, exact: true })
    await trigger.click()
    await dialog.waitFor()
    if (route === '/sites') {
      const kind = dialog.getByLabel('站点类型', { exact: true })
      assert.deepEqual(await kind.selectOption({ label: 'Custom' }), ['custom-http'])
      const submit = dialog.getByRole('button', { name: '创建站点', exact: true })
      for (const scrollTop of [0, 300]) {
        await dialog.evaluate((el, offset) => { el.scrollTop = offset }, scrollTop)
        const rect = await submit.boundingBox()
        const frame = await dialog.boundingBox()
        assert.ok(rect.y >= frame.y && rect.y + rect.height <= frame.y + frame.height + 1)
      }
      await dialog.evaluate(el => { el.scrollTop = 0 })
    }
    const box = await dialog.boundingBox()
    assert.ok(box.x >= 0 && box.y >= 0 && box.x + box.width <= 391 && box.y + box.height <= 845)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
    for (let i = 0; i < 8; i++) {
      await page.keyboard.press('Tab')
      assert.equal(await dialog.evaluate(e => e.contains(document.activeElement)), true)
    }
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'detached' })
    await trigger.and(page.locator(':focus')).waitFor()
  }

  // A legacy bookmark is replaced in place. In-app history must keep the same document.
  await page.setViewportSize({ width: 1440, height: 1000 })
  await page.goto('/#/schedule?status=done')
  await page.getByRole('heading', { name: '账号总览', exact: true }).waitFor()
  assert.equal(page.url(), baseURL + '/accounts?status=done')
  const timeOrigin = await page.evaluate(() => performance.timeOrigin)
  const sitesLink = page.locator('.side-nav a[href="/sites"]')
  await sitesLink.click()
  assert.equal(await page.evaluate(() => performance.timeOrigin), timeOrigin)
  // Store lifetime follows authentication, while route changes dismiss overlays.
  await page.getByRole('button', { name: '添加站点', exact: true }).click()
  await page.goBack()
  await dialog.waitFor({ state: 'detached' })
  await page.getByRole('heading', { name: '账号总览', exact: true }).waitFor()
  assert.equal(page.url(), baseURL + '/accounts?status=done')
  const seeded = await context.request.post('/api/v1/sites', { data: {
    name: '会话状态回归', base_url: 'https://session-test.invalid', timezone: 'UTC', default_cron: '0 0 1 1 *',
  } })
  assert.ok(seeded.ok())
  await page.goForward()
  await page.getByRole('heading', { name: '站点与账号', exact: true }).waitFor()
  assert.equal(page.url(), baseURL + '/sites')
  await page.getByRole('button', { name: '刷新数据', exact: true }).click()
  await page.getByRole('link').filter({ hasText: '会话状态回归' }).waitFor()
  await page.getByRole('button', { name: '添加站点', exact: true }).click()
  await dialog.getByLabel('站点名称', { exact: true }).fill('过期会话草稿')
  await context.clearCookies()
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')))
  await page.getByRole('heading', { name: '登录管理面板', exact: true }).waitFor()
  assert.equal(await dialog.count(), 0)
  assert.equal(await page.locator('[data-sonner-toast]').count(), 0)

  let releaseOverview
  const overviewGate = new Promise(resolve => { releaseOverview = resolve })
  await page.route('**/api/v1/overview', async route => {
    await overviewGate
    await route.fulfill({ response: await route.fetch() })
  })
  await login()
  try {
    await page.getByText('正在读取工作区…', { exact: true }).waitFor()
    assert.equal(await page.getByText('会话状态回归', { exact: true }).count(), 0)
  } finally { releaseOverview() }
  await page.getByRole('link').filter({ hasText: '会话状态回归' }).waitFor()
  await page.unroute('**/api/v1/overview')
  await page.getByRole('button', { name: '添加站点', exact: true }).click()
  assert.equal(await dialog.getByLabel('站点名称', { exact: true }).inputValue(), '')
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'detached' })
  await page.locator('.sidebar').getByRole('button', { name: '退出登录', exact: true }).click()
  await page.getByRole('heading', { name: '登录管理面板', exact: true }).waitFor()
  assert.equal((await (await context.request.get('/api/v1/session')).json()).authenticated, false)
  assert.equal(await page.evaluate(() => localStorage.length + sessionStorage.length), 0)
  await login()
  await page.getByRole('link').filter({ hasText: '会话状态回归' }).waitFor()
  assert.deepEqual(errors, [])
  assert.deepEqual(warnings, [])
  assert.deepEqual(nativeDialogs, [])
  assert.deepEqual(styleViolations, [], 'runtime styles or fonts violated the production CSP')
  console.log('UI smoke checks passed: authentication/expiry/logout, store reset/navigation, form validation/submission, pending guards, destructive cancel/error/retry, toast layout and mobile focus/overflow.')
  await checkPerformance(browser, baseURL, adminToken)
  await checkLists(browser, baseURL)
  await checkAlignment(browser, baseURL)
  await checkChunkLoading(browser, baseURL, adminToken)
  await checkSettings(browser, baseURL, adminToken)
  await checkVerification(browser, baseURL, adminToken)
  await checkAnyRouter(browser, baseURL, adminToken)
  await checkCustomHTTP(browser, baseURL, adminToken)
  await checkSessionActivity(browser, baseURL, adminToken)
  await checkDarkMode(browser, baseURL, adminToken)
  await checkSystemUpdate(browser, baseURL, adminToken)
} finally {
  if (browser) await browser.close()
  if (server && server.exitCode === null) {
    const exited = new Promise(resolve => server.once('exit', resolve))
    server.kill()
    await exited
  }
  await rm(directory, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 })
}
