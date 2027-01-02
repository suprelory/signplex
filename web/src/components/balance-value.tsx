import { clock, formatUSD, formatUSDExact, label } from '@/api'
import type { AccountBalance, SiteView } from '@/api'
import { ValueDetails, type DetailItem } from '@/components/time-value'

export function BalanceValue({ site, reading }: { site: Pick<SiteView, 'kind' | 'custom_http' | 'timezone'>; reading?: AccountBalance }) {
  if (site.kind === 'custom-http' && !site.custom_http?.balance) return <span className="muted">未配置余额</span>
  if (!reading) return <span className="muted" title="签到成功后更新">暂无余额</span>
  const { balance_usd, reason, rate_source: source } = reading
  const error = site.kind === 'new-api' && reason === 'scope_denied' ? '缺少 profile:read 权限' : label(reason)
  if (balance_usd != null) {
    const rateLabel = source === 'custom'
      ? '按自定义余额规则'
      : source === 'site'
        ? '站点公布比例'
        : source
          ? '默认比例 · 500,000 quota/USD'
          : ''
    const items: DetailItem[] = []
    const exactAmount = formatUSDExact(balance_usd)
    items.push({ label: '原始余额', value: exactAmount })
    if (reading.balance_at != null) {
      items.push({ label: reading.stale ? '上次余额' : '读取时间', value: clock(reading.balance_at, site.timezone, 'full') })
      items.push({ label: '站点时区', value: site.timezone })
    }
    if (rateLabel) items.push({ label: '换算口径', value: rateLabel })
    if (reading.quota != null) items.push({ label: '原始额度', value: reading.quota })
    const note = reading.stale && reason ? error : undefined
    const detail = [
      '原始余额 · ' + exactAmount,
      reading.balance_at != null && (reading.stale ? '上次余额' : '读取于') + ' · ' + clock(reading.balance_at, site.timezone, 'full') + ' · ' + site.timezone,
      note,
      rateLabel,
    ].filter(Boolean).join('\n')
    const amount = <span className="numeric">{formatUSD(balance_usd)}</span>
    return items.length
      ? <ValueDetails detail={detail} label={'余额明细，' + formatUSD(balance_usd)} title={'余额 ' + formatUSD(balance_usd)} items={items} note={note}>{amount}</ValueDetails>
      : amount
  }
  return <span className="muted">{reason ? error : '暂不可用'}</span>
}
