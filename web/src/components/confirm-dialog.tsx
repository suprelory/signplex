import { useRef, useState } from 'react'
import { CircleAlert, LoaderCircle } from 'lucide-react'
import { message } from '@/api'
import type { Confirmation } from '@/stores/ui'
import { resourceBusy, useUIStore } from '@/stores/ui'
import { useDialogFocus } from '@/hooks/use-dialog-focus'
import { Alert, AlertDescription } from '@/components/ui/alert'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog'

export function ConfirmDialog({ request, close, refreshed }: {
  request: Confirmation
  close: () => void
  refreshed: () => Promise<void>
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const pending = useRef(false)
  const withLock = useUIStore(state => state.withLock)
  const blocked = useUIStore(state => resourceBusy(state.busy, request.resource))
  const restoreFocus = useDialogFocus()
  async function submit() {
    if (pending.current) return
    pending.current = true
    setBusy(true)
    setError('')
    try {
      await withLock(request.resource, async () => {
        await request.work()
        if (request.refreshWorkspace !== false) await refreshed()
        close()
      })
    } catch (err) {
      setError(message(err))
    } finally {
      pending.current = false
      setBusy(false)
    }
  }
  return <AlertDialog open onOpenChange={open => { if (!open && !pending.current) close() }}>
    <AlertDialogContent onCloseAutoFocus={event => { if (request.restoreFocus) request.restoreFocus(event); else restoreFocus(event) }} onEscapeKeyDown={event => { if (pending.current) event.preventDefault() }} aria-busy={busy}>
      <AlertDialogHeader>
        <AlertDialogTitle>{request.title}</AlertDialogTitle>
        <AlertDialogDescription className="whitespace-pre-line break-words leading-relaxed">{request.description}</AlertDialogDescription>
      </AlertDialogHeader>
      {error && <Alert variant="destructive"><CircleAlert /><AlertDescription>{error}</AlertDescription></Alert>}
      <AlertDialogFooter>
        <AlertDialogCancel disabled={busy}>取消</AlertDialogCancel>
        <AlertDialogAction variant="destructive" disabled={busy || blocked} onClick={event => { event.preventDefault(); void submit() }}>
          {busy && <LoaderCircle className="animate-spin" />}{busy ? '处理中…' : request.actionLabel}
        </AlertDialogAction>
      </AlertDialogFooter>
    </AlertDialogContent>
  </AlertDialog>
}
