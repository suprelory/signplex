import { Card } from '@/components/ui/card'
import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import { createRoot } from 'react-dom/client'
import {
  CalendarDays,
  ChevronRight,
  CircleAlert,
  ClipboardList,
  Globe2,
  LayoutDashboard,
  LockKeyhole,
  LogOut,
  Monitor,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  PanelsTopLeft,
  Radio,
  RefreshCw,
  Settings,
  Sun,
  UsersRound,
} from 'lucide-react'
import { clock, message } from './api'
import { Brand, Empty, Problem } from './ui'
import './app.css'
import { Button } from '@/components/ui/button'
import { PasswordInput } from '@/components/password-input'
import { Toaster } from '@/components/ui/sonner'
import { useThemeMode, type ThemeMode } from '@/lib/theme'
import { WorkspaceDialogs } from '@/components/workspace-dialogs'
import { SidebarVersionAction, TopbarUpdateTrigger } from '@/components/system-update-trigger'
import { useSessionStore } from '@/stores/session'
import { useUIStore } from '@/stores/ui'
import { useUpdateStore } from '@/stores/update'
import { useWorkspaceStore } from '@/stores/workspace'
import { usePolling } from '@/hooks/use-polling'
import { useSessionActivity } from '@/hooks/use-session-activity'
import { lazyView } from '@/components/lazy-view'
import { PageSkeleton, Skeleton } from '@/components/loading'
import { routePath, useRoutePath } from '@/lib/route'

const Dashboard = lazyView(() => import('./dashboard').then(module => ({ default: module.Dashboard })))
const Sites = lazyView(() => import('./sites').then(module => ({ default: module.Sites })))
const SiteDetail = lazyView(() => import('./site-detail').then(module => ({ default: module.SiteDetail })))
const Accounts = lazyView(() => import('./accounts').then(module => ({ default: module.Accounts })))
const History = lazyView(() => import('./history').then(module => ({ default: module.History })))
const GlobalSettings = lazyView(() => import('./settings').then(module => ({ default: module.GlobalSettings })))

const nav = [
  { path: '/', label: '签到总览', icon: LayoutDashboard, preload: Dashboard.preload },
  { path: '/sites', label: '站点与账号', icon: Globe2, preload: Sites.preload },
  { path: '/accounts', label: '账号总览', icon: UsersRound, preload: Accounts.preload },
  { path: '/runs', label: '执行记录', icon: ClipboardList, preload: History.preload },
  { path: '/settings', label: '全局设置', icon: Settings, preload: GlobalSettings.preload },
]
function routePage(route: string) {
  if (route.startsWith('/sites/')) return SiteDetail
  if (route === '/schedule') return Accounts
  return nav.find(item => item.path === '/' + (route.split('/')[1] || ''))
}
routePage(routePath())?.preload()

function Login() {
  const login = useSessionStore(state => state.login)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  async function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault()
    if (busy) return
    const token = String(new FormData(e.currentTarget).get('token') ?? '')
    setError('')
    setBusy(true)
    try {
      await login(token)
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
            <PasswordInput name="token" required autoFocus autoComplete="current-password" />
          </label>
          {error && <Problem text={error} />}
          <Button type="submit" variant="default" disabled={busy}>
            {busy ? '登录中…' : '登录工作区'}
            <ChevronRight />
          </Button>
        </form>
      </div>
    </main>
  )
}

const themeCycle: Record<ThemeMode, ThemeMode> = { system: 'light', light: 'dark', dark: 'system' }
const themeLabels: Record<ThemeMode, string> = { system: '跟随系统', light: '浅色模式', dark: '深色模式' }
const themeOptions: { mode: ThemeMode; label: string; icon: typeof Monitor }[] = [
  { mode: 'system', label: '跟随系统', icon: Monitor },
  { mode: 'light', label: '浅色', icon: Sun },
  { mode: 'dark', label: '深色', icon: Moon },
]

