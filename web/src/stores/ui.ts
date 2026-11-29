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
  title: string
  description: string
  actionLabel: string
  work: () => Promise<void>
}

export interface Controls {
  open: (dialog: DialogState) => void
  busy: string
  act: (key: string, work: () => Promise<void>) => Promise<void>
  notify: (text: string, error?: boolean) => void
  confirm: (request: Confirmation) => void
  navigate: (path: string) => void
}

interface UIState extends Controls {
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
    return {
      dialog: null,
      confirmation: null,
      busy: '',
      open: dialog => { if (current()) set({ dialog }) },
      confirm: confirmation => { if (current()) set({ confirmation }) },
      notify,
      navigate: path => { if (current()) window.location.hash = path },
      closeDialog: expected => { if (current() && get().dialog === expected) set({ dialog: null }) },
      closeConfirmation: expected => { if (current() && get().confirmation === expected) set({ confirmation: null }) },
      closeOverlays: () => { if (current()) set({ dialog: null, confirmation: null }) },
      async act(key, work) {
        // Read the store synchronously; two clicks in one render must not both run.
        if (!current() || get().busy) return
        set({ busy: key })
        try {
          await work()
          if (current()) await useWorkspaceStore.getState().refresh()
        } catch (error) {
          notify(message(error), true)
        } finally {
          if (current()) set({ busy: '' })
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
