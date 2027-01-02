import { ArrowUpCircle, Info, RefreshCw } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { SystemUpdateDialog } from '@/components/workspace-dialogs'
import { useUIStore } from '@/stores/ui'
import { useSystemUpdate } from '@/stores/update'

function updateDescription(update: ReturnType<typeof useSystemUpdate>) {
  const version = update.currentVersion || '未知版本'
  const base = `版本与更新，当前版本：${version}`
  if (update.shouldNotify && update.release) {
    return `${base}（发现新版本：${update.release.tag_name}）`
  }
  if (update.snapshot?.error_code) {
    return `${base}（检查更新失败）`
  }
  return `检查更新，当前版本：${version}`
}

export function TopbarUpdateTrigger() {
  const update = useSystemUpdate()
  const open = useUIStore(state => state.open)
  const description = updateDescription(update)
  const announcement = update.shouldNotify && update.release ? `发现新版本：${update.release.tag_name}` : ''

  return (
    <Button
      variant={update.shouldNotify ? 'outline' : 'ghost'}
      size="icon"
      className="update-trigger with-sidebar:hidden"
      aria-label={description}
      title={description}
      aria-busy={update.checking}
      onPointerEnter={SystemUpdateDialog.preload}
      onFocus={SystemUpdateDialog.preload}
      onClick={() => open({ kind: 'update' })}
    >
      {update.checking ? (
        <RefreshCw size={15} className="spin" aria-hidden="true" />
      ) : update.shouldNotify ? (
        <ArrowUpCircle size={15} aria-hidden="true" />
      ) : (
        <Info size={15} aria-hidden="true" />
      )}
      {update.shouldNotify && <span className="update-trigger-dot" aria-hidden="true" />}
      <span className="sr-only" role="status" aria-live="polite">
        {announcement}
      </span>
    </Button>
  )
}

export function SidebarVersionAction() {
  const update = useSystemUpdate()
  const open = useUIStore(state => state.open)
  const version = update.currentVersion
  const description = updateDescription(update)

  return (
    <button
      type="button"
      className={update.shouldNotify ? 'sidebar-version has-update' : 'sidebar-version'}
      aria-label={description}
      title={description}
      aria-busy={update.checking}
      onPointerEnter={SystemUpdateDialog.preload}
      onFocus={SystemUpdateDialog.preload}
      onClick={() => open({ kind: 'update' })}
    >
      <span className="font-mono">{version || '—'}</span>
      {update.shouldNotify && update.release ? (
        <span className="sidebar-version-tag">
          <ArrowUpCircle size={12} aria-hidden="true" />
          <span role="status">{update.release.tag_name}</span>
        </span>
      ) : (
        <>
          <Info size={14} className="sidebar-version-icon" aria-hidden="true" />
          <span className="sidebar-version-hint">检查更新</span>
        </>
      )}
    </button>
  )
}
