import assert from 'node:assert/strict'

export async function checkSystemUpdate(browser, baseURL, adminToken) {
  const context = await browser.newContext({ baseURL, viewport: { width: 1440, height: 1000 }, reducedMotion: 'reduce' })
  try {
    await context.request.post('/api/v1/session', { data: { token: adminToken } })
    const page = await context.newPage()
    page.setDefaultTimeout(10000)
    const errors = []
    page.on('pageerror', error => errors.push(String(error)))
    await page.route('**/api/v1/sites/*/icon*', route => route.fulfill({ status: 204 }))

    const now = Math.floor(Date.now() / 1000)
    let checks = 0
    let payload = {
      current_version: 'v0.3.6',
      raw_version: '0.3.6',
      started_at: now - 7200,
      repository_url: 'https://github.com/suprelory/SignPlex/releases',
      auto_check: true,
      comparison: 'outdated',
      has_update: true,
      last_checked_at: now,
      last_attempt_at: now,
      next_check_at: now + 3600,
      release: {
        tag_name: 'v0.4.0',
        name: 'v0.4.0',
        body: '## 更新内容\n- 支持版本显示\n- [安全链接](https://github.com/suprelory/SignPlex/releases)\n- [危险链接](javascript:alert(1))',
        published_at: now - 600,
        prerelease: false,
        html_url: 'https://github.com/suprelory/SignPlex/releases/tag/v0.4.0',
      },
    }
    await page.route('**/api/v1/system/update', route => route.fulfill({ json: payload }))
    await page.route('**/api/v1/system/update/check', route => {
      checks++
      payload = {
        ...payload,
        release: {
          ...payload.release,
          tag_name: 'v0.4.1',
          name: 'v0.4.1',
          html_url: 'https://github.com/suprelory/SignPlex/releases/tag/v0.4.1',
        },
      }
      return route.fulfill({ json: payload })
    })

    await page.goto('/')
    const topbarTrigger = page.locator('.topbar .update-trigger')
    const sidebarVersion = page.locator('.sidebar .sidebar-version')
    await sidebarVersion.getByText('v0.3.6', { exact: true }).waitFor()
    await sidebarVersion.getByText('v0.4.0', { exact: true }).waitFor()
    assert.equal(await topbarTrigger.isVisible(), false)

    // Keep the brand and all four actions on one line even with an update available.
    const topbar = page.locator('.topbar')
    assert.doesNotMatch(await topbar.innerText(), /\d{4}年\d+月\d+日/)
    for (const width of [320, 390]) {
      await page.setViewportSize({ width, height: 844 })
      assert.equal(await sidebarVersion.isVisible(), false)
      assert.match(await topbarTrigger.getAttribute('aria-label'), /v0\.3\.6.*v0\.4\.0/)
      await topbarTrigger.locator('.update-trigger-dot').waitFor()
      const brand = await topbar.locator('.mobile-brand').boundingBox()
      assert.ok(await topbar.locator('h1').evaluate(e => e.offsetHeight <= parseFloat(getComputedStyle(e).lineHeight) + 1))
      const actions = await topbar.getByRole('button').all()
      assert.equal(actions.length, 4)
      let right = brand.x + brand.width
      for (const action of actions) {
        const box = await action.boundingBox()
        assert.ok(box.x >= right && box.x + box.width <= width)
        assert.ok(Math.abs(box.y + box.height / 2 - (brand.y + brand.height / 2)) < 1)
        right = box.x + box.width
      }
    }
    await page.setViewportSize({ width: 1440, height: 1000 })

    // Open from sidebar version action.
    await sidebarVersion.click()
    const dialog = page.getByRole('dialog')
    await dialog.getByRole('heading', { name: '版本与更新', exact: true }).waitFor()
    await dialog.getByText('发现新版本：v0.4.0', { exact: true }).waitFor()
    await dialog.getByRole('link', { name: '安全链接', exact: true }).waitFor()
    assert.equal(await dialog.locator('a[href^="javascript:"]').count(), 0)

    // Ignore hides badges in both topbar and sidebar; restore brings them back.
    await dialog.getByRole('button', { name: '忽略此版本', exact: true }).click()
    await dialog.getByText('已忽略版本 v0.4.0 的更新提醒。', { exact: true }).waitFor()
    assert.equal(await topbarTrigger.locator('.update-trigger-dot').count(), 0)
    await sidebarVersion.getByText('检查更新', { exact: true }).waitFor()
    await dialog.getByRole('button', { name: '恢复提醒', exact: true }).click()
    await topbarTrigger.locator('.update-trigger-dot').waitFor({ state: 'attached' })
    await sidebarVersion.getByText('v0.4.0', { exact: true }).waitFor()

    // Manual recheck triggers POST /api/v1/system/update/check.
    await dialog.getByRole('button', { name: '重新检查', exact: true }).click()
    await dialog.getByText('发现新版本：v0.4.1', { exact: true }).waitFor()
    assert.equal(checks, 1)
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'detached' })

    // Reopen from topbar trigger and confirm Global Settings still has only 4 tabs.
    await page.setViewportSize({ width: 390, height: 844 })
    await topbarTrigger.click()
    await dialog.getByRole('heading', { name: '版本与更新', exact: true }).waitFor()
    await page.keyboard.press('Escape')
    await dialog.waitFor({ state: 'detached' })
    await page.goto('/settings')
    await page.getByRole('tablist', { name: '设置分类' }).waitFor()
    assert.equal(await page.getByRole('tab').count(), 4)
    assert.deepEqual(errors, [])
    console.log('PASS: version display and update check in topbar, sidebar, and update dialog.')
  } finally {
    await context.close()
  }
}
