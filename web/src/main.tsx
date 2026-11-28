import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import type { FormEvent } from 'react'
import { createRoot } from 'react-dom/client'
import {
  Activity,
  CalendarDays,
  Check,
  ChevronRight,
  CircleAlert,
  ClipboardList,
  Globe2,
  LayoutDashboard,
  LoaderCircle,
  LockKeyhole,
  LogOut,
  PanelsTopLeft,
  Radio,
  RefreshCw,
  Settings,
  UsersRound,
  X,
} from 'lucide-react'
import { api, clock, message } from './api'
import type { Overview, Session } from './api'
import { Brand, Empty, Problem, ProxiesContext } from './ui'
import type { Controls, DialogState } from './ui'
import { Dashboard } from './dashboard'
import { SiteDetail, Sites } from './sites'
import { Accounts } from './accounts'
import { AccountEditor, AccountPlanEditor, SiteEditor } from './editors'
import { BatchResult, History, RunDetail } from './history'
import { GlobalSettings } from './settings'
import { ProxyEditor } from './proxies'
import './styles.css'

const nav = [
  { path: '/', label: '签到总览', icon: LayoutDashboard },
  { path: '/sites', label: '站点与账号', icon: Globe2 },
  { path: '/accounts', label: '账号总览', icon: UsersRound },
  { path: '/runs', label: '执行记录', icon: ClipboardList },
  { path: '/settings', label: '全局设置', icon: Settings },
]
function subscribe(change: () => void) {
  window.addEventListener('hashchange', change)
  return () => window.removeEventListener('hashchange', change)
}
const getRoute = () => location.hash.slice(1) || '/'

function Login({ setSession }: { setSession: (s: Session) => void }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    const token = new FormData(e.currentTarget).get('token')
    setError('')
    setBusy(true)
    try {
      setSession(await api<Session>('/session', 'POST', { token }))
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <main className="auth">
      <div className="auth-box">
        <Brand />
        <div className="auth-icon">
          <LockKeyhole size={24} />
        </div>
        <h1>登录管理面板</h1>
        <p>输入此实例配置的管理令牌。</p>
        <form onSubmit={submit}>
          <label className="field">
            管理令牌
            <input type="password" name="token" required autoFocus autoComplete="current-password" />
          </label>
          {error && <Problem text={error} />}
          <button className="primary" disabled={busy}>
            {busy ? '登录中…' : '登录工作区'}
            <ChevronRight />
          </button>
        </form>
      </div>
    </main>
  )
}

