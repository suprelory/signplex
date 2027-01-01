import { useState } from 'react'
import type { ResponseRule } from '@/api'
import { Button } from './ui/button'
import { Input } from './ui/input'

export function PairFields({ name, title, values, placeholder = '固定值或 {{credentials.token}}' }: { name: string; title: string; values?: Record<string, string>; placeholder?: string }) {
  const [rows, setRows] = useState(() => Object.entries(values ?? {}).map(([key, value], id) => ({ id, key, value })))
  const [next, setNext] = useState(rows.length)
  return <div className="custom-pairs"><strong>{title}</strong>
    {rows.map(row => <div className="custom-pair" key={row.id}>
      <Input aria-label={title + '名称'} name={name + '_key'} placeholder="名称" value={row.key} onChange={e => setRows(rows.map(r => r.id === row.id ? { ...r, key: e.target.value } : r))} spellCheck={false} />
      <Input aria-label={title + '值'} name={name + '_value'} placeholder={placeholder} value={row.value} onChange={e => setRows(rows.map(r => r.id === row.id ? { ...r, value: e.target.value } : r))} spellCheck={false} />
      <Button type="button" variant="ghost" size="inline" aria-label={'移除' + title} onClick={() => setRows(rows.filter(r => r.id !== row.id))}>移除</Button>
    </div>)}
    <Button type="button" variant="ghost" size="inline" onClick={() => { setRows([...rows, { id: next, key: '', value: '' }]); setNext(next + 1) }}>添加{title}</Button>
  </div>
}

export function RuleFields({ name, title, value, required = false }: { name: string; title: string; value?: ResponseRule; required?: boolean }) {
  return <div className="rule-pair">
    <label className="field">{title}字段<Input name={name + '_field'} required={required} defaultValue={value?.field} placeholder={required ? 'success' : '留空不启用'} spellCheck={false} /></label>
    <label className="field">匹配值<Input name={name + '_value'} required={required} defaultValue={value ? JSON.stringify(value.value) : ''} placeholder="true、0 或双引号字符串" spellCheck={false} /></label>
  </div>
}
