import { useState, useSyncExternalStore } from 'react'
import { Check, ListFilter, RotateCcw } from 'lucide-react'
import { label } from '../api'
import type { SiteView } from '../api'
import { Button } from './ui/button'
import { Dialog, DialogClose, DialogContent, DialogTitle, DialogTrigger } from './ui/dialog'
import { Input } from './ui/input'
import { NativeSelect } from './ui/native-select'

export const emptyFilters = { site: '', account: '', day: '', state: '' }
type Filters = typeof emptyFilters
type Props = { sites: SiteView[]; value: Filters; change: (value: Filters) => void }
const states = ['pending', 'checking', 'submitting', 'verifying', 'signed', 'already_signed', 'confirmed', 'failed', 'needs_action', 'unknown', 'expired']
const narrow = window.matchMedia('(max-width: 610px)')
function subscribe(change: () => void) {
  narrow.addEventListener('change', change)
  return () => narrow.removeEventListener('change', change)
}

function Fields({ sites, value, change }: Props) {
  const selected = sites.find(site => site.site_id === value.site)
  return <>
    <label>站点<NativeSelect aria-label="按站点筛选" value={value.site}
      onChange={e => change({ ...value, site: e.target.value, account: '' })}>
      <option value="">全部站点</option>
      {sites.map(site => <option key={site.site_id} value={site.site_id}>{site.name}</option>)}
    </NativeSelect></label>
    <label>账号<NativeSelect aria-label="按账号筛选" value={value.account} disabled={!selected}
      onChange={e => change({ ...value, account: e.target.value })}>
      <option value="">全部账号</option>
      {selected?.accounts.map(account => <option key={account.account_id} value={account.account_id}>{account.name}</option>)}
    </NativeSelect></label>
    <label>业务日期<Input type="date" value={value.day} onChange={e => change({ ...value, day: e.target.value })} /></label>
    <label>签到状态<NativeSelect aria-label="按签到状态筛选" value={value.state} onChange={e => change({ ...value, state: e.target.value })}>
      <option value="">全部状态</option>
      {states.map(state => <option key={state} value={state}>{label(state)}</option>)}
    </NativeSelect></label>
  </>
}

function MobileFilters({ sites, value, change }: Props) {
  const [draft, setDraft] = useState(value)
  const count = Object.values(value).filter(Boolean).length
  return <div className="filters"><Dialog onOpenChange={open => { if (open) setDraft(value) }}>
    <DialogTrigger asChild><Button size="sm" variant="outline"><ListFilter />筛选（{count}）</Button></DialogTrigger>
    <DialogContent aria-describedby={undefined} className="inset-x-0 top-auto bottom-0 w-full max-w-none translate-x-0 translate-y-0 rounded-b-none max-h-[90dvh] overflow-y-auto">
      <DialogTitle>筛选执行记录</DialogTitle>
      <div className="filters filter-sheet-fields"><Fields sites={sites} value={draft} change={setDraft} /></div>
      <div className="head-actions justify-end">
        <Button variant="ghost" onClick={() => setDraft(emptyFilters)}><RotateCcw />重置</Button>
        <DialogClose asChild><Button onClick={() => change(draft)}><Check />应用筛选</Button></DialogClose>
      </div>
    </DialogContent>
  </Dialog></div>
}

export function HistoryFilters(props: Props) {
  const mobile = useSyncExternalStore(subscribe, () => narrow.matches)
  return mobile ? <MobileFilters {...props} /> : <div className="filters history-filters">
    <ListFilter size={17} /><Fields {...props} />
    {Object.values(props.value).some(Boolean) && <Button size="inline" variant="ghost" onClick={() => props.change(emptyFilters)}>重置</Button>}
  </div>
}
