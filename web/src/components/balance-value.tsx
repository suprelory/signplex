import { clock, formatUSD, label } from '@/api'
import type { AccountBalance, SiteView } from '@/api'
import { ValueDetails } from '@/components/time-value'

export function BalanceValue({ site, reading }: { site: Pick<SiteView, 'kind' | 'custom_http' | 'timezone'>; reading?: AccountBalance }) {
  if (site.kind === 'custom-http' && !site.custom_http?.balance) return <span className="muted">未配置余额查询</span>
  if (!reading) return <span className="muted">待签到成功后更新</span>
  const { balance_usd, reason, rate_source: source } = reading
  const error = site.kind === 'new-api' && reason === 'scope_denied' ? '缺少 profile:read 权限' : label(reason)
  if (balance_usd != null) {
    const detail = [
      reading.balance_at != null && (reading.stale ? '上次余额' : '读取于') + ' · ' + clock(reading.balance_at, site.timezone, 'full') + ' · ' + site.timezone,
      reading.stale && reason && error,
      source && (source === 'custom' ? '按自定义余额规则' : source === 'site' ? '站点公布比例' : '默认比例 · 500,000 quota/USD'),
    ].filter(Boolean).join('\n')
    const amount = <span className="numeric">{formatUSD(balance_usd)}</span>
    return detail ? <ValueDetails detail={detail} label={'余额明细，' + formatUSD(balance_usd)}>{amount}</ValueDetails> : amount
  }
  return <span className="muted">{reason ? error : '暂不可用'}</span>
}
