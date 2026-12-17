import { useRef } from 'react'
import { Ellipsis, Pencil, Trash2 } from 'lucide-react'
import type { Account, SiteView } from '../api'
import { remove } from '../lib/site-actions'
import { useControls } from '../stores/ui'
import { Button } from './ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from './ui/dropdown-menu'

export function ResourceMenu({ site, account, disabled, onEditPlan }: {
  site: SiteView; account?: Account; disabled: boolean; onEditPlan?: () => void
}) {
  const ui = useControls()
  const trigger = useRef<HTMLButtonElement>(null)
  const afterClose = useRef<(() => void) | null>(null)
  const label = '更多操作，' + site.name + (account ? ' / ' + account.name : '')
  return <DropdownMenu>
    <DropdownMenuTrigger asChild><Button ref={trigger} size="icon-sm" variant="ghost" disabled={disabled} aria-label={label} title={label}>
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
      {onEditPlan && <>
        <DropdownMenuItem disabled={disabled} onSelect={() => { afterClose.current = onEditPlan }}>
          <Pencil />编辑签到计划
        </DropdownMenuItem>
        <DropdownMenuSeparator />
      </>}
      <DropdownMenuItem variant="destructive" disabled={disabled} onSelect={() => { afterClose.current = () => remove(ui, site, account) }}>
        <Trash2 />{account ? '删除账号' : '删除站点'}
      </DropdownMenuItem>
    </DropdownMenuContent>
  </DropdownMenu>
}
