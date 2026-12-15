import { useState } from 'react'
import type { ComponentProps } from 'react'
import { Eye, EyeOff } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { cn } from '@/lib/utils'

export function PasswordInput({ className, disabled, ...props }: Omit<ComponentProps<typeof Input>, 'type'>) {
  const [visible, setVisible] = useState(false)
  return (
    <span className="password-field">
      <Input
        {...props}
        disabled={disabled}
        type={visible ? 'text' : 'password'}
        className={cn(className)}
      />
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        className="password-toggle"
        disabled={disabled}
        aria-label={visible ? '隐藏内容' : '显示内容'}
        aria-pressed={visible}
        title={visible ? '隐藏内容' : '显示内容'}
        onClick={() => setVisible(v => !v)}
      >
        {visible ? <EyeOff size={15} /> : <Eye size={15} />}
      </Button>
    </span>
  )
}
