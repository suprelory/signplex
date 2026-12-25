import { ArrowUpCircle, Info, RefreshCw } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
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
  const version = update.currentVersion || '—'
  const description = updateDescription(update)
  const announcement = update.shouldNotify && update.release ? `发现新版本：${update.release.tag_name}` : ''

  return (
    <Button
      variant={update.shouldNotify ? 'outline' : 'ghost'}
      size="sm"
      className={update.shouldNotify ? 'update-trigger has-update' : 'update-trigger'}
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
      <span className="update-trigger-version font-mono">{version}</span>
      <Badge variant={update.shouldNotify ? 'info' : 'ghost'} className="update-trigger-badge w-14 px-0" aria-hidden="true">
        {update.shouldNotify ? '新版本' : '检查更新'}
      </Badge>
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
  if (!version && !update.shouldNotify) return null
  const description = updateDescription(update)

  return (
    <button
      type="button"
      className={update.shouldNotify ? 'sidebar-version has-update' : 'sidebar-version'}
      aria-label={description}
      title={description}
      onPointerEnter={SystemUpdateDialog.preload}
      onFocus={SystemUpdateDialog.preload}
      onClick={() => open({ kind: 'update' })}
    >
      <span className="font-mono">{version || '未知版本'}</span>
      {update.shouldNotify && update.release ? (
        <span className="sidebar-version-tag">
          <ArrowUpCircle size={12} aria-hidden="true" />
          <span>{update.release.tag_name}</span>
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