function Workspace({ session, setSession }: { session: Session; setSession: (s: Session) => void }) {
  const path = useSyncExternalStore(subscribe, getRoute)
  const route = path === '/schedule' ? '/accounts' : path
  useEffect(() => {
    if (path !== route) window.location.replace('#' + route)
  }, [path, route])
  const section = '/' + (route.split('/')[1] || '')
  const current = nav.find((n) => n.path === section)
  const [data, setData] = useState<Overview | null>(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [revision, setRevision] = useState(0)
  const [manualRefresh, setManualRefresh] = useState(0)
  const [dialog, setDialog] = useState<DialogState | null>(null)
  const [busy, setBusy] = useState('')
  const [notice, setNotice] = useState<{ text: string; error: boolean } | null>(null)
  const request = useRef(0)
  const notify = (text: string, error = false) => setNotice({ text, error })
  const refresh = useCallback(async (manual = false) => {
    const seq = ++request.current
    setLoading(true)
    try {
      const next = await api<Overview>('/overview')
      if (seq === request.current) {
        setData(next)
        setError('')
        setRevision((n) => n + 1)
        if (manual) setManualRefresh((n) => n + 1)
      }
    } catch (err) {
      if (seq === request.current) setError(message(err))
    } finally {
      if (seq === request.current) setLoading(false)
    }
  }, [])
  useEffect(() => {
    void refresh()
    const recheck = () => {
      if (!document.hidden) void refresh()
    }
    const timer = window.setInterval(recheck, 60000)
    document.addEventListener('visibilitychange', recheck)
    return () => {
      request.current++
      clearInterval(timer)
      document.removeEventListener('visibilitychange', recheck)
    }
  }, [refresh])
  useEffect(() => {
    if (!notice) return
    const timer = window.setTimeout(() => setNotice(null), 7500)
    return () => clearTimeout(timer)
  }, [notice])
  useEffect(() => {
    setDialog(null)
    window.scrollTo(0, 0)
  }, [route])
  const siteId = route.startsWith('/sites/') ? route.slice(7) : ''
  const site = siteId ? data?.sites.find((s) => s.site_id === siteId) : undefined
  const title = site?.name ?? current?.label ?? '页面不存在'
  useEffect(() => {
    document.title = title + ' · SignPlex'
  }, [title])
  async function act(key: string, work: () => Promise<void>) {
    if (busy) return
    setBusy(key)
    try {
      await work()
      await refresh()
    } catch (err) {
      notify(message(err), true)
    } finally {
      setBusy('')
    }
  }
  const ui: Controls = { open: setDialog, busy, act, notify }
  async function logout() {
    try {
      await api('/session', 'DELETE')
      setSession({ authenticated: false, protected: true })
    } catch (err) {
      notify(message(err), true)
    }
  }
  function saved(text: string, newSite?: string) {
    setDialog(null)
    notify(text)
    void refresh().then(() => {
      if (newSite) location.hash = '/sites/' + newSite
    })
  }
  const online = !!data && !error
  const links = nav.map(({ path, icon: Icon, label }) => (
    <a
      key={path}
      href={'#' + path}
      className={path === section ? 'active' : ''}
      aria-current={path === section ? 'page' : undefined}
    >
      <Icon size={19} />
      <span>{label}</span>
    </a>
  ))
  const workspace = (
    <div className="shell">
      <aside className="sidebar">
        <a className="brand-link" href="#/" aria-label="SignPlex 首页">
          <Brand />
        </a>
        <div className="sidebar-rule" />
        <div className="nav-label">工作区</div>
        <nav aria-label="主导航" className="side-nav">
          {links}
        </nav>
        <div className="side-bottom">
          <div className="service-state">
            <span className={'pulse ' + (online ? 'up' : '')}>
              <Radio size={19} />
            </span>
            <div>
              <strong>{online ? '调度服务在线' : error ? '服务连接中断' : '正在连接'}</strong>
              <small>{online ? '每分钟检查到期计划' : '等待服务响应'}</small>
            </div>
          </div>
          {session.protected && (
            <button className="quiet" onClick={logout}>
              <LogOut />
              退出登录
            </button>
          )}
        </div>
      </aside>
      <div className="workspace">
        <header className="topbar">
          <a href="#/" aria-label="SignPlex 首页" className="mobile-brand">
            <Brand />
          </a>
          <div className="crumb">
            <PanelsTopLeft size={17} />
            <span>工作区</span>
            <ChevronRight size={13} />
            {site ? (
              <>
                <a href="#/sites">站点与账号</a>
                <ChevronRight size={13} />
              </>
            ) : null}
            <strong>{title}</strong>
          </div>
          <div className="tools">
            <span className="date">
              <CalendarDays size={15} />
              {new Date((data?.as_of ?? Date.now() / 1000) * 1000).toLocaleDateString('zh-CN', {
                year: 'numeric',
                month: 'long',
                day: 'numeric',
                weekday: 'short',
              })}
            </span>
            <button
              className="icon-button refresh"
              aria-label="刷新数据"
              title={data ? '上次更新 ' + clock(data.as_of) : '刷新数据'}
              disabled={loading}
              onClick={() => void refresh(true)}
            >
              <RefreshCw size={16} className={loading ? 'spin' : ''} />
            </button>
            {session.protected && (
              <button
                className="mobile-logout icon-button"
                aria-label="退出登录"
                onClick={logout}
              >
                <LogOut size={16} />
              </button>
            )}
          </div>
        </header>
        <main className="content" id="main">
          {error && <Problem text={error} />}
          {!data ? (
            <div className="panel">
              <Empty
                icon={loading ? LoaderCircle : CircleAlert}
                title={loading ? '正在读取工作区…' : '无法读取工作区'}
              >
                {!loading && (
                  <button className="secondary" onClick={() => void refresh()}>
                    重试
                  </button>
                )}
              </Empty>
            </div>
          ) : route === '/' ? (
            <Dashboard {...{ data, ui }} />
          ) : route === '/sites' ? (
            <Sites sites={data.sites} ui={ui} />
          ) : route === '/accounts' ? (
            <Accounts sites={data.sites} {...{ manualRefresh, ui }} />
          ) : site ? (
            <SiteDetail {...{ site, ui }} />
          ) : route === '/runs' ? (
            <History sites={data.sites} {...{ revision, ui }} />
          ) : route === '/settings' ? (
            <GlobalSettings revision={revision} sites={data.sites} asOf={data.as_of} refresh={refresh} ui={ui} />
          ) : (
            <section className="panel">
              <Empty title={siteId ? '站点不存在' : '页面不存在'}>
                <a className="text-link" href="#/sites">
                  返回站点列表
                </a>
              </Empty>
            </section>
          )}
        </main>
      </div>
      <nav className="mobile-nav" aria-label="移动导航">
        {links}
      </nav>
      {dialog?.kind === 'site' && (
        <SiteEditor site={dialog.site} close={() => setDialog(null)} saved={saved} />
      )}
      {dialog?.kind === 'proxy' && (
        <ProxyEditor proxy={dialog.proxy} close={() => setDialog(null)} saved={saved} />
      )}
      {dialog?.kind === 'plan' && (
        <AccountPlanEditor
          site={dialog.site}
          account={dialog.account}
          close={() => setDialog(null)}
          saved={saved}
        />
      )}
      {(dialog?.kind === 'account' || dialog?.kind === 'token') && (
        <AccountEditor
          site={dialog.site}
          account={dialog.account}
          rotate={dialog.kind === 'token'}
          close={() => setDialog(null)}
          saved={saved}
        />
      )}
      {dialog?.kind === 'run' && (
        <RunDetail
          key={dialog.id}
          id={dialog.id}
          close={() => setDialog(null)}
          changed={() => void refresh()}
        />
      )}
      {dialog?.kind === 'batch' && (
        <BatchResult batch={dialog.batch} ui={ui} close={() => setDialog(null)} />
      )}
      {notice && (
        <div
          className={'toast ' + (notice.error ? 'error' : '')}
          role={notice.error ? 'alert' : 'status'}
        >
          {notice.error ? <CircleAlert size={17} /> : <Check size={17} />}
          <span>{notice.text}</span>
          <button className="icon-button" aria-label="关闭提示" onClick={() => setNotice(null)}>
            <X size={15} />
          </button>
        </div>
      )}
    </div>
  )
  return <ProxiesContext.Provider value={data?.proxies ?? []}>{workspace}</ProxiesContext.Provider>
}

function App() {
  const [session, setSession] = useState<Session | null>(null)
  const [error, setError] = useState('')
  const load = () => {
    setError('')
    void api<Session>('/session')
      .then(setSession)
      .catch((err) => setError(message(err)))
  }
  useEffect(() => {
    load()
    const login = () => setSession({ authenticated: false, protected: true })
    window.addEventListener('signplex:login', login)
    return () => window.removeEventListener('signplex:login', login)
  }, [])
  if (!session)
    return (
      <main className="auth">
        <div className="auth-box">
          <Brand />
          {error ? (
            <>
              <Problem text={error} />
              <button className="secondary" onClick={load}>
                重新连接
              </button>
            </>
          ) : (
            <p role="status">
              <Activity size={18} /> 正在连接工作区…
            </p>
          )}
        </div>
      </main>
    )
  return session.authenticated ? (
    <Workspace {...{ session, setSession }} />
  ) : (
    <Login setSession={setSession} />
  )
}
createRoot(document.getElementById('root')!).render(<App />)
