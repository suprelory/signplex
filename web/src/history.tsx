import { Table, TableHeader, TableRow, TableHead, TableBody, TableCell } from '@/components/ui/table'
import { Card } from '@/components/ui/card'
import { useState } from 'react'
import type { ReactNode } from 'react'
import {
  ChevronRight,
  ClipboardList,
  ExternalLink,
  ListTree,
  LoaderCircle,
  RotateCw,
} from 'lucide-react'
import { api, canRetry, challengeKinds, clock, completed, formatDecimal, formatUSD, formatUSDExact, message, networkCauses, resultLabel, retrying, running, runState } from './api'
import type { Attempt, Page, Run, SiteView } from './api'
import { Pagination, usePagination } from './pagination'
import { Empty, Modal, PageHead, PanelHead, Problem, StateTag } from './ui'
import { useUIStore } from '@/stores/ui'
import { useSites, useWorkspaceStore } from '@/stores/workspace'
import { platformName, verificationResults } from '@/lib/verification-labels'
import { HistoryCleanup } from './history-cleanup'
import { Button } from '@/components/ui/button'
import { HistoryFilters } from '@/components/history-filters'
import { CopyButton } from '@/components/copy-button'
import { replaceRunParams, useRouteSearch } from '@/lib/route'
import { Skeleton } from '@/components/loading'
import { usePolling } from '@/hooks/use-polling'
import { ValueDetails } from '@/components/time-value'

function Reward({ run, interactive = true }: { run: Run; interactive?: boolean }) {
  const { reward_value: value, reward_source: source } = run
  if (value == null) return '—'
  const usd = source === 'quota_usd' || source === 'custom_usd' || source === 'log_usd' ||
    source === 'sub2api_usd' || source === 'current_rate_usd'
  const amount = source === 'quota' ? BigInt(value).toLocaleString('en-US') + ' quota'
    : usd ? formatUSD(value) : formatDecimal(value)
  const exact = source === 'quota' ? value + ' quota' : usd ? formatUSDExact(value) : value
  const note = source === 'current_rate_usd' ? '按当前比例' : source === 'quota' ? '美元换算比例不可用' : ''
  const notes = note ? '（' + note + '）' : ''
  return <>
    {interactive ? <ValueDetails
      detail={'原始签到奖励 · ' + exact + (notes ? ' · ' + note : '')}
      label={'签到奖励，' + amount + notes}
      title="签到奖励"
      items={[{ label: '原始数值', value: exact }]}
      note={note || undefined}
    ><span className="numeric">{amount}</span></ValueDetails> : <span className="numeric">{amount}</span>}
    {note && <span className="reward-note">{notes}</span>}
  </>
}

function receiptDateMessage(run: Run) {
  if (run.new_api_day?.later_day && !completed(run.state)) return `原站已有 ${run.new_api_day.later_day} 的记录，晚于目标日 ${run.target_day}`
  if (run.site_kind === 'new-api' && run.remote_day && run.remote_day !== run.target_day &&
      (run.reason === 'date_mismatch' || run.reason === 'no_record')) {
    return `原站签到计入 ${run.remote_day}，任务目标日期为 ${run.target_day}`
  }
  return ''
}

function NewAPIDayHint({ run }: { run: Run }) {
  const day = run.new_api_day
  const waiting = runState(run) === 'waiting_day'
  return <>
    {day?.record_only && <p className="hint">月度记录已有 {run.target_day} 的签到，原站查询时显示今日未签。请核对站点时区与原站的换日时间。</p>}
    {day?.last_signed_at && day.first_unsigned_at && <p className="hint">
      原站在 {clock(day.last_signed_at, run.timezone, true)} 显示已签，至 {clock(day.first_unsigned_at, run.timezone, true)} 已变为未签。以上时间按 {run.timezone} 显示。
    </p>}
    {waiting ? <p className="hint">
      请核对站点时区。系统将在目标日内继续检查月度记录。{run.submit_attempted
        ? '仅在观察到原站从已签变为未签，且目标日仍无记录时，才会再提交一次。'
        : '原站显示未签且目标日仍无记录时，系统会继续签到。'}「只读核对」仅查询状态。
    </p> : receiptDateMessage(run) && <p className="hint">请核对站点时区与原站的换日时间。原站出现目标日签到记录后，点击「只读核对」即可更新此任务。</p>}
  </>
}

