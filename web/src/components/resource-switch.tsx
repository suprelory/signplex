import { accountPath, api, sitePath } from '../api'
import type { Account, SiteView } from '../api'
import { useControls } from '../stores/ui'
import { Switch } from './ui/switch'

export function ResourceSwitch({ site, account, disabled, className }: {
  site: SiteView; account?: Account; disabled: boolean; className?: string
}) {
  const ui = useControls()
  const resource = account ?? site
  const label = (account ? '账号 ' : '站点 ') + resource.name
  function change(enabled: boolean) {
    const path = account ? accountPath(site, account) : sitePath(site)
    void ui.act(path, async () => {
      await api(path, 'PATCH', { enabled })
      ui.notify(resource.name + (enabled ? ' 已启用' : ' 已暂停'))
    })
  }
  return <Switch
    className={className}
    checked={resource.enabled}
    disabled={disabled}
    aria-label={'启用' + label}
    title={(resource.enabled ? '暂停' : '启用') + label}
    onCheckedChange={change}
  />
}
