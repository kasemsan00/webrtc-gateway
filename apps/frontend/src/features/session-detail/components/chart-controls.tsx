import { RiFullscreenLine } from '@remixicon/react'
import { rttLevel } from './ice-rtt'
import type { ReactNode } from 'react'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { cn } from '@/lib/utils'

export type BitrateUnit = 'kbps' | 'mbps'

export function convertBitrate(
  kbps: number | null | undefined,
  unit: BitrateUnit,
): number | null {
  if (kbps == null || !Number.isFinite(kbps)) return null
  if (unit === 'mbps') return Number((kbps / 1000).toFixed(3))
  return kbps
}

export function formatBitrateValue(value: number, unit: BitrateUnit): string {
  if (unit === 'mbps') return `${value.toFixed(3)} Mbps`
  return `${value.toFixed(1)} kbps`
}

export function bitrateUnitLabel(unit: BitrateUnit): string {
  return unit === 'mbps' ? 'Mbps' : 'kbps'
}

export function BitrateUnitToggle({
  unit,
  onChange,
  className,
}: {
  unit: BitrateUnit
  onChange: (unit: BitrateUnit) => void
  className?: string
}) {
  return (
    <div
      role="group"
      aria-label="Bitrate unit"
      className={cn(
        'inline-flex items-center rounded-md border border-border bg-background p-0.5 text-xs',
        className,
      )}
    >
      {(
        [
          ['kbps', 'kbps'],
          ['mbps', 'Mbps'],
        ] as const
      ).map(([value, label]) => (
        <button
          key={value}
          type="button"
          aria-pressed={unit === value}
          onClick={() => onChange(value)}
          className={cn(
            'rounded-sm px-2 py-0.5 font-medium transition-colors',
            unit === value
              ? 'bg-secondary text-secondary-foreground'
              : 'text-muted-foreground hover:text-foreground',
          )}
        >
          {label}
        </button>
      ))}
    </div>
  )
}

export function ExpandChartButton({
  onClick,
  label = 'Expand chart to fullscreen',
  className,
}: {
  onClick: () => void
  label?: string
  className?: string
}) {
  return (
    <Button
      type="button"
      variant="outline"
      size="sm"
      className={cn('h-7 gap-1 px-2 text-xs', className)}
      onClick={onClick}
      aria-label={label}
      title={label}
    >
      <RiFullscreenLine className="size-3.5" />
      <span className="hidden sm:inline">Expand</span>
    </Button>
  )
}

export interface ChartTooltipEntry {
  name?: string | number
  value?: number | string | null
  color?: string
  stroke?: string
  dataKey?: string | number
}

export function ChartTooltipContent({
  active,
  payload,
  label,
  labelFormatter,
  valueFormatter,
}: {
  active?: boolean
  payload?: ReadonlyArray<ChartTooltipEntry>
  label?: string | number
  labelFormatter?: (label: string | number | undefined) => string
  valueFormatter?: (value: number, entry: ChartTooltipEntry) => string
}) {
  if (!active || !payload || payload.length === 0) return null
  const formattedLabel = labelFormatter
    ? labelFormatter(label)
    : label != null
      ? String(label)
      : ''

  return (
    <div className="rounded-md border border-border bg-popover px-3 py-2 text-xs text-popover-foreground shadow-md">
      {formattedLabel ? (
        <p className="mb-1 font-medium text-popover-foreground tabular-nums">
          {formattedLabel}
        </p>
      ) : null}
      <div className="space-y-0.5">
        {payload.map((entry, index) => {
          const numericValue =
            typeof entry.value === 'number' && Number.isFinite(entry.value)
              ? entry.value
              : null
          const quality =
            entry.dataKey === 'rtt' ? rttLevel(numericValue) : null
          const color = quality?.color ?? entry.color ?? entry.stroke
          const displayValue =
            numericValue !== null
              ? valueFormatter
                ? valueFormatter(numericValue, entry)
                : String(numericValue)
              : '—'
          return (
            <p
              key={`${String(entry.dataKey ?? entry.name ?? index)}-${index}`}
              className="flex items-center justify-between gap-3 tabular-nums"
            >
              <span className="flex items-center gap-1.5 text-popover-foreground">
                <span
                  aria-hidden="true"
                  className="size-2 shrink-0 rounded-full"
                  style={{ backgroundColor: color ?? 'currentColor' }}
                />
                <span>{String(entry.name ?? entry.dataKey ?? '')}</span>
                {quality && <span lang="th">{quality.label}</span>}
              </span>
              <span
                className="font-medium"
                style={color ? { color } : undefined}
              >
                {displayValue}
              </span>
            </p>
          )
        })}
      </div>
    </div>
  )
}

export function FullscreenChartDialog({
  open,
  onOpenChange,
  title,
  description,
  controls,
  children,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
  title: ReactNode
  description?: ReactNode
  controls?: ReactNode
  children: ReactNode
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="flex h-[90vh] w-[95vw] max-w-[95vw] flex-col gap-4 p-4 sm:max-w-[95vw] sm:p-6">
        <DialogHeader className="flex-row flex-wrap items-center justify-between gap-2 pr-8">
          <div className="space-y-1">
            <DialogTitle className="text-sm font-semibold">{title}</DialogTitle>
            {description ? (
              <DialogDescription className="text-xs">
                {description}
              </DialogDescription>
            ) : null}
          </div>
          {controls ? (
            <div className="flex flex-wrap items-center gap-2">{controls}</div>
          ) : null}
        </DialogHeader>
        <div className="min-h-0 flex-1">{children}</div>
      </DialogContent>
    </Dialog>
  )
}
