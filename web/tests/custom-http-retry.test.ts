import { describe, expect, it } from 'vitest'
import { canRetry, retrying, type Run } from '../src/api'

const run = { site_kind: 'custom-http', state: 'failed', target_day: '2026-12-02', timezone: 'Asia/Shanghai', next_try_at: 1796228700 } as Run

describe('retry availability for Custom sites', () => {
  it('offers retry only for an unfinished task on its business day', () => {
    expect(canRetry(run, Date.parse('2026-12-02T15:59:59Z'))).toBe(true)
    expect(canRetry(run, Date.parse('2026-12-02T16:00:00Z'))).toBe(false)
    for (const state of ['signed', 'already_signed', 'confirmed', 'submitting']) {
      expect(canRetry({ ...run, state }, Date.parse('2026-12-02T08:00:00Z'))).toBe(false)
    }
    expect(canRetry({ ...run, site_kind: 'new-api' }, Date.parse('2026-12-02T08:00:00Z'))).toBe(false)
  })
  it('distinguishes an automatic retry from a final failure', () => {
    expect(retrying(run)).toBe(true)
    expect(retrying({ ...run, next_try_at: null })).toBe(false)
    expect(retrying({ ...run, state: 'signed' })).toBe(false)
  })
})
