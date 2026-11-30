import { create } from 'zustand'
import { useShallow } from 'zustand/react/shallow'
import { toast } from 'sonner'
import { message } from '../api'
import type { Account, Batch, ProxyConfig, SiteView } from '../api'
import { useWorkspaceStore } from './workspace'

export type DialogState =
  | { kind: 'site'; site?: SiteView }
  | { kind: 'proxy'; proxy?: ProxyConfig }
  | { kind: 'account' | 'token'; site: SiteView; account?: Account }
  | { kind: 'plan'; site: SiteView; account: Account }
  | { kind: 'run'; id: number }
  | { kind: 'batch'; batch: Batch }

export interface Confirmation {
  resource: string
  title: string
  description: string
  actionLabel: string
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
  act: WithLock
  notify: (text: string, error?: boolean) => void
  confirm: (request: Confirmation) => void
  navigate: (path: string) => void
}

interface UIState extends Controls {
  withLock: WithLock
  dialog: DialogState | null
  confirmation: Confirmation | null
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
    return {
      dialog: null,
      confirmation: null,
      busy: new Map(),
      withLock,
      open: dialog => {
        if (!current()) return
        if (dialog.kind === 'batch' && (get().dialog || get().confirmation)) {
          notify('签到已结束，可在执行记录中查看结果')
          return
        }
        set({ dialog })
      },
      confirm: confirmation => { if (current()) set({ confirmation }) },
      notify,
      navigate: path => { if (current()) window.location.hash = path },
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
        const route = window.location.hash
        if (wasOpen) set({ dialog: null })
        notify(text)
        await useWorkspaceStore.getState().refresh()
        if (current() && wasOpen && newSite && window.location.hash === route && !get().dialog) {
          window.location.hash = '/sites/' + encodeURIComponent(newSite)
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
  return useUIStore(useShallow(({ open, busy, act, notify, confirm, navigate }) => ({ open, busy, act, notify, confirm, navigate })))
}
