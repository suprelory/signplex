import assert from 'node:assert/strict'
import { mkdir } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'

const browser = await chromium.launch()
try {
  const page = await browser.newPage({ viewport: { width: 1440, height: 1000 }, reducedMotion: 'reduce' })
  const at = 1796025600
  const names = ['备用账号和个人工作区'.repeat(4), '工作室', '测试账号', '生产账号', '备用账号', '已暂停账号']
  const states = ['failed', 'needs_action', 'signed', 'checking', '', '']
  const accounts = names.map((name, i) => ({ account_id: String(i), name, enabled: i !== 5, site_id: 's',
    last_run_at: at - (i + 1) * 3600, next_due_at: at + (i + 1) * 3600, credential_version: 1 }))
  const site = { site_id: 's', name: '示例工作区', base_url: 'https://example.invalid/workspace',
    timezone: 'Asia/Shanghai', kind: 'new-api', enabled: true, accounts, default_cron: '0 8 * * *', random_delay_minutes: 15,
    today: Object.fromEntries(states.map((state, i) => [String(i), state])) }
  const balances = Object.fromEntries(accounts.map(a => [a.account_id, { balance_usd: '12.50', balance_at: at - 100, rate_source: 'site' }]))
  await page.clock.setFixedTime(new Date(at * 1000))
  // Render the built entry and chunks at the same origin as the API fixture.
  await page.route('https://signplex.test/**', async route => {
    const { pathname } = new URL(route.request().url())
    if (pathname === '/api/v1/session') return route.fulfill({ json: { authenticated: true, protected: false } })
    if (pathname === '/api/v1/overview') return route.fulfill({ json: { as_of: at, sites: [site], proxies: [], balances, activity: [] } })
    if (pathname === '/api/v1/system/update') return route.fulfill({ json: { current_version: 'v0.3.6', raw_version: '0.3.6', started_at: at, repository_url: 'https://github.com/suprelory/SignPlex/releases', auto_check: false, comparison: 'up_to_date', has_update: false, last_checked_at: at, last_attempt_at: at, next_check_at: 0, release: null } })
    if (pathname.endsWith('/icon')) return route.fulfill({ status: 204 })
    const file = route.request().isNavigationRequest() ? 'index.html' : pathname.slice(1)
    await route.fulfill({ path: fileURLToPath(new URL('../dist/' + file, import.meta.url)) })
  })
  await page.goto('https://signplex.test/accounts')
  const table = page.getByRole('table', { name: '全部账号' })
  await table.locator('tbody tr').nth(5).waitFor()
  await page.evaluate(() => document.fonts.ready)
  assert.equal(await page.locator('h1').evaluate(e => parseFloat(getComputedStyle(e).letterSpacing) || 0), 0)
  const client = await page.context().newCDPSession(page)
  await client.send('DOM.enable')
  await client.send('CSS.enable')
  const { root } = await client.send('DOM.getDocument')
  const { nodeId } = await client.send('DOM.querySelector', { nodeId: root.nodeId, selector: 'h1' })
  const { fonts } = await client.send('CSS.getPlatformFontsForNode', { nodeId })
  console.log('Heading glyphs:', fonts)
  assert.ok(fonts.some(f => f.glyphCount > 0))
  const lines = await table.locator('tbody td').evaluateAll(cells => cells.map(cell => {
    const centers = []
    const texts = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT)
    while (texts.nextNode()) {
      if (texts.currentNode.parentElement.closest('[aria-hidden="true"]')) continue
      const range = document.createRange()
      range.selectNodeContents(texts.currentNode)
      for (const rect of range.getClientRects()) {
        const center = rect.y + rect.height / 2
        if (rect.width && rect.height && centers.every(y => Math.abs(y - center) > 4)) centers.push(center)
      }
    }
    return centers.length
  }))
  assert.ok(lines.every(count => count <= 2), 'Text lines per cell: ' + lines.join(','))
  const colors = await table.locator('[data-slot="badge"]').evaluateAll(tags => tags.map(tag => {
    const style = getComputedStyle(tag)
    function luminance(color) {
      return color.match(/\d+/g).slice(0, 3).reduce((sum, v, i) => {
        const n = Number(v) / 255
        return sum + [0.2126, 0.7152, 0.0722][i] * (n <= 0.04045 ? n / 12.92 : ((n + 0.055) / 1.055) ** 2.4)
      }, 0)
    }
    return { tone: tag.dataset.variant, color: style.color, contrast: (luminance(style.backgroundColor) + .05) / (luminance(style.color) + .05) }
  }))
  assert.deepEqual(new Set(colors.map(c => c.tone)), new Set(['failure', 'warning', 'success', 'info', 'neutral']))
  assert.equal(new Set(colors.map(c => c.color)).size, 5)
  assert.ok(colors.every(c => c.contrast >= 4.5), JSON.stringify(colors))
  await mkdir('typography', { recursive: true })
  await page.screenshot({ path: 'typography/accounts-' + process.platform + '.png' })
} finally {
  await browser.close()
}