const historyColumns = [
  ['业务日期', 'date'], ['站点 / 账号', undefined], ['签到状态', 'status'],
  ['触发方式', undefined], ['签到奖励', 'amount'], ['详情', 'actions'],
] as const

function RunTable({ items, sites, open }: { items: Run[]; sites: SiteView[]; open: (id: number) => void }) {
  const names = new Map(sites.map(site => [site.site_id, site.name]))
  return <div className="table-scroll"><Table className="history-table" aria-label="签到记录">
    <TableHeader><TableRow>{historyColumns.map(([title, column]) => <TableHead key={title} column={column}>{title}</TableHead>)}</TableRow></TableHeader>
    <TableBody>{items.map(run => {
      const cells: Record<typeof historyColumns[number][0], ReactNode> = {
        '业务日期': <span className="numeric">{run.target_day}</span>,
        '站点 / 账号': <><strong>{run.account_name}</strong><small>{names.get(run.site_id)}</small></>,
        '签到状态': <><StateTag value={runState(run)} />{retrying(run) && <small>等待重试：{clock(run.next_try_at!, run.timezone, true)}</small>}{run.challenge && <small>{challengeKinds[run.challenge]}</small>}</>,
        '触发方式': run.first_trigger === 'manual' ? '手动' : '定时',
        '签到奖励': <Reward run={run} />,
        '详情': <Button variant="ghost" size="inline" onClick={() => open(run.run_id)}>详情<ChevronRight size={14} /></Button>,
      }
      return <TableRow key={run.run_id}>{historyColumns.map(([title, column]) =>
        <TableCell key={title} column={column} data-label={title}>{cells[title]}</TableCell>)}</TableRow>
    })}</TableBody>
  </Table></div>
}

