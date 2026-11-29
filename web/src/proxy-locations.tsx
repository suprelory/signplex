import { useCallback, useEffect, useEffectEvent, useRef, useState } from 'react'
import { api, clock, label, message } from './api'
import type { ProxyConfig, ProxyLocation } from './api'
import { usePageActive } from '@/hooks/use-page-active'

interface Reading {
  revision: number
  pending: boolean
  location?: ProxyLocation
  error?: { proxy: ProxyConfig; message: string }
  proxy?: ProxyConfig
}

function latest(proxy: ProxyConfig, reading?: Reading) {
  const local = reading?.revision === proxy.revision ? reading.location : undefined
  if (local && (!proxy.location || local.attempted_at > proxy.location.attempted_at || proxy === reading?.proxy)) return local
  return proxy.location
}

export function useProxyLocations(proxies: ProxyConfig[], asOf: number, enabled = true) {
  const pageActive = usePageActive()
  const available = pageActive && enabled
  const [readings, setReadings] = useState<Record<string, Reading>>({})
  const requests = useRef(new Map<string, { revision: number; controller: AbortController }>())
  const load = useCallback(async (proxy: ProxyConfig, force: boolean) => {
    const { proxy_id: id, revision } = proxy
    const active = requests.current.get(id)
    if (active?.revision === revision) return
    active?.controller.abort()
    const controller = new AbortController()
    requests.current.set(id, { revision, controller })
    function update(changes: Partial<Reading>) {
      setReadings(previous => ({
        ...previous,
        [id]: { ...(previous[id]?.revision === revision ? previous[id] : {}), revision, pending: false, ...changes },
      }))
    }
    update({ pending: true, error: undefined })
    try {
      const location = await api<ProxyLocation>('/proxies/' + encodeURIComponent(id) + '/location/refresh',
        'POST', { revision, force }, controller.signal)
      if (!controller.signal.aborted) update({ location, proxy })
    } catch (err) {
      if (!controller.signal.aborted) update({ error: { proxy, message: message(err) } })
    } finally {
      if (requests.current.get(id)?.controller === controller) requests.current.delete(id)
    }
  }, [])

  const due = useEffectEvent(() => proxies.filter(proxy =>
    requests.current.get(proxy.proxy_id)?.revision !== proxy.revision &&
    (latest(proxy, readings[proxy.proxy_id])?.refresh_at ?? 0) <= asOf))
  useEffect(() => {
    if (!available) {
      for (const { controller } of requests.current.values()) controller.abort()
      requests.current.clear()
      setReadings(previous => Object.fromEntries(Object.entries(previous).map(([id, reading]) => [id, { ...reading, pending: false }])))
      return
    }
    let closed = false
    const queue = due().values()
    async function next() {
      for (const proxy of queue) {
        if (closed) return
        await load(proxy, false)
      }
    }
    void next()
    void next()
    return () => { closed = true }
  }, [proxies, asOf, load, available])
  useEffect(() => {
    const active = requests.current
    return () => {
      for (const { controller } of active.values()) controller.abort()
      active.clear()
    }
  }, [])
  return { readings, load }
}

const countries = new Intl.DisplayNames(['zh-CN'], { type: 'region' })

export function LocationValue({ proxy, reading, compact = false }: { proxy: ProxyConfig; reading?: Reading; compact?: boolean }) {
  const location = latest(proxy, reading)
  const current = reading?.revision === proxy.revision ? reading : undefined
  const requestError = current?.error
  const error = (requestError?.proxy === proxy && requestError.message) || (location?.error_code && label(location.error_code))
  const country = location?.country_code && countries.of(location.country_code)
  const place = [...new Set([country, location?.region, location?.city].filter(Boolean))].join(' · ')
  return (
    <>
      <span>{location?.exit_ip ? place || '地区未知' : current?.pending ? '正在定位…' : error ? '暂未取得位置' : '待定位'}</span>
      {location?.exit_ip && <small className="font-mono">{location.exit_ip}</small>}
      {location?.observed_at && (compact ? <details className="proxy-location-details"><summary>定位详情</summary><small>{error ? '上次定位' : '定位时间'} · {clock(location.observed_at, undefined, 'full')}</small></details> : <small>{error ? '上次定位' : '定位时间'} · {clock(location.observed_at, undefined, 'full')}</small>)}
      {error && <small className="proxy-error">{error}</small>}
    </>
  )
}
