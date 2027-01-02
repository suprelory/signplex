import assert from 'node:assert/strict'

export async function checkAnyRouter(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL, viewport: { width: 1440, height: 1000 }, reducedMotion: 'reduce' })
  try {
    await context.request.post('/api/v1/session', { data: { token: adminToken } })
    const seeded = await context.request.post('/api/v1/sites', { data: {
      name: 'AnyRouter 凭据回归', kind: 'anyrouter', base_url: 'https://anyrouter-test.invalid', timezone: 'UTC', default_cron: '0 0 1 1 *',
    } })
    assert.ok(seeded.ok())
    const site = await seeded.json()
    const path = '/api/v1/sites/' + site.site_id
    assert.ok((await context.request.patch(path, { data: { enabled: false } })).ok())
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    const errors = []
    page.on('pageerror', error => errors.push(String(error)))
    await page.route('**/api/v1/sites/*/icon*', route => route.fulfill({ status: 204 }))
    await page.goto('/sites/' + site.site_id)
    await page.getByRole('button', { name: '添加账号', exact: true }).click()
    const dialog = page.getByRole('dialog')
    assert.equal(await dialog.getByLabel('认证方式').count(), 0)
    await dialog.locator('[name="name"]').fill('Token 账号')
    await dialog.locator('[name="access_token"]').fill('Bearer fictional-access-token')
    assert.equal(await dialog.locator('[name="cookie"]').count(), 0)
    assert.equal(await dialog.locator('form').evaluate(form => form.checkValidity()), false)
    await dialog.locator('[name="remote_user_id"]').fill('71')
    await dialog.getByRole('button', { name: '添加账号', exact: true }).click()
    await dialog.waitFor({ state: 'detached' })
    const account = page.locator('.account-card').filter({ hasText: 'Token 账号' })
    await account.getByText('凭据 v1', { exact: true }).waitFor()
    let stored = (await (await context.request.get(path + '/accounts')).json())[0]
    assert.equal(stored.session_status, 'unverified')
    assert.equal(stored.remote_user_id, '71')
    assert.equal(stored.credential_version, 1)
    assert.equal(JSON.stringify(stored).includes('fictional-'), false)
    const id = stored.account_id

    await account.getByRole('button', { name: /更多操作/ }).click()
    await page.getByRole('menuitem', { name: '更换凭据', exact: true }).click()
    assert.equal(await dialog.getByLabel('认证方式').count(), 0)
    assert.equal(await dialog.locator('[name="access_token"]').inputValue(), '')
    await dialog.locator('[name="access_token"]').fill('fictional-replacement-token')
    assert.equal(await dialog.locator('[name="remote_user_id"]').inputValue(), '71')
    await dialog.getByRole('button', { name: '更新凭据', exact: true }).click()
    await dialog.waitFor({ state: 'detached' })
    await account.getByText('凭据 v2', { exact: true }).waitFor()
    stored = (await (await context.request.get(path + '/accounts')).json())[0]
    assert.equal(stored.account_id, id)
    assert.equal(stored.remote_user_id, '71')
    assert.equal(stored.credential_version, 2)
    assert.ok(stored.credential_updated_at > 0)
    assert.equal(JSON.stringify(stored).includes('fictional-'), false)
    assert.deepEqual(errors, [])
  } finally {
    await context.close()
  }
}
