import { describe, expect, test } from 'vitest'
import { cronSummary } from '../src/lib/cron'
import { allTimeZones, formatUtcOffset } from '../src/lib/timezone'

describe('cron preview helper', () => {
  test('summarizes daily, weekly, monthly, and interval schedules', () => {
    expect(cronSummary('30 8 * * *')).toBe('每天 08:30')
    expect(cronSummary('15 9 * * 1,3,5')).toBe('每周一、周三、周五 09:15')
    expect(cronSummary('0 7 15 * *')).toBe('每月 15 日 07:00')
    expect(cronSummary('*/15 * * * *')).toBe('每隔 15 分钟执行一次')
  })

  test('leaves complex schedules and uneven intervals to the server', () => {
    for (const expr of ['0 8 15 * 1', '0 8 */1 * 1', '0 8 ? JAN MON', '0 8 29 2 *', '*/7 * * * *']) {
      expect(cronSummary(expr)).toBe('自定义调度计划')
    }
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
