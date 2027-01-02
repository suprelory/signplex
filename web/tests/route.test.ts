import { afterEach, describe, expect, it, vi } from 'vitest'
import { currentRoute, navigate, normalizeRoute, replaceRouteParams } from '../src/lib/route'

function browser(path: string) {
  const location = new URL(path, 'https://signplex.test')
  const setURL = (_state: unknown, _title: string, url: URL) => { location.href = url.href }
  const history = { state: { key: 1 }, pushState: vi.fn(setURL), replaceState: vi.fn(setURL) }
  const dispatchEvent = vi.fn()
  vi.stubGlobal('window', { location, history, dispatchEvent })
  return { location, history, dispatchEvent }
}

afterEach(() => vi.unstubAllGlobals())

describe('workspace navigation', () => {
  it.each([
    ['/#/', '/'],
    ['/#/runs?account=a%2Bb&page=2', '/runs?account=a%2Bb&page=2'],
    ['/#/settings/cleanup', '/settings/cleanup'],
    ['/#/sites/site-id', '/sites/site-id'],
    ['/schedule?status=pending', '/accounts?status=pending'],
    ['/settings/network/', '/settings/network'],
  ])('replaces %s without adding a history entry', (from, to) => {
    const { location, history } = browser(from)
    normalizeRoute()
    expect(currentRoute()).toBe(to)
    expect(location.hash).toBe('')
    expect(history.replaceState).toHaveBeenCalledOnce()
    expect(history.pushState).not.toHaveBeenCalled()
  })

  it.each(['/sites#main', '/#main', '/#//example.org', '/#/api/v1/session', '/#/assets/missing.js'])(
    'leaves non-route fragments alone at %s', path => {
      const { history } = browser(path)
      normalizeRoute()
      expect(history.replaceState).not.toHaveBeenCalled()
    },
  )

  it('normalizes in-app links before creating a history entry', () => {
    const { history } = browser('/sites')
    navigate('/sites/')
    expect(history.pushState).not.toHaveBeenCalled()
    navigate('/schedule/?status=done')
    expect(currentRoute()).toBe('/accounts?status=done')
    expect(history.pushState).toHaveBeenCalledOnce()
    expect(history.replaceState).not.toHaveBeenCalled()
  })

  it('pushes page changes once and replaces only the current page’s filters', () => {
    const { history, dispatchEvent } = browser('/sites')
    navigate('/runs?site=a%2Bb&page=2')
    navigate('/runs?site=a%2Bb&page=2')
    expect(history.pushState).toHaveBeenCalledOnce()
    replaceRouteParams('/runs', { state: 'failed', page: '' })
    expect(currentRoute()).toBe('/runs?site=a%2Bb&state=failed')
    replaceRouteParams('/runs', { state: 'failed' })
    replaceRouteParams('/accounts', { status: 'pending' })
    expect(history.replaceState).toHaveBeenCalledOnce()
    expect(history.replaceState.mock.calls[0][0]).toBe(history.state)
    expect(dispatchEvent.mock.calls.map(([event]) => event.type)).toEqual(['signplex:route', 'signplex:route'])
  })
})
