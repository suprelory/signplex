import { useEffect, useState } from 'react'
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
import type { Controls } from './ui'
import { verificationResults } from './verification-platforms'
import { HistoryCleanup } from './history-cleanup'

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

export function History({ sites, revision, ui }: { sites: SiteView[]; revision: number; ui: Controls }) {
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
  useEffect(() => {
    const ctrl = new AbortController()
    setError('')
    api<Page>('/runs?' + query, 'GET', undefined, ctrl.signal)
      .then((data) => {
        if (!ctrl.signal.aborted) setResult({ query, data })
      })
      .catch((err) => {
        if (!ctrl.signal.aborted) setError(message(err))
      })
    return () => ctrl.abort()
  }, [query, revision, cleanupRevision])
  function filter(change: () => void) {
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
          ui.act('history-cleanup-refresh', async () => {})
        }} />
      </PageHead>
      <section className="panel">
        <PanelHead title="签到记录" icon={ClipboardList} />
        <div className="filters">
          <ListFilter size={17} />
          <label>
            站点
            <select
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
            </select>
          </label>
          <label>
            账号
            <select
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
            </select>
          </label>
          <label>
            业务日期
            <input type="date" value={day} onChange={(e) => filter(() => setDay(e.target.value))} />
          </label>
          {(site || day) && (
            <button
              className="quiet"
              onClick={() =>
                filter(() => {
                  setSite('')
                  setAccount('')
                  setDay('')
                })
              }
            >
              重置
            </button>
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
            <table>
              <thead>
                <tr>
                  <th>业务日期</th>
                  <th>站点 / 账号</th>
                  <th>签到状态</th>
                  <th>触发方式</th>
                  <th>签到奖励</th>
                  <th aria-label="详情" />
                </tr>
              </thead>
              <tbody>
                {page.items.map((run) => (
                  <tr key={run.run_id}>
                    <td className="numeric">{run.target_day}</td>
                    <td>
                      <strong>{run.account_name}</strong>
                      <small>{sites.find((s) => s.site_id === run.site_id)?.name}</small>
                    </td>
                    <td>
                      <StateTag value={run.state} />
                      {run.challenge && <small>{challengeKinds[run.challenge]}</small>}
                    </td>
                    <td>{run.first_trigger === 'manual' ? '手动' : '定时'}</td>
                    <td className="numeric">
                      {reward(run)}
                    </td>
                    <td>
                      <button className="quiet" onClick={() => ui.open({ kind: 'run', id: run.run_id })}>
                        详情
                        <ChevronRight size={14} />
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <Pagination {...paging} />
      </section>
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
  useEffect(() => {
    const ctrl = new AbortController()
    setError('')
    api<Run>(path, 'GET', undefined, ctrl.signal)
      .then((r) => {
        if (!ctrl.signal.aborted) setRun(r)
      })
      .catch((err) => {
        if (!ctrl.signal.aborted) setError(message(err))
      })
    return () => ctrl.abort()
  }, [path, reload])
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
        <button className="secondary" onClick={close}>
          关闭
        </button>
        {showOriginal && site && <a className="secondary" href={site.base_url} target="_blank" rel="noopener noreferrer">
          <ExternalLink />打开原站
        </a>}
        {run && !run.receipt_only && !completed(run.state) && (
          <button className="primary" disabled={busy} onClick={verify}>
            {busy ? <LoaderCircle className="spin" /> : <RotateCw />}只读核对
          </button>
        )}
      </footer>
    </Modal>
  )
}

export function BatchResult({ batch, close, ui }: { batch: Batch; close: () => void; ui: Controls }) {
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
          <button key={r.run_id} onClick={() => ui.open({ kind: 'run', id: r.run_id })}>
            <span>
              <strong>{r.account_name}</strong>
              <small>{receiptDateMessage(r) || (r.reason ? resultLabel(r.reason, r.challenge, r.site_kind) : r.target_day)}</small>
              {completed(r.state) && <small>{r.site_kind === 'anyrouter' ? '当日奖励' : '签到奖励'} · {reward(r)}</small>}
            </span>
            <StateTag value={r.state} />
            <ChevronRight size={15} />
          </button>
        ))}
      </div>
      <footer className="modal-footer">
        <button className="primary" onClick={close}>
          完成
        </button>
      </footer>
    </Modal>
  )
}
