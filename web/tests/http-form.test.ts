import { describe, expect, it } from 'vitest'
import { pairs, readObject, rule } from '../src/lib/http-form'

describe('shared HTTP forms', () => {
  it('rejects unsafe numbers even inside a nested request or imported file', () => {
    expect(() => readObject('{"items":[9007199254740993]}', '配置文件')).toThrow('超出安全范围')
    expect(() => readObject('{"value":1e400}', '请求体')).toThrow('超出安全范围')
    expect(readObject('{"id":"9007199254740993"}', '请求体')).toEqual({ id: '9007199254740993' })
    expect(() => readObject('[]', '签到请求体')).toThrow('签到请求体需要 JSON 对象')
  })

  it('checks required fields and preserves scalar types in success rules', () => {
    const form = new FormData()
    expect(rule(form, 'ok')).toBeUndefined()
    expect(() => rule(form, 'ok', true)).toThrow('请填写成功条件字段')
    form.set('ok_field', ' result ')
    for (const value of [false, 0, '0']) {
      form.set('ok_value', JSON.stringify(value))
      expect(rule(form, 'ok')).toEqual({ field: 'result', value })
    }
    form.set('ok_value', '9007199254740993')
    expect(() => rule(form, 'ok')).toThrow('超出安全范围')
  })

  it('ignores empty rows and detects duplicates after trimming keys', () => {
    const form = new FormData()
    form.append('query_key', '')
    form.append('query_value', '')
    form.append('query_key', ' id ')
    form.append('query_value', '0')
    expect(pairs(form, 'query')).toEqual({ id: '0' })
    form.append('query_key', 'id')
    form.append('query_value', '1')
    expect(() => pairs(form, 'query')).toThrow('重复')
  })
})
