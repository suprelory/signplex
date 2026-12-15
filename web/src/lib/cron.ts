export interface CronPreview {
  valid: boolean
  summary: string
  nextAt?: number
}

function parsePart(part: string, min: number, max: number): number[] | null {
  const out = new Set<number>()
  for (const segment of part.split(',')) {
    if (!segment) return null
    const slash = segment.indexOf('/')
    let range = segment
    let step = 1
    if (slash >= 0) {
      range = segment.slice(0, slash)
      const rawStep = segment.slice(slash + 1)
      if (!/^\d+$/.test(rawStep)) return null
      step = Number(rawStep)
      if (step < 1) return null
    }
    let start = min
    let end = max
    if (range === '*') {
      // keep full range
    } else if (range.includes('-')) {
      const [rawA, rawB, ...rest] = range.split('-')
      if (rest.length || !/^\d+$/.test(rawA) || !/^\d+$/.test(rawB)) return null
      start = Number(rawA)
      end = Number(rawB)
      if (start < min || end > max || start > end) return null
    } else {
      if (!/^\d+$/.test(range)) return null
      start = Number(range)
      end = slash >= 0 ? max : start
      if (start < min || start > max) return null
    }
    for (let v = start; v <= end; v += step) out.add(v)
  }
  return [...out].sort((a, b) => a - b)
}

const weekdayNames = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']

function normalizeDow(values: number[]): number[] {
  return [...new Set(values.map(v => (v === 7 ? 0 : v)))].sort((a, b) => a - b)
}

function zonedParts(ms: number, timeZone: string) {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone,
    year: 'numeric',
    month: 'numeric',
    day: 'numeric',
    hour: 'numeric',
    minute: 'numeric',
    weekday: 'short',
    hourCycle: 'h23',
  }).formatToParts(new Date(ms))
  const map: Record<string, string> = {}
  for (const p of parts) map[p.type] = p.value
  const weekdayMap: Record<string, number> = { Sun: 0, Mon: 1, Tue: 2, Wed: 3, Thu: 4, Fri: 5, Sat: 6 }
  return {
    minute: Number(map.minute),
    hour: Number(map.hour) % 24,
    day: Number(map.day),
    month: Number(map.month),
    dow: weekdayMap[map.weekday] ?? 0,
  }
}

export function previewCron(expr: string, zone = 'UTC', nowMs = Date.now()): CronPreview {
  const trimmed = expr.trim()
  const fields = trimmed.split(/\s+/)
  if (fields.length !== 5) {
    return { valid: false, summary: '请输入 5 段 Cron 表达式（分 时 日 月 星期）' }
  }
  const minutes = parsePart(fields[0], 0, 59)
  const hours = parsePart(fields[1], 0, 23)
  const doms = parsePart(fields[2], 1, 31)
  const months = parsePart(fields[3], 1, 12)
  const rawDows = parsePart(fields[4], 0, 7)
  if (!minutes?.length || !hours?.length || !doms?.length || !months?.length || !rawDows?.length) {
    return { valid: false, summary: 'Cron 字段格式或取值范围无效' }
  }
  const dows = normalizeDow(rawDows)
  const domWild = fields[2] === '*'
  const dowWild = fields[4] === '*'

  let summary = '自定义调度计划'
  if (fields[1] === '*' && domWild && fields[3] === '*' && dowWild && /^\*\/\d+$/.test(fields[0])) {
    summary = `每隔 ${fields[0].slice(2)} 分钟执行一次`
  } else if (minutes.length === 1 && hours.length === 1 && fields[3] === '*') {
    const hm = String(hours[0]).padStart(2, '0') + ':' + String(minutes[0]).padStart(2, '0')
    if (domWild && dowWild) summary = `每天 ${hm}`
    else if (domWild && !dowWild) summary = `每${dows.map(d => weekdayNames[d]).join('、')} ${hm}`
    else if (!domWild && dowWild) summary = `每月 ${doms.join('、')} 日 ${hm}`
  }

  let safeZone = zone
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: safeZone }).format(new Date(nowMs))
  } catch {
    safeZone = 'UTC'
  }

  const minuteSet = new Set(minutes)
  const hourSet = new Set(hours)
  const domSet = new Set(doms)
  const monthSet = new Set(months)
  const dowSet = new Set(dows)

  // Search up to 35 days minute-by-minute (bounded fast loop <= 50,400 steps, skipping non-matching hours).
  const startMinuteMs = (Math.floor(nowMs / 60000) + 1) * 60000
  const maxSteps = 35 * 24 * 60
  let t = startMinuteMs
  for (let steps = 0; steps < maxSteps; steps++) {
    const p = zonedParts(t, safeZone)
    if (!monthSet.has(p.month) || (!domWild && !dowWild ? !(domSet.has(p.day) || dowSet.has(p.dow)) : (!domWild && !domSet.has(p.day)) || (!dowWild && !dowSet.has(p.dow)))) {
      // Advance cleanly to next hour/day when calendar date mismatches
      const skipMins = Math.max(1, 60 - p.minute)
      t += skipMins * 60000
      steps += skipMins - 1
      continue
    }
    if (!hourSet.has(p.hour)) {
      const skipMins = Math.max(1, 60 - p.minute)
      t += skipMins * 60000
      steps += skipMins - 1
      continue
    }
    if (minuteSet.has(p.minute)) {
      return { valid: true, summary, nextAt: Math.floor(t / 1000) }
    }
    t += 60000
  }

  return { valid: true, summary }
}
