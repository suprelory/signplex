const weekdayNames = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']

// Describe common schedules only after the server has accepted the expression.
export function cronSummary(expr: string) {
  const [minute, hour, day, month, weekday] = expr.trim().split(/\s+/)
  if (hour === '*' && day === '*' && month === '*' && weekday === '*' && /^\*\/\d+$/.test(minute)) {
    const step = Number(minute.slice(2))
    if (60 % step === 0) return `每隔 ${step} 分钟执行一次`
  }
  if (/^\d+$/.test(minute) && /^\d+$/.test(hour) && month === '*') {
    const time = String(Number(hour)).padStart(2, '0') + ':' + String(Number(minute)).padStart(2, '0')
    if (day === '*' && weekday === '*') return `每天 ${time}`
    if (day === '*' && /^[0-6](,[0-6])*$/.test(weekday)) {
      return `每${weekday.split(',').map(d => weekdayNames[Number(d)]).join('、')} ${time}`
    }
    if (weekday === '*' && /^\d+(,\d+)*$/.test(day)) return `每月 ${day.split(',').join('、')} 日 ${time}`
  }
  return '自定义调度计划'
}
