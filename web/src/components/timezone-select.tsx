import { useEffect, useMemo, useRef, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { allTimeZones, formatUtcOffset } from '@/lib/timezone'

export function TimeZoneSelect({
  id,
  name,
  value,
  onChange,
  required,
}: {
  id: string
  name: string
  value: string
  onChange: (zone: string) => void
  required?: boolean
}) {
  const wrapRef = useRef<HTMLDivElement>(null)
  const [open, setOpen] = useState(false)
  const [filtering, setFiltering] = useState(false)
  const zones = useMemo(allTimeZones, [])

  const matches = useMemo(() => {
    const q = filtering ? value.trim().toLowerCase().replace(/\s+/g, '_') : ''
    const list = q
      ? zones.filter((z) => z.toLowerCase().includes(q) || z.replace(/_/g, ' ').toLowerCase().includes(value.trim().toLowerCase()))
      : zones
    return list.slice(0, 60)
  }, [filtering, value, zones])

  useEffect(() => {
    if (!open) return
    function onPointerDown(event: PointerEvent) {
      if (wrapRef.current && !wrapRef.current.contains(event.target as Node)) {
        setOpen(false)
        setFiltering(false)
      }
    }
    document.addEventListener('pointerdown', onPointerDown)
    return () => document.removeEventListener('pointerdown', onPointerDown)
  }, [open])

  return (
    <div className="tz-picker" ref={wrapRef}>
      <div className="tz-input-wrap">
        <Input
          id={id}
          name={name}
          required={required}
          value={value}
          role="combobox"
          aria-expanded={open}
          aria-autocomplete="list"
          autoComplete="off"
          spellCheck={false}
          onFocus={() => setOpen(true)}
          onChange={(e) => {
            onChange(e.target.value)
            setFiltering(true)
            setOpen(true)
          }}
          onKeyDown={(e) => {
            if (e.key === 'Escape' && open) {
              e.stopPropagation()
              setOpen(false)
              setFiltering(false)
            }
          }}
        />
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          className="tz-toggle"
          aria-label="展开时区列表"
          onClick={() => {
            setOpen((v) => !v)
            setFiltering(false)
          }}
        >
          <ChevronDown size={15} />
        </Button>
      </div>
      {open && (
        <div className="tz-menu" role="listbox" aria-label="可用时区">
          {matches.length > 0 ? (
            matches.map((zone) => {
              const offset = formatUtcOffset(zone)
              const selected = zone === value
              return (
                <button
                  key={zone}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  className={selected ? 'tz-option is-selected' : 'tz-option'}
                  onClick={() => {
                    onChange(zone)
                    setOpen(false)
                    setFiltering(false)
                  }}
                >
                  <span>{zone}</span>
                  {offset && <small className="numeric">{offset}</small>}
                </button>
              )
            })
          ) : (
            <div className="tz-empty">没有匹配的 IANA 时区</div>
          )}
        </div>
      )}
    </div>
  )
}
