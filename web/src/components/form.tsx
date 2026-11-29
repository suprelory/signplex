import { useState } from 'react'
import type { FormEvent } from 'react'
import { LoaderCircle } from 'lucide-react'
import { message } from '../api'
import { Problem } from '../ui'
import { Button } from './ui/button'

export function useSave(close: () => void) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function submit(event: FormEvent, work: () => Promise<void>) {
    event.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await work()
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }
  return { busy, error, submit, close: () => { if (!busy) close() } }
}

export function FormEnd({ busy, error, close, action }: {
  busy: boolean; error: string; close: () => void; action: string
}) {
  return <>
    {error && <Problem text={error} />}
    <footer className="modal-footer">
      <Button type="button" variant="outline" disabled={busy} onClick={close}>取消</Button>
      <Button type="submit" variant="default" disabled={busy}>
        {busy && <LoaderCircle className="spin" />}{busy ? '保存中…' : action}
      </Button>
    </footer>
  </>
}
