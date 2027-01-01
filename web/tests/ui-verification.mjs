import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

// Only the admin API of the temporary test instance is used here.
export async function checkVerification(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL, viewport: { width: 1280, height: 840 }, reducedMotion: 'reduce', acceptDownloads: true })
  try {
    if (adminToken) await context.request.post('/api/v1/session', { data: { token: adminToken } })
    const page = await context.newPage()
    page.setDefaultTimeout(6000)
    const errors = []
    page.on('pageerror', err => errors.push(String(err)))
    page.on('console', event => { if (event.type() === 'warning') errors.push(event.text()) })
    const traffic = []
    page.on('request', req => {
      const path = new URL(req.url()).pathname
      if (/^\/assets\/custom-http-.*\.js$/.test(path)) errors.push('验证平台加载了自定义 HTTP 表单 ' + path)
      if (path === '/api/v1/overview' || path.startsWith('/api/v1/verification-platforms')) {
        traffic.push(req.method() + ' ' + path.slice(7))
      }
    })
    const list = async () => (await context.request.get('/api/v1/verification-platforms')).json()
    const dialog = page.getByRole('dialog')
    const button = (name, parent = page) => parent.getByRole('button', { name, exact: true })
    const input = name => dialog.locator('[name="' + name + '"]')
    const card = name => page.getByRole('article', { name, exact: true })
    async function menu(name, action) {
      await button('更多操作 ' + name).click()
      await page.getByRole('menuitem', { name: action, exact: true }).click()
    }
    async function save() {
      await button('保存平台', dialog).click()
      await dialog.waitFor({ state: 'hidden' })
    }
    await page.goto('/#/settings/verification')
    await page.getByText('还没有验证平台', { exact: true }).waitFor()
    traffic.length = 0
    await button('添加平台').click()
    const first = '自定义服务'
    await input('name').fill(first)
    await dialog.getByLabel('API 根地址').fill('https://example.invalid/root/')
    await input('api_key').fill('private-test-placeholder')
    await input('create_path').fill('/create')
    await input('poll_path').fill('/query')
    await input('interval').fill('90')
    assert.equal(await input('interval').evaluate(el => el.validity.rangeOverflow), true)
    await input('interval').fill('60')
    assert.equal(await input('interval').evaluate(el => el.checkValidity()), true)
    await input('poll_query_key').evaluate(el => { el.closest('details').open = true })
    await input('poll_query_key').fill('custom_get')
    await input('poll_query_value').fill('draft')
    await input('poll_method').selectOption('POST')
    await input('poll_auth').selectOption('json')
    await input('poll_key').fill('secret')
    const json = input('poll_json')
    const valid = await json.inputValue()
    await json.fill('{')
    const params = json.locator('xpath=ancestor::details')
    await button('添加查询参数', params).click()
    await input('poll_query_key').fill('custom_post')
    await input('poll_query_value').fill('post_value')
    await input('poll_method').selectOption('GET')
    assert.equal(await input('poll_query_key').inputValue(), 'custom_get')
    assert.equal(await input('poll_query_value').inputValue(), 'draft')
    assert.equal(await input('poll_auth').inputValue(), 'bearer')
    await input('poll_method').selectOption('POST')
    assert.equal(await input('poll_query_key').inputValue(), 'custom_post')
    assert.equal(await input('poll_query_value').inputValue(), 'post_value')
    assert.equal(await input('poll_auth').inputValue(), 'json')
    assert.equal(await input('poll_key').inputValue(), 'secret')
    assert.equal(await json.inputValue(), '{')
    await dialog.getByRole('switch', { name: '支持配额查询' }).click()
    assert.equal(await dialog.getByText('配额明细', { exact: true }).count(), 0)
    for (const name of ['unit', 'limits', 'expires_field']) assert.equal(await input(name).count(), 0)
    await input('balance_path').fill('/balance')
    await input('balance_field').fill('data.remaining')
    await dialog.getByLabel('连接测试方式').selectOption('balance')
    await dialog.getByRole('switch', { name: '支持配额查询' }).click()
    assert.equal(await dialog.getByLabel('连接测试方式').inputValue(), 'none')
    await dialog.getByRole('switch', { name: '支持配额查询' }).click()
    assert.equal(await input('balance_path').inputValue(), '/balance')
    await dialog.getByLabel('连接测试方式').selectOption('custom')
    await input('health_path').fill('/status')
    for (const width of [1280, 390, 320]) {
      await page.setViewportSize({ width, height: 840 })
      assert.equal(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth + 1), true)
    }
    await button('保存平台', dialog).click()
    await dialog.getByText(/请求体需要有效的 JSON/).waitFor()
    assert.deepEqual(traffic, [], '本地校验失败不应触发任何平台或总览请求')
    await json.fill(valid)
    const create = page.waitForRequest(req => req.method() === 'POST' && req.url().endsWith('/api/v1/verification-platforms'))
    await save()
    assert.deepEqual(Object.keys((await create).postDataJSON().config.balance).sort(), ['field', 'request'])
    await card(first).waitFor()
    assert.equal(await card(first).locator('.platform-balance > strong').textContent(), '暂无读数')
    const [p] = await list()
    assert.equal(p.balance, null)
    assert.equal(p.config.poll.json.id, '{{task_id}}')
    assert.deepEqual(p.config.poll.query, { custom_post: 'post_value' })
    assert.equal(p.config.poll.auth, 'json')
    assert.equal(p.config.balance.request.path, '/balance')
    assert.equal(p.config.balance.field, 'data.remaining')
    assert.equal(p.config.test.request.path, '/status')
    assert.equal(p.base_url, 'https://example.invalid/root')
    assert.ok(p.has_api_key)
    assert.equal(p.enabled, false)
    assert.deepEqual(traffic.splice(0), ['POST /verification-platforms'])

    // Delay a manual refresh until after the rename has already been saved.
    const release = Promise.withResolvers()
    await page.route('**/api/v1/verification-platforms', async route => {
      await release.promise
      await route.fulfill({ json: [p] })
    }, { times: 1 })
    const refresh = page.waitForRequest('**/api/v1/verification-platforms')
    await button('刷新数据').click()
    const stale = await refresh
    assert.deepEqual(traffic.splice(0), ['GET /overview', 'GET /verification-platforms'])
    await button('编辑', card(first)).click()
    await input('name').fill('改名测试')
    const patch = page.waitForRequest(req => req.method() === 'PATCH')
    await save()
    assert.deepEqual((await patch).postDataJSON(), { name: '改名测试', enabled: false, revision: p.revision })
    release.resolve()
    await (await stale.response()).finished()
    await button('编辑', card('改名测试')).click()
    await input('name').fill(first)
    await save()
    assert.deepEqual(traffic.splice(0), Array(2).fill('PATCH /verification-platforms/' + p.provider))
    const downloaded = page.waitForEvent('download')
    await menu(first, '导出配置')
    const file = await downloaded
    const data = await readFile(await file.path(), 'utf8')
    assert.doesNotMatch(data, /private-test-placeholder|api_key|has_api_key|enabled|provider|revision/)
    assert.deepEqual(JSON.parse(data), { name: p.name, base_url: p.base_url, config: p.config })
    for (const extra of [{ unit: '次' }, { limits: ['quota_total'] }, { expires_field: 'expires_at' }]) {
      const invalid = JSON.parse(data)
      Object.assign(invalid.config.balance, extra)
      const url = '/api/v1/verification-platforms'
      assert.equal((await context.request.post(url + '/preview', { data: invalid })).status(), 400)
      assert.equal((await context.request.post(url, { data: invalid })).status(), 400)
    }
    await menu(first, '复制平台')
    assert.equal(await input('api_key').inputValue(), '')
    for (const action of ['create', 'poll']) await input(action + '_auth').selectOption('none')
    // The balance request is now the only endpoint that needs a key.
    await input('api_key').waitFor()
    const quota = dialog.getByRole('switch', { name: '支持配额查询' })
    await quota.uncheck()
    assert.equal(await input('api_key').count(), 0)
    await quota.check()
    await input('balance_auth').selectOption('none')
    assert.equal(await input('api_key').count(), 0)
    const verify = dialog.getByRole('switch', { name: '通过后校验密钥' })
    await verify.check()
    await input('api_key').waitFor()
    await dialog.getByLabel('连接测试方式').selectOption('none')
    assert.equal(await input('api_key').count(), 0)
    const creatingCopy = page.waitForResponse('**/api/v1/verification-platforms')
    await save()
    const copied = await (await creatingCopy).json()
    const copy = first + ' 副本'
    await card(copy).waitFor()
    await button('连接详情', card(copy)).click()
    await card(copy).getByText('不需要', { exact: true }).waitFor()
    // The switch reflects the saved value after PATCH returns.
    const toggle = card(copy).getByRole('switch')
    for (const [index, enabled] of [true, false].entries()) {
      const request = page.waitForRequest(req => req.method() === 'PATCH' && req.url().endsWith('/' + copied.provider))
      await toggle.click()
      await toggle.and(page.locator(`[aria-checked="${enabled}"]:enabled`)).waitFor()
      assert.deepEqual((await request).postDataJSON(), { enabled, revision: copied.revision + index })
    }
    assert.deepEqual(traffic.filter(x => x.startsWith('GET ')), [])
    traffic.length = 0
    // The move reload carries the new order, but its copy of the switch is old.
    const orderReady = Promise.withResolvers()
    const showOrder = Promise.withResolvers()
    await page.route('**/api/v1/verification-platforms', async route => {
      const response = await route.fetch()
      orderReady.resolve()
      await showOrder.promise
      await route.fulfill({ response })
    }, { times: 1 })
    await menu(copy, '上移')
    await orderReady.promise
    try {
      await toggle.click()
      await toggle.and(page.locator('[aria-checked="true"]:enabled')).waitFor()
    } finally { showOrder.resolve() }
    await page.waitForFunction(name => document.querySelector('.platform-form').getAttribute('aria-label') === name, copy)
    assert.equal(await toggle.isChecked(), true)
    await page.locator('input[type=file]').setInputFiles({ name: 'config.json', mimeType: 'application/json', buffer: Buffer.from(data) })
    assert.equal(await input('api_key').inputValue(), '')
    assert.equal((await list()).length, 2)
    await input('name').fill('导入测试')
    await save()
    await card('导入测试').waitFor()
    const result = await list()
    assert.deepEqual(result.map(item => item.name), [copy, first, '导入测试'])
    assert.deepEqual(result.map(item => item.has_api_key), [false, true, false])
    assert.deepEqual(result[2].config, p.config)
    assert.equal(new Set(result.map(item => item.provider)).size, 3)
    await page.setViewportSize({ width: 1280, height: 840 })
    await card('导入测试').locator('.platform-order').dragTo(card(copy))
    await page.waitForFunction(() => document.querySelector('.platform-form').getAttribute('aria-label') === '导入测试')
    assert.deepEqual(traffic.filter(x => x.startsWith('GET ')), Array(2).fill('GET /verification-platforms'))
    traffic.length = 0

    // Another administrator changed the name while the editor was open.
    await button('编辑', card(first)).click()
    await input('name').fill('本地草稿')
    const resource = '/verification-platforms/' + p.provider
    const concurrent = await context.request.patch('/api/v1' + resource, { data: { name: '已改名', config: { ...p.config, interval: 4 } } })
    assert.ok(concurrent.ok())
    const changed = await concurrent.json()
    await button('保存平台', dialog).click()
    await dialog.getByText(/平台配置或测试结果已更新/).waitFor()
    assert.equal(await input('name').inputValue(), '本地草稿')
    assert.equal(await button('保存平台', dialog).count(), 0)
    await button('重新加载最新配置', dialog).click()
    await dialog.locator('input[name="name"][value="已改名"]').waitFor()
    assert.equal(await input('interval').inputValue(), '4')
    await input('name').fill('重新编辑')
    const retry = page.waitForRequest(req => req.method() === 'PATCH')
    await save()
    assert.deepEqual((await retry).postDataJSON(), { name: '重新编辑', enabled: false, revision: changed.revision })
    assert.deepEqual(traffic.splice(0), ['PATCH ' + resource, 'GET /verification-platforms', 'PATCH ' + resource])

    // A key that was rotated while the confirmation was open must survive.
    await menu('重新编辑', '清除密钥并停用')
    await page.getByRole('alertdialog').waitFor()
    const rotated = await context.request.patch('/api/v1' + resource, { data: { api_key: 'new-placeholder', name: '已换密钥' } })
    assert.ok(rotated.ok())
    await button('确认清除密钥').click()
    const confirm = page.getByRole('alertdialog')
    await confirm.getByText(/平台配置或测试结果已更新/).waitFor()
    await button('取消', confirm).click()
    await card('已换密钥').waitFor()
    assert.ok((await list()).find(item => item.name === '已换密钥').has_api_key)
    assert.deepEqual(traffic.splice(0), ['DELETE ' + resource + '/credential', 'GET /verification-platforms'])
    await menu('已换密钥', '清除密钥并停用')
    const clear = page.waitForRequest('**/credential')
    await button('确认清除密钥').click()
    assert.deepEqual((await clear).postDataJSON(), { revision: (await rotated.json()).revision })
    await page.getByRole('alertdialog').waitFor({ state: 'hidden' })
    for (const name of [copy, '导入测试', '已换密钥']) {
      await menu(name, '删除平台')
      await button('确认删除平台').click()
      await card(name).waitFor({ state: 'hidden' })
    }
    assert.deepEqual(await list(), [])
    assert.deepEqual(traffic.map(x => x.split(' ')[0]), Array(4).fill('DELETE'))
    traffic.length = 0

    // The file, preview and final request share the same UTF-8 byte limit.
    const upload = json => page.locator('input[type=file]').setInputFiles({
      name: 'large.json', mimeType: 'application/json', buffer: Buffer.from(json),
    })
    const large = JSON.parse(data)
    large.config.poll.json.extra = ['配'.repeat(4000), '额'.repeat(4000), '']
    large.config.poll.json.extra[2] = 'x'.repeat(32 * 1024 - Buffer.byteLength(JSON.stringify(large)))
    const exact = JSON.stringify(large)
    await upload(exact + ' ')
    await page.getByText('导入文件不能超过 32 KiB', { exact: true }).first().waitFor()
    assert.deepEqual(traffic, [])
    await upload(exact)
    await dialog.waitFor()
    await input('api_key').fill('test-placeholder')
    await button('保存平台', dialog).click()
    await dialog.getByText(/平台设置超过 32 KiB/).waitFor()
    assert.deepEqual(traffic, ['POST /verification-platforms/preview'])
    await input('api_key').fill('')
    await save()
    await card(first).waitFor()
    assert.deepEqual(traffic, ['POST /verification-platforms/preview', 'POST /verification-platforms'])
    const compact = page.waitForEvent('download')
    await menu(first, '导出配置')
    const exported = await readFile(await (await compact).path())
    assert.equal(exported.length, 32 * 1024)
    assert.deepEqual(JSON.parse(exported.toString()), large)
    await menu(first, '删除平台')
    await button('确认删除平台').click()
    await card(first).waitFor({ state: 'hidden' })
    assert.deepEqual(errors, [])
    console.log('PASS: empty verification settings, independent endpoints, safe copy/export/import, mobile form, ordering and deletion.')
  } finally { await context.close() }
}
