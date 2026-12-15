const fallbackZones = [
  'Asia/Shanghai',
  'Asia/Hong_Kong',
  'Asia/Taipei',
  'Asia/Tokyo',
  'Asia/Seoul',
  'Asia/Singapore',
  'UTC',
  'Europe/London',
  'Europe/Berlin',
  'America/New_York',
  'America/Los_Angeles',
]

const priorityZones = [
  'Asia/Shanghai',
  'Asia/Hong_Kong',
  'Asia/Taipei',
  'Asia/Tokyo',
  'Asia/Singapore',
  'UTC',
  'Europe/London',
  'America/New_York',
  'America/Los_Angeles',
]

export function formatUtcOffset(timeZone: string, at = new Date()): string {
  try {
    const parts = new Intl.DateTimeFormat('en-US', { timeZone, timeZoneName: 'shortOffset' }).formatToParts(at)
    const label = parts.find((p) => p.type === 'timeZoneName')?.value ?? ''
    if (!label || label === 'GMT' || label === 'UTC') return 'UTC+00:00'
    const match = /^(?:GMT|UTC)([+-])(\d{1,2})(?::(\d{2}))?$/.exec(label)
    if (!match) return label
    const [, sign, h, m = '00'] = match
    return `UTC${sign}${h.padStart(2, '0')}:${m}`
  } catch {
    return ''
  }
}

export function allTimeZones(): string[] {
  const intl = Intl as typeof Intl & { supportedValuesOf?: (key: string) => string[] }
  const supported = typeof intl.supportedValuesOf === 'function' ? intl.supportedValuesOf('timeZone') : fallbackZones
  const set = new Set<string>([...priorityZones, ...supported])
  if (!set.has('UTC')) set.add('UTC')
  return [...set]
}
