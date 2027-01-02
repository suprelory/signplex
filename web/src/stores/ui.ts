import { create } from 'zustand'
import { useShallow } from 'zustand/react/shallow'
import { toast } from 'sonner'
import { api, APIError, message } from '../api'
import type { Account, Batch, ProxyConfig, SiteView } from '../api'
import { currentRoute, navigate } from '../lib/route'
import { useWorkspaceStore } from './workspace'

export type DialogState =
  | { kind: 'site'; site?: SiteView }
  | { kind: 'proxy'; proxy?: ProxyConfig }
  | { kind: 'account' | 'token'; site: SiteView; account?: Account }
  | { kind: 'plan'; site: SiteView; account: Account }
  | { kind: 'run'; id: number }
  | { kind: 'batch'; id: string }
  | { kind: 'update' }

const hidden = () => typeof document !== 'undefined' && document.hidden
// Poll an open batch every 2 seconds, less often while hidden, and back off after failures.
const batchDelay = (failures: number) => Math.min(30000, (hidden() ? 10000 : 2000) * 2 ** failures)
const sleep = (ms: number) => new Promise(resolve => setTimeout(resolve, ms))
const keptBatches = 20

export interface Confirmation {
  resource: string
  title: string
  description: string
  actionLabel: string
  refreshWorkspace?: boolean
  restoreFocus?: (event: Event) => void
  work: () => Promise<void>
}

interface Operation {
  kind: 'run' | 'test' | 'write'
  uses?: readonly string[]
}
type Busy = ReadonlyMap<string, Operation>
const write: Operation = { kind: 'write' }
const overlaps = (a: string, b: string) => a === b || a.startsWith(b + '/') || b.startsWith(a + '/')

export function resourceBusy(busy: Busy, resource: string, operation: Operation = write) {
  for (const [key, active] of busy) {
    // A site owns its accounts. Concurrent reads of the same configuration are fine.
    if (overlaps(key, resource) || active.uses?.some(path => overlaps(path, resource)) ||
        operation.uses?.some(path => overlaps(path, key))) return true
  }
  return false
}

type WithLock = (resource: string, work: () => Promise<void>, operation?: Operation) => Promise<void>

export interface Controls {
  open: (dialog: DialogState) => void
  busy: Busy
  withLock: WithLock
  act: WithLock
  notify: (text: string, error?: boolean) => void
  confirm: (request: Confirmation) => void
  navigate: (path: string) => void
  // Shows a started batch and resolves once the server has finished it.
  follow: (batch: Batch, options: { title: string; show: boolean }) => Promise<void>
}

interface UIState extends Controls {
  dialog: DialogState | null
  confirmation: Confirmation | null
  batches: ReadonlyMap<string, Batch>
  closeDialog: (expected: DialogState) => void
  closeConfirmation: (expected: Confirmation) => void
  closeOverlays: () => void
  saved: (dialog: DialogState, text: string, newSite?: string) => Promise<void>
  reset: () => void
}

export const useUIStore = create<UIState>()((set, get) => {
  let generation = 0
  function scopedState(): Omit<UIState, 'reset'> {
    // Async callbacks retain these actions. Invalidate them when the session ends
    // so an old request cannot reopen a dialog or notify a newly logged-in user.
    const scope = generation
    const current = () => scope === generation
    const notify: Controls['notify'] = (text, error = false) => {
      if (current()) error ? toast.error(text) : toast.success(text)
    }
    const withLock: WithLock = async (resource, work, operation = write) => {
      if (!current() || resourceBusy(get().busy, resource, operation)) return
      set({ busy: new Map(get().busy).set(resource, operation) })
      try {
        await work()
      } finally {
        if (current()) {
          const busy = new Map(get().busy)
          busy.delete(resource)
          set({ busy })
        }
      }
    }
    const showing = (id: string) => {
      const dialog = get().dialog
      return dialog?.kind === 'batch' && dialog.id === id
    }
    const store = (batch: Batch) => {
      if (!current()) return
      const batches = new Map(get().batches)
      batches.delete(batch.batch_id)
      batches.set(batch.batch_id, batch)
      // Keep running batches and the one on screen; drop the oldest finished ones.
      for (const [id, kept] of batches) {
        if (batches.size <= keptBatches) break
        if (!kept.running && !showing(id)) batches.delete(id)
      }
      set({ batches })
    }
    const follow: Controls['follow'] = async (initial, { title, show }) => {
      if (!current()) return
      store(initial)
      if (show && !get().dialog && !get().confirmation) set({ dialog: { kind: 'batch', id: initial.batch_id } })
      let batch = initial
      for (let failures = 0; batch.running;) {
        await sleep(batchDelay(failures))
        if (!current()) return
        try {
          batch = await api<Batch>('/runs/batches/' + encodeURIComponent(batch.batch_id))
          failures = 0
        } catch (error) {
          if (!current()) return
          if (!(error instanceof APIError && error.status === 404)) {
            failures++
            continue
          }
          // Progress lives in server memory. After a restart only the run history knows the result.
          batch = { ...batch, running: false, error: '无法继续读取签到进度，服务可能已重启。请在执行记录中查看结果。' }
        }
        store(batch)
      }
      if (!showing(batch.batch_id)) {
        notify(batch.error ? title + '：' + batch.error : title + ' 签到已结束，可在执行记录中查看结果', !!batch.error)
      }
    }
    return {
      dialog: null,
      confirmation: null,
      busy: new Map(),
      batches: new Map(),
      withLock,
      follow,
      open: dialog => { if (current()) set({ dialog }) },
      confirm: confirmation => { if (current()) set({ confirmation }) },
      notify,
      navigate: path => { if (current()) navigate(path) },
      closeDialog: expected => { if (current() && get().dialog === expected) set({ dialog: null }) },
      closeConfirmation: expected => { if (current() && get().confirmation === expected) set({ confirmation: null }) },
      closeOverlays: () => { if (current()) set({ dialog: null, confirmation: null }) },
      async act(resource, work, operation) {
        try {
          await withLock(resource, async () => {
            await work()
            if (current()) await useWorkspaceStore.getState().refresh()
          }, operation)
        } catch (error) {
          notify(message(error), true)
        }
      },
      async saved(dialog, text, newSite) {
        if (!current()) return
        const wasOpen = get().dialog === dialog
        const route = currentRoute()
        if (wasOpen) set({ dialog: null })
        notify(text)
        await useWorkspaceStore.getState().refresh()
        if (current() && wasOpen && newSite && currentRoute() === route && !get().dialog) {
          navigate('/sites/' + encodeURIComponent(newSite))
        }
      },
    }
  }
  return {
    ...scopedState(),
    reset() {
      generation++
      toast.dismiss()
      set(scopedState())
    },
  }
})

export function useControls(): Controls {
  return useUIStore(useShallow(({ open, busy, withLock, act, notify, confirm, navigate, follow }) =>
    ({ open, busy, withLock, act, notify, confirm, navigate, follow })))
}
