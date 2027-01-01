import type { ResponseRule, Scalar } from '../api'

export const text = (f: FormData, key: string) => String(f.get(key) ?? '').trim()

function parseJSON(raw: string, title: string): unknown {
  try {
    return JSON.parse(raw, (_key, value: unknown) => {
      if (typeof value === 'number' && (!Number.isFinite(value) || Number.isInteger(value) && !Number.isSafeInteger(value))) {
        throw new RangeError()
      }
      return value
    })
  } catch (err) {
    if (err instanceof RangeError) throw new Error(title + '中的数字超出安全范围，请将大整数写成字符串')
    throw new Error(title + '需要有效的 JSON')
  }
}

export function readObject(raw: string, title: string): Record<string, unknown> {
  const value = parseJSON(raw, title)
  if (!value || Array.isArray(value) || typeof value !== 'object') throw new Error(title + '需要 JSON 对象')
  return value as Record<string, unknown>
}

export function scalar(f: FormData, key: string): Scalar {
  const value = parseJSON(text(f, key), '匹配值')
  if (typeof value === 'boolean' || typeof value === 'string' || typeof value === 'number') return value
  throw new Error('匹配值应为 JSON 布尔值、数字或双引号字符串')
}

export function rule(f: FormData, key: string, required = false): ResponseRule | undefined {
  const field = text(f, key + '_field')
  if (!field && !required) return undefined
  if (!field) throw new Error('请填写成功条件字段')
  return { field, value: scalar(f, key + '_value') }
}

export function pairs(f: FormData, key: string): Record<string, string> {
  const names = f.getAll(key + '_key').map(String)
  const values = f.getAll(key + '_value').map(String)
  const result: Record<string, string> = Object.create(null)
  names.forEach((name, i) => {
    name = name.trim()
    if (!name && !values[i]) return
    if (!name || Object.hasOwn(result, name)) throw new Error('参数名称不能为空或重复')
    result[name] = values[i]
  })
  return result
}
