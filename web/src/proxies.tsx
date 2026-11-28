import { useContext } from 'react'
import type { FormEvent } from 'react'
import { Network, Pencil, Plus, Trash2 } from 'lucide-react'
import { api } from './api'
import type { ProxyConfig } from './api'
import { FormEnd, useSave } from './editors'
import { Empty, Modal, PanelHead, ProxiesContext } from './ui'
import type { Controls } from './ui'

export function ProxiesPanel({ ui }: { ui: Controls }) {
  const proxies = useContext(ProxiesContext)
  function remove(proxy: ProxyConfig) {
    if (!window.confirm('删除代理「' + proxy.name + '」？')) return
    ui.act('delete-proxy-' + proxy.proxy_id, async () => {
      await api('/proxies/' + proxy.proxy_id, 'DELETE')
      ui.notify('代理已删除')
    })
  }
  return (
    <section className="panel proxy-panel">
      <PanelHead title="代理配置" icon={Network}>
        <button className="secondary compact" onClick={() => ui.open({ kind: 'proxy' })}>
          <Plus /> 添加代理
        </button>
      </PanelHead>
      {proxies.length ? proxies.map(proxy => (
        <div className="proxy-row" key={proxy.proxy_id}>
          <div>
            <strong>{proxy.name}</strong>
            <small><span className="mono">{proxy.address}</span> · {proxy.authenticated ? '已配置认证' : '未配置认证'}</small>
          </div>
          <div className="head-actions">
            <button className="quiet" onClick={() => ui.open({ kind: 'proxy', proxy })}><Pencil /> 编辑</button>
            <button className="quiet" disabled={!!ui.busy} onClick={() => remove(proxy)}><Trash2 /> 删除</button>
          </div>
        </div>
      )) : <Empty icon={Network} title="还没有代理配置" detail="添加代理后，可在站点和账号设置中选择。" />}
    </section>
  )
}

export function ProxyEditor({ proxy, close, saved }: {
  proxy?: ProxyConfig
  close: () => void
  saved: (text: string) => void
}) {
  const form = useSave(close)
  function submit(event: FormEvent<HTMLFormElement>) {
    const fields = new FormData(event.currentTarget)
    void form.submit(event, async () => {
      const url = String(fields.get('url') ?? '').trim()
      await api(proxy ? '/proxies/' + proxy.proxy_id : '/proxies', proxy ? 'PUT' : 'POST', {
        name: fields.get('name'), url: url || undefined, revision: proxy?.revision,
      })
      saved(proxy ? '代理已保存' : '代理已创建')
    })
  }
  return (
    <Modal title={proxy ? '编辑代理' : '添加代理'} close={form.close}>
      <form onSubmit={submit}>
        <div className="form-body">
          <label className="field">代理名称
            <input required autoFocus name="name" maxLength={120} defaultValue={proxy?.name} />
          </label>
          <label className="field">代理地址
            <input className="mono" name="url" type="url" required={!proxy} autoComplete="off"
              autoCapitalize="none" spellCheck={false} placeholder={proxy?.address ?? 'socks5h://user:password@proxy.example.com:1080'} />
            <small>支持 HTTP、HTTPS、SOCKS5 和 SOCKS5H。{proxy ? '留空沿用已保存的地址和认证信息，替换时请填写完整地址。' : '需要认证时，请在地址中填写用户名和密码。'}</small>
          </label>
        </div>
        <FormEnd {...form} action={proxy ? '保存代理' : '创建代理'} />
      </form>
    </Modal>
  )
}
