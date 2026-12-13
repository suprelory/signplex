import { useRef } from 'react'
import { useUIStore } from '../stores/ui'
import type { DialogState } from '../stores/ui'
import { useSites, useWorkspaceStore } from '../stores/workspace'
import { ConfirmDialog } from './confirm-dialog'
import { lazyView, LoadError } from './lazy-view'
import { Skeleton } from './loading'
import { Modal } from '../ui'
import { DialogTriggerContext } from '../hooks/use-dialog-focus'

const SiteEditor = lazyView(() => import('../editors').then(module => ({ default: module.SiteEditor })))
const AccountEditor = lazyView(() => import('../editors').then(module => ({ default: module.AccountEditor })))
const AccountPlanEditor = lazyView(() => import('../editors').then(module => ({ default: module.AccountPlanEditor })))
const ProxyEditor = lazyView(() => import('../proxies').then(module => ({ default: module.ProxyEditor })))
const RunDetail = lazyView(() => import('../history').then(module => ({ default: module.RunDetail })))
const BatchResult = lazyView(() => import('../history').then(module => ({ default: module.BatchResult })))
export const SystemUpdateDialog = lazyView(() => import('../system-update').then(module => ({ default: module.SystemUpdateDialog })))

export function WorkspaceDialogs() {
  const dialog = useUIStore(state => state.dialog)
  const confirmation = useUIStore(state => state.confirmation)
  const closeDialog = useUIStore(state => state.closeDialog)
  const closeConfirmation = useUIStore(state => state.closeConfirmation)
  const onSaved = useUIStore(state => state.saved)
  const refresh = useWorkspaceStore(state => state.refresh)
  return <>
    {dialog && <EditorDialog key={dialog.kind + (dialog.kind === 'run' || dialog.kind === 'batch' ? dialog.id : '')} dialog={dialog}
      close={() => closeDialog(dialog)} saved={(text, newSite) => { void onSaved(dialog, text, newSite) }} />}
    {confirmation && <ConfirmDialog request={confirmation} close={() => closeConfirmation(confirmation)} refreshed={refresh} />}
  </>
}

function EditorDialog({ dialog, close, saved }: { dialog: DialogState; close: () => void; saved: (text: string, newSite?: string) => void }) {
  const trigger = useRef(document.activeElement)
  const sites = useSites()
  const refresh = useWorkspaceStore(state => state.refresh)
  const loading = {
    fallback: <Modal title="正在加载…" close={close}><Skeleton label="正在加载内容…" shape={dialog.kind === 'batch' || dialog.kind === 'run' ? 'detail' : 'form'} rows={4} /></Modal>,
    failed: (retry: () => void) => <Modal title="加载失败" close={close}><LoadError retry={retry} /></Modal>,
  }
  return <DialogTriggerContext.Provider value={trigger.current}>
    {dialog.kind === 'site' && <SiteEditor {...loading} site={dialog.site} close={close} saved={saved} />}
    {dialog.kind === 'proxy' && <ProxyEditor {...loading} proxy={dialog.proxy} close={close} saved={saved} />}
    {dialog.kind === 'plan' && <AccountPlanEditor {...loading} site={dialog.site} account={dialog.account} close={close} saved={saved} />}
    {(dialog.kind === 'account' || dialog.kind === 'token') && <AccountEditor {...loading} site={dialog.site} account={dialog.account} rotate={dialog.kind === 'token'} close={close} saved={saved} />}
    {dialog.kind === 'run' && <RunDetail {...loading} id={dialog.id} sites={sites} close={close} changed={() => void refresh()} />}
    {dialog.kind === 'batch' && <BatchResult {...loading} id={dialog.id} close={close} />}
    {dialog.kind === 'update' && <SystemUpdateDialog {...loading} close={close} />}
  </DialogTriggerContext.Provider>
}
