import { useRef } from 'react'
import type { ReactNode } from 'react'
import { Ellipsis, Trash2 } from 'lucide-react'
import type { Account, SiteView } from '../api'
import { remove } from '../lib/site-actions'
import { useControls } from '../stores/ui'
import { Button } from './ui/button'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from './ui/dropdown-menu'

export function ResourceMenu({ site, account, disabled, action, onAction }: {
  site: SiteView; account?: Account; disabled: boolean; action: ReactNode; onAction: () => void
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
      <DropdownMenuItem disabled={disabled} onSelect={() => { afterClose.current = onAction }}>{action}</DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem variant="destructive" disabled={disabled} onSelect={() => { afterClose.current = () => remove(ui, site, account) }}>
        <Trash2 />{account ? '删除账号' : '删除站点'}
      </DropdownMenuItem>
    </DropdownMenuContent>
  </DropdownMenu>
}
