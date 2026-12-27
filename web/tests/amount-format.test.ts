import { describe, expect, it } from 'vitest'
import { formatDecimal, formatUSD, formatUSDExact } from '../src/api'

describe('amount display precision', () => {
  it('rounds decimal strings to two places without floating-point conversion', () => {
    expect(formatDecimal('1.234')).toBe('1.23')
    expect(formatDecimal('1.235')).toBe('1.24')
    expect(formatDecimal('1.999')).toBe('2')
    expect(formatDecimal('-1.235')).toBe('-1.24')
    expect(formatDecimal('9007199254740993.015')).toBe('9007199254740993.02')
    expect(formatDecimal('1.23000')).toBe('1.23')
  })

  it('keeps currency formatting and rounds tiny amounts consistently', () => {
    expect(formatUSD('12345.678')).toBe('$12,345.68')
    expect(formatUSD('999.995')).toBe('$1,000.00')
    expect(formatUSD('0.005')).toBe('$0.01')
    expect(formatUSD('-0.004')).toBe('$0.00')
    expect(formatUSD('0.1')).toBe('$0.10')
  })

  it('preserves the exact source string for detail popovers', () => {
    expect(formatUSDExact('9007199254740993.010000')).toBe('$9007199254740993.010000')
    expect(formatUSDExact('-0.000049')).toBe('-$0.000049')
  })
})
