import { Table, TableHeader, TableRow, TableHead, TableBody, TableCell } from '@/components/ui/table'
import { Card } from '@/components/ui/card'
import { useState } from 'react'
import {
  ChevronRight,
  ClipboardList,
  ExternalLink,
  ListFilter,
  ListTree,
  LoaderCircle,
  RotateCw,
} from 'lucide-react'
import { api, challengeKinds, clock, completed, formatUSD, message, resultLabel } from './api'
import type { Attempt, Batch, Page, Run, SiteView } from './api'
import { Pagination, usePagination } from './pagination'
import { Empty, Modal, PageHead, PanelHead, Problem, StateTag } from './ui'
import { useUIStore } from '@/stores/ui'
import { useSites, useWorkspaceStore } from '@/stores/workspace'
import { verificationResults } from '@/lib/verification-labels'
import { HistoryCleanup } from './history-cleanup'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect } from '@/components/ui/native-select'
import { usePolling } from '@/hooks/use-polling'

const running = (state: string) => ['pending', 'checking', 'submitting', 'verifying'].includes(state)

function reward(run: Run) {
  const value = run.reward_value
  if (value == null) return '—'
  switch (run.reward_source) {
    case 'quota_usd': return formatUSD(value)
    case 'custom_usd': return formatUSD(value)
    case 'current_rate_usd': return formatUSD(value) + '（按当前比例）'
    case 'balance_estimate_usd': return formatUSD(value) + '（估算）'
    case 'quota': return BigInt(value).toLocaleString('en-US') + ' quota（美元换算比例不可用）'
    default: return value
  }
}

function receiptDateMessage(run: Run) {
  if (run.site_kind === 'new-api' && run.remote_day && run.remote_day !== run.target_day &&
      (run.reason === 'date_mismatch' || run.reason === 'no_record')) {
    return `原站签到计入 ${run.remote_day}，任务目标日期为 ${run.target_day}`
  }
  return ''
}

