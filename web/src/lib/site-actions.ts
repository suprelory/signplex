import { accountPath, api, sitePath } from '../api'
import type { Account, Batch, SiteView } from '../api'
import type { Controls } from '../stores/ui'

export function execute(ui: Controls, site: SiteView, account?: Account) {
  const base = account ? accountPath(site, account) : sitePath(site)
  void ui.act(base + '/runs', async () => {
    const batch = await api<Batch>(base + '/runs', 'POST')
    ui.open({ kind: 'batch', batch })
  })
}

export function remove(ui: Controls, site: SiteView, account?: Account) {
  const prompt = account
    ? `删除「${site.name}」下的账号「${account.name}」？\n\n将永久删除该账号的凭据、签到记录和关联通知记录，此操作无法撤销。`
    : `删除站点「${site.name}」？\n\n将永久删除该站点及其全部 ${site.accounts.length} 个账号、凭据、签到记录和关联通知记录，此操作无法撤销。`
  const path = account ? accountPath(site, account) : sitePath(site)
  ui.confirm({ title: account ? '删除账号' : '删除站点', description: prompt, actionLabel: account ? '确认删除账号' : '确认删除站点', work: async () => {
    await api(path, 'DELETE')
    ui.notify((account ? '账号「' + account.name : '站点「' + site.name) + '」已删除')
    if (!account) ui.navigate('/sites')
  } })
}
