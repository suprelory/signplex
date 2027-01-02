import { useRef } from 'react'
import { CalendarClock, Ellipsis, KeyRound, ListTree, Pencil, RotateCw, Trash2 } from 'lucide-react'
import type { Account, SiteView } from '../api'
import { remove } from '../lib/site-actions'
import { useControls } from '../stores/ui'
import { Button } from './ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from './ui/dropdown-menu'

export function ResourceMenu({ site, account, disabled, onRun, onRecord }: {
  site: SiteView
  account?: Account
  disabled: boolean
  onRun?: () => void
  onRecord?: () => void
}) {
  const ui = useControls()
  const trigger = useRef<HTMLButtonElement>(null)
  const afterClose = useRef<(() => void) | null>(null)
  const defer = (action: () => void) => () => { afterClose.current = action }
  const label = '更多操作，' + site.name + (account ? ' / ' + account.name : '')
  return <DropdownMenu>
    <DropdownMenuTrigger asChild><Button ref={trigger} size="icon-sm" variant="ghost" className="max-tablet:size-10" disabled={disabled} aria-label={label} title={label}>
      <Ellipsis />
    </Button></DropdownMenuTrigger>
    <DropdownMenuContent align="end" onCloseAutoFocus={event => {
      const run = afterClose.current
      if (!run) return
      afterClose.current = null
      event.preventDefault()
      // Any dialog opened by the item must restore focus to the visible menu trigger.
      trigger.current?.focus()
      run()
    }}>
      {account && <>
        {onRecord && <DropdownMenuItem disabled={disabled} onSelect={defer(onRecord)}><ListTree />查看记录</DropdownMenuItem>}
        {onRun && <DropdownMenuItem disabled={disabled} onSelect={defer(onRun)}><RotateCw />{site.kind === 'agentrouter' ? '登录并签到' : '重新签到'}</DropdownMenuItem>}
        <DropdownMenuItem disabled={disabled} onSelect={defer(() => ui.open({ kind: 'account', site, account }))}><Pencil />编辑账号</DropdownMenuItem>
        <DropdownMenuItem disabled={disabled} onSelect={defer(() => ui.open({ kind: 'plan', site, account }))}><CalendarClock />编辑签到计划</DropdownMenuItem>
        <DropdownMenuItem disabled={disabled} onSelect={defer(() => ui.open({ kind: 'token', site, account }))}><KeyRound />更换凭据</DropdownMenuItem>
        <DropdownMenuSeparator />
      </>}
      <DropdownMenuItem variant="destructive" disabled={disabled} onSelect={defer(() => remove(ui, site, account))}>
        <Trash2 />{account ? '删除账号' : '删除站点'}
      </DropdownMenuItem>
    </DropdownMenuContent>
  </DropdownMenu>
}