export function History() {
  const sites = useSites()
  const revision = useWorkspaceStore(state => state.revision)
  const refresh = useWorkspaceStore(state => state.refresh)
  const open = useUIStore(state => state.open)
  const params = new URLSearchParams(useRouteSearch())
  const filters = { site: params.get('site') ?? '', account: params.get('account') ?? '', day: params.get('day') ?? '', state: params.get('state') ?? '' }
  const criteria = new URLSearchParams({ site_id: filters.site, account_id: filters.account, day: filters.day, state: filters.state }).toString()
  const [result, setResult] = useState<{ criteria: string; query: string; data: Page } | null>(null)
  const [failure, setFailure] = useState<{ query: string; text: string } | null>(null)
  const [reload, setReload] = useState(0)
  const paging = usePagination(result?.criteria === criteria ? result.data.total : undefined, params)
  const query = criteria + '&offset=' + paging.offset + '&limit=' + paging.pageSize
  const page = result?.data
  const stale = !!result && result.query !== query
  const error = failure?.query === query ? failure.text : ''
  const filtered = Object.values(filters).some(Boolean)
  usePolling(async signal => {
    const data = await api<Page>('/runs?' + query, 'GET', undefined, signal)
    if (!signal.aborted) { setResult({ criteria, query, data }); setFailure(null) }
    return data.items.some(run => running(runState(run)) || retrying(run)) ? 5000 : 60000
  }, [query, revision, reload], { onError: err => setFailure({ query, text: message(err) }) })
  return <>
    <PageHead title="执行记录" sub="按业务日期查询签到结果，查看每个任务的请求与回执">
      <HistoryCleanup sites={sites} siteID={filters.site} accountID={filters.account} changed={() => {
        setReload(n => n + 1)
        void refresh({ invalidate: false })
      }} />
    </PageHead>
    <Card asChild><section className="panel history-panel">
      <PanelHead title="签到记录" icon={ClipboardList}>
        {stale && !error && <span className="history-loading" role="status"><LoaderCircle className="spin" size={16} />正在更新记录…</span>}
      </PanelHead>
      <HistoryFilters sites={sites} value={filters} change={next => { replaceRunParams({ ...next, page: '' }); setFailure(null) }} />
      {error && <div className="history-error"><Problem text={error + (stale ? '。当前显示上一次查询的结果。' : '')} />
        <Button variant="outline" size="sm" onClick={() => { setFailure(null); setReload(n => n + 1) }}>重试</Button></div>}
      <div className="history-results" data-stale={stale} inert={stale} aria-busy={stale && !error}>
        {page ? page.items.length > 0 ? <RunTable items={page.items} sites={sites} open={id => open({ kind: 'run', id })} />
          : <Empty icon={ClipboardList} title={filtered ? '没有匹配的记录' : '还没有执行记录'}
              detail={filtered ? '可调整筛选条件。' : '定时或手动完成第一次签到后，结果将在这里显示。'} />
          : !error && <Skeleton shape="table" rows={paging.pageSize} label="正在读取记录…" />}
      </div>
      <Pagination {...paging} total={page?.total ?? 0} />
    </section></Card>
  </>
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
  const lastAction = run?.attempts?.slice().reverse().find(a => a.step !== 'verify' || a.result_code === 'interaction_required')
  const challenge = !completed(run?.state) && lastAction &&
    lastAction.challenge && challengeKinds[lastAction.challenge]
  const dateMessage = run && receiptDateMessage(run)
  const showOriginal = run && !completed(run.state) && (challenge || run.receipt_only || dateMessage || run.new_api_day?.waiting)
  usePolling(async signal => {
    const result = await api<Run>(path, 'GET', undefined, signal)
    if (!signal.aborted) { setRun(result); setError('') }
    return running(runState(result)) ? 3000 : result.next_try_at ? 30000 : false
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
  async function retry() {
    setBusy(true)
    setError('')
    try {
      const result = await api<Run>(path + '/retry', 'POST')
      setRun(result)
      setReload(n => n + 1)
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
      variant="drawer"
    >
      <div className="form-body">
        {error && <Problem text={error} />}
        {run ? (
          <>
            <dl className="detail-list">
              <div>
                <dt>任务编号</dt>
                <dd className="inline-copy numeric">#{id}<CopyButton value={String(id)} label="复制任务编号" /></dd>
              </div>
              <div>
                <dt>结果</dt>
                <dd>
                  <StateTag value={runState(run)} />
                  {retrying(run) && <span> 等待重试</span>}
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
                <dd><Reward run={run} /></dd>
              </div>
              {run.next_try_at && (
                <div>
                  <dt>{runState(run) === 'waiting_day' ? '下次核对' : '下次尝试'}</dt>
                  <dd>{clock(run.next_try_at, run.timezone, true)}</dd>
                </div>
              )}
              {run.retry_not_before && <div><dt>原站要求等待至</dt><dd>{clock(run.retry_not_before, run.timezone, true)}</dd></div>}
              {run.remote_day && (
                <div>
                  <dt>回执日期</dt>
                  <dd>{run.remote_day}</dd>
                </div>
              )}
            </dl>
            {run.site_kind === 'custom-http' && <p className="hint">
              已执行 {run.execution_count ?? 0} 次。{retrying(run) ? `本轮失败 ${run.retry_count ?? 0} 次，到期后重新执行签到流程。` : run.state === 'failed' ? '自动重试已停止，可检查原因后重新签到。' : ''}
            </p>}
            {challenge && lastAction && <p className="hint">
              {run.site_kind === 'anyrouter' && <>
                {challenge === 'Turnstile' ? 'Turnstile 验证尚未完成。' : `${lastAction.endpoint === '/api/user/self' ? '读取账号资料' : attemptName(run, lastAction)}时遇到原站浏览器验证（${challenge}）。`}
                {run.submit_attempted ? '已尝试提交，结果待确认。' : '本次尚未提交签到。'}
              </>}
              请使用「{run.account_name}」打开原站，核实 {run.target_day} 的签到记录。如仍待签到，请在原站完成验证与签到。
              {run.receipt_only ? '该站点仅提供签到回执。' : '在原站处理后可返回这里点击「只读核对」。'}</p>}
            {!challenge && run.receipt_only && !completed(run.state) && <p className="hint">该站点未配置状态查询，重试时会再次发送签到请求。</p>}
            {run.site_kind === 'new-api' && <NewAPIDayHint run={run} />}
            {!!run.verification_tasks?.length && <>
              <h3 className="attempt-heading">Turnstile 验证任务</h3>
              <ol className="attempts">
                {run.verification_tasks.map((task, i) => <li key={i}>
                  <div className="attempt-dot" />
                  <div><strong>{platformName(task.provider)}</strong>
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
                        {a.execution_no ? ` · 第 ${a.execution_no} 次执行` : ''}
                      </strong>
                      <small>
                        {a.endpoint && <>{a.method || (a.step === 'submit' ? 'POST' : 'GET')} {a.endpoint} · </>}
                        {a.trigger_mode && <>{({ auto: '自动', manual: '手动', verify: '只读核对' } as Record<string, string>)[a.trigger_mode] ?? a.trigger_mode} · </>}
                        {clock(a.started_at, run.timezone, true)} · 凭据 v{a.credential_version}
                        {a.http_status ? ' · HTTP ' + a.http_status : ''}
                      </small>
                      {a.detail && <small>{a.detail}</small>}
                      {a.network_cause && <small>{networkCauses[a.network_cause] ?? '网络传输失败'}</small>}
                    </div>
                    <span>{a.finished_at ? resultLabel(a.result_code, a.challenge, run.site_kind) : '进行中'}</span>
                  </li>
                ))}
              </ol>
            )}
          </>
        ) : (
          !error && <Skeleton label="正在读取任务…" shape="detail" rows={5} />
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
        {run && canRetry(run) && <Button variant="default" disabled={busy} onClick={retry}>
          {busy ? <LoaderCircle className="spin" /> : <RotateCw />}重新签到
        </Button>}
      </footer>
    </Modal>
  )
}

export function BatchResult({ id, close }: { id: string; close: () => void }) {
  const open = useUIStore(state => state.open)
  const batch = useUIStore(state => state.batches.get(id))
  if (!batch) return null
  const processed = batch.accounts.filter(r => !running(runState(r))).length
  const summary = batch.running ? [`已处理 ${processed} / ${batch.total} 个账号`] : [`完成 ${batch.completed} / ${batch.total} 个账号`]
  let summaryContent: ReactNode = summary.join(' · ')
  if (!batch.running && batch.accounts.some((r) => r.site_kind === 'new-api' || r.site_kind === 'sub2api' || r.reward_source === 'custom_usd')) {
    if (batch.new_reward_usd == null) {
      summary.push('本次新领奖励暂无法换算为 USD')
      summaryContent = summary.join(' · ')
    } else {
      const amount = formatUSD(batch.new_reward_usd)
      summary.push('本次新领 ' + amount)
      summaryContent = <>{summary[0]} · 本次新领 <ValueDetails
        detail={'原始新领奖励 · ' + formatUSDExact(batch.new_reward_usd)}
        label={'本次新领奖励，' + amount}
        title="本次新领奖励"
        items={[{ label: '原始数值', value: formatUSDExact(batch.new_reward_usd) }]}
      ><span className="numeric">{amount}</span></ValueDetails></>
    }
  }
  return (
    <Modal
      title={batch.running ? '正在签到' : '签到结果'}
      sub={summaryContent}
      close={close}
    >
      <div className="form-body batch-list" aria-busy={batch.running}>
        <span className="sr-only" role="status">{batch.running ? summary[0] : '签到已结束，' + summary[0]}</span>
        {batch.error && <Problem text={batch.error} />}
        {batch.running && <p className="hint batch-progress"><LoaderCircle className="spin" size={15} />关闭此窗口后签到仍在后台继续，结束时会提示结果。</p>}
        {batch.accounts.map((r) => (
          <Button variant="outline" className="h-auto w-full justify-start whitespace-normal text-left" key={r.run_id} onClick={() => open({ kind: 'run', id: r.run_id })}>
            <span>
              <strong>{r.account_name}</strong>
              <small>{receiptDateMessage(r) || (r.reason ? resultLabel(r.reason, r.challenge, r.site_kind) : r.target_day)}</small>
              {completed(r.state) && <small>{r.site_kind === 'anyrouter' ? '当日奖励' : '签到奖励'} · <Reward run={r} interactive={false} /></small>}
            </span>
            <StateTag value={runState(r)} />
            {retrying(r) && <small>等待重试</small>}
            <ChevronRight size={15} />
          </Button>
        ))}
      </div>
      <footer className="modal-footer">
        <Button variant={batch.running ? 'outline' : 'default'} onClick={close}>
          {batch.running ? '在后台继续' : '完成'}
        </Button>
      </footer>
    </Modal>
  )
}
