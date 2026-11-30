import { useState } from 'react'
import type { FormEvent } from 'react'
import { LoaderCircle } from 'lucide-react'
import { message } from '../api'
import { resourceBusy, useUIStore } from '../stores/ui'
import { Problem } from '../ui'
import { Button } from './ui/button'

export function useSave(close: () => void, resource: string) {
  const withLock = useUIStore(state => state.withLock)
  const blocked = useUIStore(state => resourceBusy(state.busy, resource))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function submit(event: FormEvent, work: () => Promise<void>) {
    event.preventDefault()
    await withLock(resource, async () => {
      setBusy(true)
      setError('')
      try {
        await work()
      } catch (err) {
        setError(message(err))
      } finally {
        setBusy(false)
      }
    })
  }
  return { busy, blocked, error, submit, close: () => { if (!busy) close() } }
}

export function FormEnd({ busy, blocked, error, close, action }: {
  busy: boolean; blocked?: boolean; error: string; close: () => void; action: string
}) {
  return <>
    {error && <Problem text={error} />}
    <footer className="modal-footer">
      <Button type="button" variant="outline" disabled={busy} onClick={close}>取消</Button>
      <Button type="submit" variant="default" disabled={busy || blocked}>
        {busy && <LoaderCircle className="spin" />}{busy ? '保存中…' : action}
      </Button>
    </footer>
  </>
}
