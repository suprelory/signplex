import { ArrowUpRight, RefreshCw } from 'lucide-react'
import { clock, updateErrorMessage } from './api'
import { Modal } from './ui'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ReleaseNotes } from '@/components/release-notes'
import { useSystemUpdate } from '@/stores/update'

export function SystemUpdateDialog({ close }: { close: () => void }) {
  const update = useSystemUpdate()
  const { release, snapshot } = update
  const releaseUrl = release?.html_url || snapshot?.repository_url || ''
  const canIgnore = Boolean(release && (update.hasUpdate || update.comparison === 'unknown' || update.isIgnored))

  let statusText = '尚未检查版本更新。'
  if (update.checking) {
    statusText = '正在检查最新版本…'
  } else if (release) {
    if (update.isIgnored) {
      statusText = `已忽略版本 ${release.tag_name} 的更新提醒。`
    } else if (update.hasUpdate) {
      statusText = `发现新版本：${release.tag_name}`
    } else if (update.comparison === 'unknown') {
      statusText = '当前版本无法自动比较。'
    } else {
      statusText = '当前已是最新版本。'
    }
  } else if (snapshot?.last_checked_at) {
    statusText = '暂无已发布的版本。'
  } else if (snapshot && !snapshot.auto_check) {
    statusText = '自动检查已关闭。'
  }

  return (
    <Modal title="版本与更新" close={close}>
      <div className="form-body update-dialog-body">
        <dl className="update-meta">
          <div>
            <dt>当前版本</dt>
            <dd className="font-mono">{update.currentVersion || '未知版本'}</dd>
          </div>
          <div>
            <dt>最新版本</dt>
            <dd className="update-latest-value font-mono">
              <span>{release?.tag_name || '未知'}</span>
              {release?.prerelease && <Badge variant="warning">预发布</Badge>}
            </dd>
          </div>
          {release?.published_at ? (
            <div>
              <dt>发布时间</dt>
              <dd>{clock(release.published_at, undefined, 'full')}</dd>
            </div>
          ) : null}
          {update.startedAt ? (
            <div>
              <dt>服务启动</dt>
              <dd>{clock(update.startedAt, undefined, 'full')}</dd>
            </div>
          ) : null}
        </dl>

        <p role="status" aria-live="polite" className="update-status-text">
          {statusText}
        </p>

        {!update.online && (
          <Alert>
            <AlertDescription>当前离线，联网后自动检查。</AlertDescription>
          </Alert>
        )}

        {snapshot?.error_code && (
          <Alert variant="destructive">
            <AlertDescription>
              <div>{updateErrorMessage(snapshot.error_code)}</div>
              {release && <div className="mt-1">正在显示上次检查结果。</div>}
            </AlertDescription>
          </Alert>
        )}

        {release?.body && <ReleaseNotes content={release.body} />}
      </div>

      <div className="modal-footer update-dialog-footer">
        {canIgnore && (
          <Button
            variant="ghost"
            className="update-ignore-button"
            onClick={() => update.setIgnored(!update.isIgnored)}
          >
            {update.isIgnored ? '恢复提醒' : '忽略此版本'}
          </Button>
        )}
        <div className="update-dialog-actions">
          <Button
            variant="outline"
            disabled={update.checking || !update.online}
            onClick={() => void update.checkNow()}
          >
            <RefreshCw size={15} className={update.checking ? 'spin' : ''} />
            {update.checking ? '检查中…' : '重新检查'}
          </Button>
          {releaseUrl && (
            <Button asChild>
              <a href={releaseUrl} target="_blank" rel="noopener noreferrer">
                前往 GitHub
                <ArrowUpRight size={15} />
              </a>
            </Button>
          )}
        </div>
      </div>
    </Modal>
  )
}
