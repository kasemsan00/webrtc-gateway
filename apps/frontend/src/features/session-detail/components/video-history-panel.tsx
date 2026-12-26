import { useMemo, useState } from 'react'
import {
  CartesianGrid,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { videoHistory } from '../video-history'
import type { SessionStats } from '../types'
import { VideoPaths, videoPaths } from '@/components/VideoPaths'
import {
  BitrateUnitToggle,
  ChartTooltipContent,
  ExpandChartButton,
  FullscreenChartDialog,
  bitrateUnitLabel,
  convertBitrate,
  formatBitrateValue,
  type BitrateUnit,
} from './chart-controls'

type MetricKey = 'fps' | 'bitrate' | 'loss' | 'gaps'

const metricDefs: ReadonlyArray<{
  key: MetricKey
  title: (unit: BitrateUnit) => string
  format: (value: number, unit: BitrateUnit) => string
}> = [
  {
    key: 'fps',
    title: () => 'Frame rate (FPS)',
    format: (v) => `${v.toFixed(1)} FPS`,
  },
  {
    key: 'bitrate',
    title: (unit) => `RTP bitrate (${bitrateUnitLabel(unit)})`,
    format: (v, unit) => formatBitrateValue(v, unit),
  },
  {
    key: 'loss',
    title: () => 'Estimated packet loss (%)',
    format: (v) => `${v.toFixed(2)}%`,
  },
  {
    key: 'gaps',
    title: () => 'Frame gaps >250 ms (count)',
    format: (v) => String(v),
  },
]

function clock(value: number) {
  return new Date(value).toLocaleTimeString()
}

export function VideoHistoryPanel({
  samples,
}: {
  samples: Array<SessionStats>
}) {
  const [unit, setUnit] = useState<BitrateUnit>('kbps')
  const [expandedMetric, setExpandedMetric] = useState<MetricKey | null>(null)
  const rawPoints = useMemo(() => videoHistory(samples), [samples])
  const points = useMemo(
    () =>
      rawPoints.map((pt) => ({
        time: pt.time,
        rx: pt.rx
          ? {
              ...pt.rx,
              bitrate: convertBitrate(pt.rx.bitrate, unit),
            }
          : undefined,
        tx: pt.tx
          ? {
              ...pt.tx,
              bitrate: convertBitrate(pt.tx.bitrate, unit),
            }
          : undefined,
      })),
    [rawPoints, unit],
  )
  const paths = samples
    .map((s) => ({
      time: Date.parse(s.timestamp),
      quality: s.data?.videoQuality,
    }))
    .filter((s) => Number.isFinite(s.time) && videoPaths(s.quality).length > 0)
    .sort((a, b) => b.time - a.time)
  if (!points.length && !paths.length) return null

  const activeMetric = expandedMetric
    ? (metricDefs.find((m) => m.key === expandedMetric) ?? null)
    : null

  const renderMetricChart = (
    metric: (typeof metricDefs)[number],
    height: number | `${number}%`,
  ) => (
    <ResponsiveContainer width="100%" height={height}>
      <LineChart data={points}>
        <CartesianGrid vertical={false} stroke="var(--border)" />
        <XAxis
          dataKey="time"
          type="number"
          domain={['dataMin', 'dataMax']}
          tickFormatter={clock}
          minTickGap={24}
          tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
          stroke="var(--border)"
        />
        <YAxis
          width={metric.key === 'bitrate' && unit === 'mbps' ? 54 : 44}
          tick={{ fontSize: 11, fill: 'var(--muted-foreground)' }}
          stroke="var(--border)"
          allowDecimals={metric.key !== 'gaps'}
        />
        <Tooltip
          cursor={{
            stroke: 'var(--muted-foreground)',
            strokeDasharray: '3 3',
            strokeOpacity: 0.5,
          }}
          content={
            <ChartTooltipContent
              labelFormatter={(t) => clock(Number(t))}
              valueFormatter={(v) => metric.format(v, unit)}
            />
          }
        />
        <Line
          dataKey={'rx.' + metric.key}
          name="SIP → WebRTC"
          stroke="#0284c7"
          strokeWidth={2}
          dot={{ r: 2 }}
          isAnimationActive={false}
        />
        <Line
          dataKey={'tx.' + metric.key}
          name="WebRTC → SIP"
          stroke="#d97706"
          strokeWidth={2}
          dot={{ r: 2 }}
          isAnimationActive={false}
        />
      </LineChart>
    </ResponsiveContainer>
  )

  return (
    <section
      className="my-4 space-y-3 rounded-lg border p-4"
      aria-label="Video history"
    >
      <div className="flex flex-wrap items-center gap-4 text-sm">
        <h3 className="font-semibold">Video history</h3>
        <span className="text-sky-600 dark:text-sky-400">● SIP → WebRTC</span>
        <span className="text-amber-700 dark:text-amber-400">
          ● WebRTC → SIP
        </span>
      </div>
      {paths.length > 0 && (
        <details>
          <summary className="cursor-pointer text-sm">
            Gateway read and write counters ({paths.length} samples)
          </summary>
          <VideoPaths samples={paths} />
        </details>
      )}
      {points.length > 0 && (
        <div className="grid gap-4 md:grid-cols-2">
          {metricDefs.map((metric) => (
            <div key={metric.key} className="min-w-0">
              <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
                <h4 className="text-xs font-medium">{metric.title(unit)}</h4>
                <div className="flex items-center gap-1.5">
                  {metric.key === 'bitrate' ? (
                    <BitrateUnitToggle unit={unit} onChange={setUnit} />
                  ) : null}
                  <ExpandChartButton
                    onClick={() => setExpandedMetric(metric.key)}
                    label={`Expand ${metric.title(unit)} chart to fullscreen`}
                  />
                </div>
              </div>
              {renderMetricChart(metric, 156)}
            </div>
          ))}
        </div>
      )}
      <FullscreenChartDialog
        open={activeMetric !== null}
        onOpenChange={(open) => {
          if (!open) setExpandedMetric(null)
        }}
        title={activeMetric ? activeMetric.title(unit) : ''}
        description={
          <span>
            <span className="text-sky-600 dark:text-sky-400">
              ● SIP → WebRTC
            </span>{' '}
            ·{' '}
            <span className="text-amber-700 dark:text-amber-400">
              ● WebRTC → SIP
            </span>
          </span>
        }
        controls={
          activeMetric?.key === 'bitrate' ? (
            <BitrateUnitToggle unit={unit} onChange={setUnit} />
          ) : undefined
        }
      >
        {activeMetric ? renderMetricChart(activeMetric, '100%') : null}
      </FullscreenChartDialog>
      <p className="text-muted-foreground text-xs">
        Primary video on this page. Each point covers the preceding sample
        interval. RTP marker gaps are counted when frames resume and can include
        pauses. They do not confirm a decoder freeze.
      </p>
    </section>
  )
}
