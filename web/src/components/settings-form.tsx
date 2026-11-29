import type { ReactNode } from 'react'
import { ChevronDown } from 'lucide-react'
import { Button } from './ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from './ui/collapsible'

export function SettingsActions({ dirty, busy, reset, label = '保存修改' }: {
  dirty: boolean; busy: boolean; reset: () => void; label?: string
}) {
  if (!dirty) return null
  return <footer className="settings-actions">
    <span className="settings-unsaved">有未保存的修改</span>
    <div className="head-actions">
      <Button variant="outline" disabled={busy} onClick={reset}>取消修改</Button>
      <Button type="submit" disabled={busy}>{busy ? '保存中…' : label}</Button>
    </div>
  </footer>
}

export function SettingsDetails({ title, children }: { title: string; children: ReactNode }) {
  return <Collapsible className="settings-details">
    <CollapsibleTrigger asChild><Button variant="ghost" className="settings-details-trigger min-h-9 px-0 text-[13px]"><ChevronDown />{title}</Button></CollapsibleTrigger>
    <CollapsibleContent className="settings-details-content">{children}</CollapsibleContent>
  </Collapsible>
}
