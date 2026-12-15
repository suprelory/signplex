import { cn } from '@/lib/utils'

export type StatTileTone = 'neutral' | 'info' | 'success' | 'warning'

export interface StatTile<K extends string> {
  key: K
  label: string
  count: number
  tone: StatTileTone
}

export function StatTiles<K extends string>({
  tiles,
  selected,
  onSelect,
  ariaLabel,
  className,
}: {
  tiles: readonly StatTile<K>[]
  selected: K
  onSelect: (key: K) => void
  ariaLabel: string
  className?: string
}) {
  return (
    <div className={cn('stat-tiles', className)} role="group" aria-label={ariaLabel}>
      {tiles.map((tile) => {
        const active = selected === tile.key
        const toned = tile.tone !== 'neutral' && tile.count > 0
        return (
          <button
            key={tile.key}
            type="button"
            className={cn('stat-tile', active && 'is-active')}
            aria-pressed={active}
            onClick={() => onSelect(tile.key)}
          >
            <span className="stat-tile-head">
              {tile.tone !== 'neutral' && <i className={cn('stat-dot', 'tone-' + tile.tone)} aria-hidden="true" />}
              <span className="stat-tile-label">{tile.label}</span>
            </span>
            <span className={cn('stat-tile-value numeric', toned && 'tone-' + tile.tone)}>
              {' '}
              {tile.count}
            </span>
          </button>
        )
      })}
    </div>
  )
}