export function History() {
  const sites = useSites()
  const revision = useWorkspaceStore(state => state.revision)
  const refresh = useWorkspaceStore(state => state.refresh)
  const open = useUIStore(state => state.open)
  const [site, setSite] = useState('')
  const [account, setAccount] = useState('')
  const [day, setDay] = useState('')
  const [result, setResult] = useState<{ query: string; data: Page } | null>(null)
  const [error, setError] = useState('')
  const [cleanupRevision, setCleanupRevision] = useState(0)
  const selected = sites.find((s) => s.site_id === site)
  const paging = usePagination(result?.data.total)
  const query = new URLSearchParams({
    site_id: site, account_id: account, day, offset: String(paging.offset), limit: String(paging.pageSize),
  }).toString()
  const page = result?.query === query ? result.data : null
  usePolling(async signal => {
    const data = await api<Page>('/runs?' + query, 'GET', undefined, signal)
    if (!signal.aborted) { setResult({ query, data }); setError('') }
    return data.items.some(run => running(run.state)) ? 5000 : 60000
  }, [query, revision, cleanupRevision], { onError: err => setError(message(err)) })
  function filter(change: () => void) {
    setError('')
    setResult(null)
    paging.setPage(1)
    change()
  }
  return (
    <>
      <PageHead title="执行记录" sub="按业务日期查询签到结果，查看每个任务的请求与回执">
        <HistoryCleanup sites={sites} siteID={site} accountID={account} changed={() => {
          paging.setPage(1)
          setCleanupRevision(n => n + 1)
          void refresh({ invalidate: false })
        }} />
      </PageHead>
      <Card asChild><section className="panel">
        <PanelHead title="签到记录" icon={ClipboardList} />
        <div className="filters">
          <ListFilter size={17} />
          <label>
            站点
            <NativeSelect
              aria-label="按站点筛选"
              value={site}
              onChange={(e) =>
                filter(() => {
                  setSite(e.target.value)
                  setAccount('')
                })
              }
            >
              <option value="">全部站点</option>
              {sites.map((s) => (
                <option key={s.site_id} value={s.site_id}>
                  {s.name}
                </option>
              ))}
            </NativeSelect>
          </label>
          <label>
            账号
            <NativeSelect
              aria-label="按账号筛选"
              disabled={!selected}
              value={account}
              onChange={(e) => filter(() => setAccount(e.target.value))}
            >
              <option value="">全部账号</option>
              {selected?.accounts.map((a) => (
                <option key={a.account_id} value={a.account_id}>
                  {a.name}
                </option>
              ))}
            </NativeSelect>
          </label>
          <label>
            业务日期
            <Input type="date" value={day} onChange={(e) => filter(() => setDay(e.target.value))} />
          </label>
          {(site || day) && (
            <Button
              variant="ghost" size="inline"
              onClick={() =>
                filter(() => {
                  setSite('')
                  setAccount('')
                  setDay('')
                })
              }
            >
              重置
            </Button>
          )}
        </div>
        {error ? (
          <Problem text={error} />
        ) : !page ? (
          <p className="loading" role="status">
            正在读取记录…
          </p>
        ) : page.items.length === 0 ? (
          <Empty
            icon={ClipboardList}
            title={site || day ? '没有匹配的记录' : '还没有执行记录'}
            detail={
              site || day
                ? '可调整站点、账号或日期筛选条件。'
                : '定时或手动完成第一次签到后，结果将在这里显示。'
            }
          />
        ) : (
          <div className="table-scroll">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>业务日期</TableHead>
                  <TableHead>站点 / 账号</TableHead>
                  <TableHead>签到状态</TableHead>
                  <TableHead>触发方式</TableHead>
                  <TableHead>签到奖励</TableHead>
                  <th aria-label="详情" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {page.items.map((run) => (
                  <TableRow key={run.run_id}>
                    <TableCell className="numeric">{run.target_day}</TableCell>
                    <TableCell>
                      <strong>{run.account_name}</strong>
                      <small>{sites.find((s) => s.site_id === run.site_id)?.name}</small>
                    </TableCell>
                    <TableCell>
                      <StateTag value={run.state} />
                      {run.challenge && <small>{challengeKinds[run.challenge]}</small>}
                    </TableCell>
                    <TableCell>{run.first_trigger === 'manual' ? '手动' : '定时'}</TableCell>
                    <TableCell className="numeric">
                      {reward(run)}
                    </TableCell>
                    <TableCell>
                      <Button variant="ghost" size="inline" onClick={() => open({ kind: 'run', id: run.run_id })}>
                        详情
                        <ChevronRight size={14} />
                      </Button>
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
        <Pagination {...paging} />
      </section></Card>
    </>
  )
}

function attemptName(run: Run, attempt: Attempt) {
  if (attempt.endpoint === '/api/user/self') return '核实账号会话'
  if (run.site_kind === 'agentrouter') {
    if (attempt.endpoint === '/api/user/login') return '登录并签到'
    if (attempt.endpoint === '/api/log/self/') return '核对本人签到日志'
    if (!attempt.endpoint) return '检查本地会话'
  }
  if (attempt.result_code === 'receipt_only') return '检查核对方式'
  return { status: '查询签到状态', submit: '提交签到', verify: '核对远端记录' }[attempt.step] ?? attempt.step
}

export function RunDetail({
  id,
  sites,
  close,
  changed,
}: {
  id: number
  sites: SiteView[]
  close: () => void
  changed: () => void
}) {
  const [run, setRun] = useState<Run | null>(null)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [reload, setReload] = useState(0)
  const path = '/runs/' + id
  const site = sites.find(s => s.site_id === run?.site_id)
  const lastAction = run?.attempts?.slice().reverse().find(a => run.site_kind === 'anyrouter'
    ? a.result_code !== 'receipt_only' : a.step !== 'verify' || a.result_code === 'interaction_required')
  const challenge = !completed(run?.state) && lastAction &&
    lastAction.challenge && challengeKinds[lastAction.challenge]
  const dateMessage = run && receiptDateMessage(run)
  const showOriginal = run && !completed(run.state) && (challenge || run.receipt_only || dateMessage)
  usePolling(async signal => {
    const result = await api<Run>(path, 'GET', undefined, signal)
    if (!signal.aborted) { setRun(result); setError('') }
    return running(result.state) ? 3000 : result.next_try_at ? 30000 : false
  }, [path, reload], { enabled: !busy, onError: err => setError(message(err)) })
  async function verify() {
    setBusy(true)
    setError('')
    try {
      await api(path + '/verify', 'POST')
      setReload((n) => n + 1)
      changed()
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal
      title={'任务 #' + id}
      sub={(run && run.account_name + ' / ' + run.target_day) || undefined}
      close={close}
      busy={busy}
    >
      <div className="form-body">
        {error && <Problem text={error} />}
        {run ? (
          <>
            <dl className="detail-list">
              <div>
                <dt>结果</dt>
                <dd>
                  <StateTag value={run.state} />
                </dd>
              </div>
              <div>
                <dt>站点时区</dt>
                <dd>{run.timezone}</dd>
              </div>
              {run.reason && (
                <div>
                  <dt>原因</dt>
                  <dd>{dateMessage || resultLabel(run.reason, run.challenge, run.site_kind)}</dd>
                </div>
              )}
              <div>
                <dt>签到奖励</dt>
                <dd>{reward(run)}</dd>
              </div>
              {run.next_try_at && (
                <div>
                  <dt>下次尝试</dt>
                  <dd>{clock(run.next_try_at, run.timezone, true)}</dd>
                </div>
              )}
              {run.remote_day && (
                <div>
                  <dt>回执日期</dt>
                  <dd>{run.remote_day}</dd>
                </div>
              )}
            </dl>
            {challenge && lastAction && <p className="hint">
              {run.site_kind === 'anyrouter' && <>
                {challenge === 'Turnstile' ? 'Turnstile 验证尚未完成。' : `${lastAction.endpoint === '/api/user/self' ? '读取账号资料' : attemptName(run, lastAction)}时遇到原站浏览器验证（${challenge}）。`}
                {run.submit_attempted ? '已尝试提交，结果待确认。' : '本次尚未提交签到。'}
              </>}
              请使用「{run.account_name}」打开原站，核实 {run.target_day} 的签到记录。如仍待签到，请在原站完成验证与签到。
              {run.receipt_only ? '该站点仅提供签到回执。' : '在原站处理后可返回这里点击「只读核对」。'}</p>}
            {!challenge && run.receipt_only && !completed(run.state) && <p className="hint">该站点仅提供签到回执，请在原站查看当天的签到记录。</p>}
            {dateMessage && <p className="hint">请核对站点时区与原站的换日时间。原站出现目标日签到记录后，点击「只读核对」即可更新此任务。</p>}
            {!!run.verification_tasks?.length && <>
              <h3 className="attempt-heading">Turnstile 验证任务</h3>
              <ol className="attempts">
                {run.verification_tasks.map((task, i) => <li key={i}>
                  <div className="attempt-dot" />
                  <div><strong>{task.provider === 'pigeonw' ? 'PigeonW' : 'SolverQ'}</strong>
                    <small>{clock(task.started_at, run.timezone, true)}
                      {task.http_status ? ' · HTTP ' + task.http_status : ''}
                      {task.finished_at != null ? ' · ' + Math.max(0, task.finished_at - task.started_at) + ' 秒' : ''}
                    </small></div>
                  <span>{task.result_code === 'ok' ? '已取得验证结果' : verificationResults[task.result_code] ?? task.result_code}</span>
                </li>)}
              </ol>
            </>}
            <h3 className="attempt-heading">
              <ListTree size={17} />
              请求尝试
            </h3>
            {!run.attempts?.length ? (
              <p className="hint">还没有请求尝试。</p>
            ) : (
              <ol className="attempts">
                {run.attempts.map((a, i) => (
                  <li key={i}>
                    <div className="attempt-dot" />
                    <div>
                      <strong>
                        {attemptName(run, a)}
                      </strong>
                      <small>
                        {a.endpoint && <>{a.method || (a.step === 'submit' ? 'POST' : 'GET')} {a.endpoint} · </>}
                        {clock(a.started_at, run.timezone, true)} · 凭据 v{a.credential_version}
                        {a.http_status ? ' · HTTP ' + a.http_status : ''}
                      </small>
                      {a.detail && <small>{a.detail}</small>}
                    </div>
                    <span>{a.finished_at ? resultLabel(a.result_code, a.challenge, run.site_kind) : '进行中'}</span>
                  </li>
                ))}
              </ol>
            )}
          </>
        ) : (
          !error && <p role="status">正在读取任务…</p>
        )}
      </div>
      <footer className="modal-footer">
        <Button variant="outline" disabled={busy} onClick={close}>
          关闭
        </Button>
        {showOriginal && site && <Button asChild variant="outline"><a href={site.base_url} target="_blank" rel="noopener noreferrer">
          <ExternalLink />打开原站
        </a></Button>}
        {run && !run.receipt_only && !completed(run.state) && (
          <Button variant="default" disabled={busy} onClick={verify}>
            {busy ? <LoaderCircle className="spin" /> : <RotateCw />}只读核对
          </Button>
        )}
      </footer>
    </Modal>
  )
}

export function BatchResult({ batch, close }: { batch: Batch; close: () => void }) {
  const open = useUIStore(state => state.open)
  const summary = [`完成 ${batch.completed} / ${batch.total} 个账号`]
  if (batch.accounts.some((r) => r.site_kind === 'new-api' || r.reward_source === 'custom_usd')) {
    summary.push(batch.new_reward_usd == null ? '本次新领奖励暂无法换算为 USD' : '本次新领 ' + formatUSD(batch.new_reward_usd))
  }
  return (
    <Modal
      title="签到结果"
      sub={summary.join(' · ')}
      close={close}
    >
      <div className="form-body batch-list">
        {batch.accounts.map((r) => (
          <Button variant="outline" className="h-auto w-full justify-start whitespace-normal text-left" key={r.run_id} onClick={() => open({ kind: 'run', id: r.run_id })}>
            <span>
              <strong>{r.account_name}</strong>
              <small>{receiptDateMessage(r) || (r.reason ? resultLabel(r.reason, r.challenge, r.site_kind) : r.target_day)}</small>
              {completed(r.state) && <small>{r.site_kind === 'anyrouter' ? '当日奖励' : '签到奖励'} · {reward(r)}</small>}
            </span>
            <StateTag value={r.state} />
            <ChevronRight size={15} />
          </Button>
        ))}
      </div>
      <footer className="modal-footer">
        <Button variant="default" onClick={close}>
          完成
        </Button>
      </footer>
    </Modal>
  )
}