function Workspace({ theme, setTheme }: { theme: ThemeMode; setTheme: (next: ThemeMode) => void }) {
  const protectedSession = useSessionStore(state => state.session?.protected)
  const logout = useSessionStore(state => state.logout)
  const loggingOut = useSessionStore(state => state.loggingOut)
  const [collapsed, setCollapsed] = useState(false)
  const path = useRoutePath()
  const route = path === '/schedule' ? '/accounts' : path
  useEffect(() => {
    if (path !== route) window.location.replace('#' + route)
  }, [path, route])
  const section = '/' + (route.split('/')[1] || '')
  const current = nav.find((n) => n.path === section)
  const data = useWorkspaceStore(state => state.data)
  const error = useWorkspaceStore(state => state.error)
  const loading = useWorkspaceStore(state => state.loading)
  const refresh = useWorkspaceStore(state => state.refresh)
  const cancelRefresh = useWorkspaceStore(state => state.cancelRefresh)
  const poll = useWorkspaceStore(state => state.poll)
  const pollUpdate = useUpdateStore(state => state.poll)
  const closeOverlays = useUIStore(state => state.closeOverlays)
  const manualRun = useUIStore(state => Array.from(state.busy.values()).some(operation => operation.kind === 'run'))
  usePolling(signal => poll(signal, manualRun), [poll, manualRun])
  usePolling(signal => pollUpdate(signal), [pollUpdate])
  useEffect(() => cancelRefresh, [cancelRefresh])
  useEffect(() => {
    closeOverlays()
    window.scrollTo(0, 0)
  }, [route, closeOverlays])
  const siteId = route.startsWith('/sites/') ? route.slice(7) : ''
  const site = siteId ? data?.sites.find((s) => s.site_id === siteId) : undefined
  const title = site?.name ?? current?.label ?? '页面不存在'
  const skeleton = (label?: string) => <PageSkeleton title={title} label={label}
    shape={route === '/' ? 'dashboard' : route.startsWith('/settings') ? 'form' : siteId ? 'detail' : 'table'} />
  useEffect(() => {
    document.title = title + ' · SignPlex'
  }, [title])
  const online = !!data && !error
  const links = nav.map(({ path, icon: Icon, label, preload }) => (
    <a
      key={path}
      href={'#' + path}
      onPointerEnter={preload}
      onFocus={preload}
      className={path === section ? 'active' : ''}
      aria-current={path === section ? 'page' : undefined}
      aria-label={collapsed ? label : undefined}
      title={collapsed ? label : undefined}
    >
      <Icon size={19} aria-hidden="true" />
      <span>{label}</span>
    </a>
  ))
  return (
    <div className={collapsed ? 'shell is-collapsed' : 'shell'}>
      <a className="skip-to-main" href="#main">跳转到主内容</a>
      <aside className="sidebar">
        <div className="sidebar-head">
          <a className="brand-link" href="#/" aria-label="SignPlex 首页" title={collapsed ? 'SignPlex 首页' : undefined}>
            <Brand />
          </a>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="sidebar-collapse"
            aria-label={collapsed ? '展开侧边栏' : '收起侧边栏'}
            title={collapsed ? '展开侧边栏' : '收起侧边栏'}
            aria-expanded={!collapsed}
            onClick={() => setCollapsed(v => !v)}
          >
            {collapsed ? <PanelLeftOpen size={17} /> : <PanelLeftClose size={17} />}
          </Button>
        </div>
        <div className="sidebar-rule" />
        <div className="nav-label">工作区</div>
        <nav aria-label="主导航" className="side-nav">
          {links}
        </nav>
        <div className="side-bottom">
          <div className="service-state" title={online ? '调度服务在线 · 每分钟检查到期计划' : error ? '服务连接中断' : '正在连接'}>
            <span className={'pulse ' + (online ? 'up' : '')}>
              <Radio size={19} />
            </span>
            <div>
              <strong>{online ? '调度服务在线' : error ? '服务连接中断' : '正在连接'}</strong>
              <small>{online ? '每分钟检查到期计划' : '等待服务响应'}</small>
            </div>
          </div>
          <SidebarVersionAction />
          <div className="sidebar-theme" role="radiogroup" aria-label="界面主题">
            {themeOptions.map(({ mode, label, icon: Icon }) => (
              <button
                key={mode}
                type="button"
                role="radio"
                aria-checked={theme === mode}
                aria-label={label}
                title={label}
                className={theme === mode ? 'is-active' : undefined}
                onClick={() => setTheme(mode)}
              >
                <Icon size={14} aria-hidden="true" />
                <span>{label}</span>
              </button>
            ))}
          </div>
          {protectedSession && (
            <Button data-session-logout variant="ghost" size="inline" aria-label={collapsed ? '退出登录' : undefined} title={collapsed ? '退出登录' : undefined} disabled={loggingOut} onClick={() => void logout()}>
              <LogOut />
              <span>退出登录</span>
            </Button>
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
            <TopbarUpdateTrigger />
            <Button
              variant="outline" size="icon-sm" className="tablet:hidden"
              aria-label={'主题：' + themeLabels[theme] + '，点击切换'}
              title={'界面主题：' + themeLabels[theme] + '（点击切换）'}
              onClick={() => setTheme(themeCycle[theme])}
            >
              {theme === 'light' ? <Sun size={16} /> : theme === 'dark' ? <Moon size={16} /> : <Monitor size={16} />}
            </Button>
            <Button
              variant="outline" size="icon-sm"
              aria-label="刷新数据"
              title={data ? '上次更新 ' + clock(data.as_of) : '刷新数据'}
              disabled={loading}
              onClick={() => void refresh()}
            >
              <RefreshCw size={16} className={loading ? 'spin' : ''} />
            </Button>
            {protectedSession && (
              <Button
                variant="ghost" size="icon-sm" className="tablet:hidden"
                aria-label="退出登录"
                data-session-logout
                disabled={loggingOut}
                onClick={() => void logout()}
              >
                <LogOut size={16} />
              </Button>
            )}
          </div>
        </header>
        <main className="content" id="main">
          {error && <Problem text={error} />}
          {!data ? (
            !error || loading ? skeleton('正在读取工作区…') : <Card asChild><div className="panel">
              <Empty icon={CircleAlert} title="无法读取工作区">
                  <Button variant="outline" onClick={() => void refresh()}>
                    重试
                  </Button>
              </Empty>
            </div></Card>
          ) : route === '/' ? (
            <Dashboard fallback={skeleton()} />
          ) : route === '/sites' ? (
            <Sites fallback={skeleton()} />
          ) : route === '/accounts' ? (
            <Accounts fallback={skeleton()} />
          ) : site ? (
            <SiteDetail key={site.site_id} site={site} fallback={skeleton()} />
          ) : route === '/runs' ? (
            <History fallback={skeleton()} />
          ) : /^\/settings(?:\/(?:network|cleanup|verification|notifications))?$/.test(route) ? (
            <GlobalSettings section={route.split('/')[2]} fallback={skeleton()} />
          ) : (
            <Card asChild><section className="panel">
              <Empty title={siteId ? '站点不存在' : '页面不存在'}>
                <a className="text-link" href="#/sites">
                  返回站点列表
                </a>
              </Empty>
            </section></Card>
          )}
        </main>
      </div>
      <nav className="mobile-nav" aria-label="移动导航">
        {links}
      </nav>
      <WorkspaceDialogs />
      <Toaster theme={theme} />
    </div>
  )
}

function App() {
  const [theme, setTheme] = useThemeMode()
  useSessionActivity()
  const session = useSessionStore(state => state.session)
  const error = useSessionStore(state => state.error)
  const load = useSessionStore(state => state.load)
  const expire = useSessionStore(state => state.expire)
  const cancelRequest = useSessionStore(state => state.cancelRequest)
  useEffect(() => {
    void load()
    window.addEventListener('signplex:login', expire)
    return () => {
      cancelRequest()
      window.removeEventListener('signplex:login', expire)
    }
  }, [load, expire, cancelRequest])
  if (!session)
    return (
      <main className="auth">
        <div className="auth-box">
          <Brand />
          {error ? (
            <>
              <Problem text={error} />
              <Button variant="outline" onClick={() => void load()}>
                重新连接
              </Button>
            </>
          ) : (
            <Skeleton label="正在连接工作区…" shape="detail" rows={2} />
          )}
        </div>
      </main>
    )
  // A different shared login needs its own initial poll, even when the
  // previous workspace was still mounted. Renewals keep the same deadline.
  return session.authenticated ? <Workspace key={session.absolute_expires_at ?? String(session.protected)} theme={theme} setTheme={setTheme} /> : <Login />
}
createRoot(document.getElementById('root')!).render(<App />)
