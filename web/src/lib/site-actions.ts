import { accountPath, api, effectiveProxyID, eligible, sitePath } from '../api'
import type { Account, Batch, SiteView } from '../api'
import type { Controls } from '../stores/ui'
import { currentRoute } from './route'

export function runOperation(site: SiteView, account?: Account) {
  const uses = new Set<string>()
  for (const target of account ? [account] : eligible(site)) {
    const proxy = effectiveProxyID(site, target)
    if (proxy) uses.add('/proxies/' + proxy)
  }
  if ((site.kind !== 'sub2api' && site.kind !== 'custom-http') || site.sub2api?.turnstile || site.custom_http?.turnstile) {
    uses.add('/verification-platforms')
  }
  return { kind: 'run' as const, uses: [...uses] }
}

// The server returns as soon as the batch is registered. The lock stays held
// until the batch finishes, so related actions wait as before.
export function execute(ui: Controls, site: SiteView, account?: Account) {
  const base = account ? accountPath(site, account) : sitePath(site)
  const route = currentRoute()
  void ui.act(base, async () => {
    const batch = await api<Batch>(base + '/runs', 'POST')
    await ui.follow(batch, { title: account?.name ?? site.name, show: currentRoute() === route })
  }, runOperation(site, account))
}

export function remove(ui: Controls, site: SiteView, account?: Account) {
  const prompt = account
    ? `删除「${site.name}」下的账号「${account.name}」？\n\n将永久删除该账号的凭据、签到记录和关联通知记录，此操作无法撤销。`
    : `删除站点「${site.name}」？\n\n将永久删除该站点及其全部 ${site.accounts.length} 个账号、凭据、签到记录和关联通知记录，此操作无法撤销。`
  const path = account ? accountPath(site, account) : sitePath(site)
  ui.confirm({ resource: path, title: account ? '删除账号' : '删除站点', description: prompt, actionLabel: account ? '确认删除账号' : '确认删除站点', work: async () => {
    await api(path, 'DELETE')
    ui.notify((account ? '账号「' + account.name : '站点「' + site.name) + '」已删除')
    if (!account) ui.navigate('/sites')
  } })
}
