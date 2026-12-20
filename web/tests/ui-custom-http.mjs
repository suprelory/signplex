import assert from 'node:assert/strict'
import { createServer } from 'node:http'

export async function checkCustomHTTP(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 }, reducedMotion: 'reduce' })
  let reads = 0, submissions = 0
  const upstream = createServer((req, res) => {
    res.setHeader('Content-Type', 'application/json')
    if (req.url === '/status') {
      reads++
      res.end(JSON.stringify({ success: true, can_spin: true }))
    } else if (req.url === '/spin' && req.method === 'POST') {
      submissions++
      if (submissions === 1) {
        res.statusCode = 503
        res.end('{}')
      } else res.end(JSON.stringify({ success: true, quota: 150000 }))
    } else {
      res.statusCode = 404
      res.end('{}')
    }
  })
  await new Promise(resolve => upstream.listen(0, '127.0.0.1', resolve))
  let siteID
  try {
    await context.request.post('/api/v1/session', { data: { token: adminToken } })
    const created = await context.request.post('/api/v1/sites', { data: {
      name: 'HTTP 失败重试回归', kind: 'custom-http', base_url: 'https://original.invalid',
      timezone: 'Asia/Shanghai', default_cron: '0 0 1 1 *',
      custom_http: { credential_fields: [], status: { request: { path: '/status' }, success: { field: 'success', value: true }, rule: { field: 'can_spin', signed_value: false, unsigned_value: true } }, submit: { request: { path: '/spin' }, success: { field: 'success', value: true }, reward_field: 'quota' }, reward: { unit: 'raw' } },
    } })
    assert.ok(created.ok(), await created.text())
    siteID = (await created.json()).site_id
    const accounts = `/api/v1/sites/${siteID}/accounts`
    const added = await context.request.post(accounts, { data: { name: '重试账号', custom_credentials: {} } })
    assert.ok(added.ok())
    const account = await added.json()
    const page = await context.newPage()
    const errors = []
    page.on('pageerror', error => errors.push(String(error)))
    await page.route('**/api/v1/sites/*/icon*', route => route.fulfill({ status: 204 }))
    const dialog = page.getByRole('dialog')
    await page.goto('/#/sites')
    const row = page.locator('.site-table tbody tr').filter({ hasText: 'HTTP 失败重试回归' })
    await row.getByText('Custom', { exact: true }).waitFor()
    await row.getByRole('link', { name: '管理 HTTP 失败重试回归', exact: true }).click()
    await page.locator('.site-strip').getByText('Custom', { exact: true }).waitFor()
    // Changing only the address must leave a headerless template intact.
    await page.getByRole('button', { name: '编辑站点', exact: true }).click()
    assert.equal(await dialog.getByLabel('站点类型', { exact: true }).locator('option:checked').innerText(), 'Custom')
    const address = `http://127.0.0.1:${upstream.address().port}`
    await dialog.getByLabel('站点地址', { exact: true }).fill(address)
    assert.equal(await dialog.getByLabel('公共请求头名称').count(), 0)
    await dialog.getByRole('checkbox', { name: '允许通过明文 HTTP 发送账号凭据' }).check()
    await dialog.getByRole('button', { name: '保存设置', exact: true }).click()
    await dialog.waitFor({ state: 'detached' })
    await page.getByText(address, { exact: true }).waitFor()
    const started = await context.request.post(`${accounts}/${account.account_id}/runs`)
    assert.ok(started.ok())
    let batch = await started.json()
    for (let i = 0; batch.running && i < 100; i++) {
      await new Promise(resolve => setTimeout(resolve, 20))
      batch = await (await context.request.get(`/api/v1/runs/batches/${batch.batch_id}`)).json()
    }
    assert.equal(batch.running, false)
    const run = batch.accounts[0]
    assert.equal(run.state, 'failed')
    assert.ok(run.next_try_at)
    await page.goto(`/#/runs?account=${account.account_id}`)
    await page.getByRole('button', { name: '详情', exact: true }).click()
    await dialog.getByText('等待重试', { exact: true }).waitFor()
    const before = { reads, submissions }
    await dialog.getByRole('button', { name: '只读核对', exact: true }).click()
    await dialog.getByText('状态查询显示未签到', { exact: true }).waitFor()
    assert.equal(submissions, before.submissions)
    assert.equal(reads, before.reads + 1)
    await dialog.getByRole('button', { name: '重新签到', exact: true }).click()
    await dialog.getByText('签到成功', { exact: true }).first().waitFor()
    assert.equal(submissions, 2)
    assert.equal(reads, before.reads + 2, 'success receipt should not trigger a follow-up status query')
    assert.equal(await dialog.getByRole('button', { name: '重新签到', exact: true }).count(), 0)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
    const final = await (await context.request.get(`/api/v1/runs/${run.run_id}`)).json()
    assert.equal(final.execution_count, 2)
    assert.equal(final.reward_value, '150000')
    assert.equal(final.attempts.filter(a => a.step === 'submit').length, 2)
    assert.deepEqual(errors, [])
    console.log('Custom site UI checks passed for type labels, failed retry schedule, read-only inspection, resubmission, receipt success and mobile layout.')
  } finally {
    if (siteID) await context.request.delete(`/api/v1/sites/${siteID}`)
    await context.close()
    await new Promise(resolve => upstream.close(resolve))
  }
}
