import { describe, expect, test } from 'vitest'
import { previewCron } from '../src/lib/cron'
import { allTimeZones, formatUtcOffset } from '../src/lib/timezone'

describe('cron preview helper', () => {
  test('summarizes daily, weekly, monthly, and interval schedules', () => {
    const now = Date.UTC(2026, 0, 1, 0, 0, 0)
    const daily = previewCron('30 8 * * *', 'Asia/Shanghai', now)
    expect(daily.valid).toBe(true)
    expect(daily.summary).toBe('每天 08:30')
    expect(daily.nextAt).toBe(Math.floor(Date.UTC(2026, 0, 1, 0, 30, 0) / 1000))

    const weekly = previewCron('15 9 * * 1,3,5', 'UTC', now)
    expect(weekly.valid).toBe(true)
    expect(weekly.summary).toBe('每周一、周三、周五 09:15')

    const monthly = previewCron('0 7 15 * *', 'UTC', now)
    expect(monthly.valid).toBe(true)
    expect(monthly.summary).toBe('每月 15 日 07:00')

    const step = previewCron('*/15 * * * *', 'UTC', now)
    expect(step.valid).toBe(true)
    expect(step.summary).toBe('每隔 15 分钟执行一次')
    expect(step.nextAt).toBe(Math.floor(Date.UTC(2026, 0, 1, 0, 15, 0) / 1000))
  })

  test('rejects invalid expressions and handles invalid timezone fallback gracefully', () => {
    expect(previewCron('0 8 * *').valid).toBe(false)
    expect(previewCron('65 8 * * *').valid).toBe(false)
    expect(previewCron('0 25 * * *').valid).toBe(false)

    const fallback = previewCron('0 8 * * *', 'Invalid/Timezone', Date.UTC(2026, 0, 1, 0, 0, 0))
    expect(fallback.valid).toBe(true)
    expect(fallback.nextAt).toBeDefined()
  })
})

describe('timezone selector helpers', () => {
  test('lists priority and IANA timezones with normalized UTC offsets', () => {
    const zones = allTimeZones()
    expect(zones[0]).toBe('Asia/Shanghai')
    expect(zones).toContain('UTC')
    expect(formatUtcOffset('Asia/Shanghai', new Date('2026-01-01T00:00:00Z'))).toBe('UTC+08:00')
    expect(formatUtcOffset('UTC', new Date('2026-01-01T00:00:00Z'))).toBe('UTC+00:00')
  })
})
