import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { toast } from 'sonner'
import type { SystemUpdateStatus } from '../src/api'
import { parseReleaseBlocks } from '../src/components/release-notes'
import { useSessionStore } from '../src/stores/session'
import { useUpdateStore } from '../src/stores/update'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn(), dismiss: vi.fn() } }))

const fetchMock = vi.fn<typeof fetch>()

function makeStorage() {
  const map = new Map<string, string>()
  return {
    getItem: (key: string) => map.get(key) ?? null,
    setItem: (key: string, value: string) => { map.set(key, value) },
    removeItem: (key: string) => { map.delete(key) },
    clear: () => { map.clear() },
  }
}

function makeStatus(overrides: Partial<SystemUpdateStatus> = {}): SystemUpdateStatus {
  const now = Math.floor(Date.now() / 1000)
  return {
    current_version: 'v0.3.6',
    raw_version: '0.3.6',
    started_at: now - 3600,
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
      body: '## Highlights\n- Version display',
      published_at: now - 600,
      prerelease: false,
      html_url: 'https://github.com/suprelory/SignPlex/releases/tag/v0.4.0',
    },
    ...overrides,
  }
}

beforeEach(() => {
  vi.stubGlobal('fetch', fetchMock)
  vi.stubGlobal('localStorage', makeStorage())
  vi.stubGlobal('window', {
    location: new URL('https://signplex.test/'),
    dispatchEvent: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  })
  fetchMock.mockReset()
  useSessionStore.getState().expire()
  useUpdateStore.getState().reset(true)
  vi.clearAllMocks()
})

afterEach(() => {
  useSessionStore.getState().expire()
  vi.unstubAllGlobals()
})

describe('system update store', () => {
  it('polls update status and stops automatic polling when auto_check is disabled', async () => {
    const controller = new AbortController()
    fetchMock.mockResolvedValueOnce(Response.json(makeStatus({ auto_check: true })))
    const delay = await useUpdateStore.getState().poll(controller.signal)
    expect(typeof delay).toBe('number')
    expect(delay as number).toBeGreaterThanOrEqual(60_000)
    expect(useUpdateStore.getState().snapshot?.release?.tag_name).toBe('v0.4.0')

    fetchMock.mockResolvedValueOnce(Response.json(makeStatus({ auto_check: false })))
    const stopped = await useUpdateStore.getState().poll(controller.signal)
    expect(stopped).toBe(false)
  })

  it('runs manual check, notifies on error code, and refreshes overview quietly', async () => {
    fetchMock
      .mockResolvedValueOnce(Response.json(makeStatus({ error_code: 'rate_limit' })))
      .mockResolvedValueOnce(Response.json({ as_of: 1, sites: [], proxies: [], balances: {}, activity: [] }))

    const result = await useUpdateStore.getState().checkNow()
    expect(result?.error_code).toBe('rate_limit')
    expect(fetchMock).toHaveBeenCalledWith('/api/v1/system/update/check', expect.objectContaining({ method: 'POST' }))
    expect(toast.error).toHaveBeenCalledWith('GitHub 接口请求频率受限，请稍后再试')
    expect(useUpdateStore.getState().checking).toBe(false)
  })

  it('persists ignored versions and syncs cross-tab storage updates', () => {
    useUpdateStore.getState().setIgnored('v0.4.0', true)
    expect(useUpdateStore.getState().ignoredTags).toEqual(['v0.4.0'])
    expect(localStorage.getItem('signplex:update-ignored')).toBe('["v0.4.0"]')

    localStorage.setItem('signplex:update-ignored', '["v0.5.0","v0.5.0",""]')
    useUpdateStore.getState().syncIgnored()
    expect(useUpdateStore.getState().ignoredTags).toEqual(['v0.5.0'])

    useUpdateStore.getState().setIgnored('v0.5.0', false)
    expect(useUpdateStore.getState().ignoredTags).toEqual([])
    expect(localStorage.getItem('signplex:update-ignored')).toBeNull()
  })

  it('clears snapshot when session resets', async () => {
    fetchMock.mockResolvedValueOnce(Response.json(makeStatus()))
    await useUpdateStore.getState().poll(new AbortController().signal)
    expect(useUpdateStore.getState().snapshot).not.toBeNull()

    useUpdateStore.getState().reset(false)
    expect(useUpdateStore.getState().snapshot).toBeNull()
    expect(useUpdateStore.getState().checking).toBe(false)
  })
})

describe('release notes parser', () => {
  it('parses headings, lists, code blocks, and paragraphs safely', () => {
    const blocks = parseReleaseBlocks([
      '## 更新亮点',
      '',
      '- 新增版本显示与检查',
      '- 支持 `SIGNPLEX_UPDATE_CHECK`',
      '',
      '1. 拉取镜像',
      '2. 重启容器',
      '',
      '```sh',
      'docker compose pull',
      '```',
      '',
      '详情见 [Release](https://github.com/suprelory/SignPlex/releases)',
    ].join('\n'))

    expect(blocks).toEqual([
      { kind: 'heading', level: 2, text: '更新亮点' },
      { kind: 'list', ordered: false, items: ['新增版本显示与检查', '支持 `SIGNPLEX_UPDATE_CHECK`'] },
      { kind: 'list', ordered: true, items: ['拉取镜像', '重启容器'] },
      { kind: 'code', text: 'docker compose pull' },
      { kind: 'paragraph', text: '详情见 [Release](https://github.com/suprelory/SignPlex/releases)' },
    ])
  })
})
