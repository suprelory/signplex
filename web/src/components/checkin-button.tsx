import type { ComponentProps } from 'react'
import { LoaderCircle } from 'lucide-react'
import { Button } from './ui/button'

type CheckinButtonProps = Pick<ComponentProps<'button'>, 'aria-label' | 'disabled' | 'onClick' | 'title'> & {
  children: string
  working?: boolean
}

export function CheckinButton({ children, working = false, disabled, ...props }: CheckinButtonProps) {
  return (
    <Button {...props} size="sm" variant="outline" className="compact-action max-tablet:min-h-10"
      disabled={working || disabled} aria-busy={working}>
      {working ? <><LoaderCircle className="spin" />签到中</> : children}
    </Button>
  )
}
