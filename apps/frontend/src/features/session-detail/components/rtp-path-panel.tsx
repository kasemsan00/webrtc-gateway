import { useMemo, useState } from 'react'
import {
  CartesianGrid,
  Line,
  LineChart,
  ReferenceLine,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { QueueVideoChart } from './queue-video-chart'
import { MetricHelp } from './metric-help'
import { pathSeries, signals } from './rtp-path'
import { ExpandChartButton, FullscreenChartDialog } from './chart-controls'
import type { PathSample } from './rtp-path'

const clock = new Intl.DateTimeFormat('en-GB', {
  timeZone: 'Asia/Bangkok',
  hour12: false,
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
})
const timestamp = (t: number) => clock.format(t)
const metrics = [
  ['Bitrate', 'kbps', 'inRate', 'outRate'],
  ['Loss', '%', 'inLoss', 'outLoss'],
  ['Jitter', 'ms', 'inJitter', 'outJitter'],
] as const
const format = (n: number | null) =>
  n == null ? '—' : n.toLocaleString('en-US', { maximumFractionDigits: 2 })
export function RTPPathPanel({
  samples,
  diagnostics = samples,
  onFocus,
}: {
  samples: ReadonlyArray<PathSample>
  diagnostics?: ReadonlyArray<PathSample>
  onFocus: (time: number) => void
}) {
  const [video, setVideo] = useState(true)
  const [down, setDown] = useState(true)
  const [selectedTime, setSelectedTime] = useState<number>()
  const [full, expand] = useState(false)
  const [zoom, setZoom] = useState(false)
  const data = useMemo(
    () => pathSeries(samples, video, down),
    [samples, video, down],
  )
  if (!data.length)
    return (
      <p className="text-muted-foreground text-xs">
        RTP path · No ingress samples in this selection. Older calls and calls
        without media may have no data.
      </p>
    )
  const select = (k: number) => setSelectedTime(data[k].time)
  const i =
    selectedTime === undefined
      ? data.length - 1
      : Math.max(
          0,
          data.findIndex((x) => x.time >= selectedTime),
        )
  const point = data[i]
  const alerts = data.flatMap((v, k) => (signals(v).length ? [k] : []))
  const next = alerts.find((k) => k > i) ?? alerts[0]
  const start = zoom ? Math.max(0, i - 10) : 0
  const visible = zoom ? data.slice(start, i + 11) : data
  const flags = signals(point)
  const controls = (
    <div className="flex flex-wrap items-center gap-2 text-xs">
      <select
        aria-label="Media path direction"
        className="border bg-background rounded-md p-1.5"
        value={down ? 'down' : 'up'}
        onChange={(e) => setDown(e.target.value === 'down')}
      >
        <option value="down">SIP → Gateway → App</option>
        <option value="up">App → Gateway → SIP</option>
      </select>
      <div className="flex rounded-md border overflow-hidden">
        {['Audio', 'Video'].map((name, j) => (
          <button
            key={name}
            type="button"
            className="px-3 py-1.5 aria-pressed:bg-primary aria-pressed:text-primary-foreground"
            aria-pressed={video === (j === 1)}
            onClick={() => setVideo(j === 1)}
          >
            {name}
          </button>
        ))}
      </div>
      {data.length > 21 && (
        <button
          type="button"
          className="rounded-md border px-2 py-1.5"
          aria-pressed={zoom}
          onClick={() => setZoom(!zoom)}
        >
          {zoom ? 'Full range' : 'Zoom to sample'}
        </button>
      )}
    </div>
  )
  const body = (
    <div className="space-y-3 min-w-0 text-xs tabular-nums">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-muted-foreground">
        <span className="font-medium text-sky-600 dark:text-sky-400">
          ━ Ingress · {down ? 'SIP' : 'App'} <MetricHelp name="Ingress" />
        </span>
        <span className="font-medium text-amber-700 dark:text-amber-400">
          ┅ Egress · {down ? 'App' : 'SIP'} <MetricHelp name="Egress" />
        </span>
        <span className="ml-auto">
          {point.route === 'relay'
            ? 'Relay (RTPEngine)'
            : point.route === 'direct PBX'
              ? 'Direct PBX (Asterisk)'
              : point.route === 'direct'
                ? 'Direct RTP'
                : point.asteriskSDP
                  ? 'RTP ↔ Asterisk SDP'
                  : 'No route report'}{' '}
          · SIP {down ? 'source' : 'target'}{' '}
          <code className="text-foreground break-all">{point.peer || '—'}</code>{' '}
          <MetricHelp name="SIP peer" />
        </span>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-muted-foreground">
          Samples with loss, resets or drops{' '}
          <MetricHelp name="Flagged samples" />
        </span>
        <span className="font-semibold tabular-nums">
          {alerts.length} / {data.length}
        </span>
        {alerts.length > 0 && (
          <button
            type="button"
            onClick={() => select(next)}
            className="ml-auto text-sky-700 dark:text-sky-400 font-medium underline underline-offset-4"
          >
            Next flagged sample
          </button>
        )}
      </div>
      {video && down && <QueueVideoChart samples={diagnostics} />}
      <div className="rounded-lg border divide-y">
        {metrics.map(([name, unit, a, b], j) => (
          <div
            key={name}
            className="grid grid-cols-[6rem_minmax(0,1fr)] sm:grid-cols-[8rem_minmax(0,1fr)] items-center px-2 py-2"
          >
            <div className="space-y-1">
              <strong>{name}</strong>
              <MetricHelp name={name} />{' '}
              <span className="text-muted-foreground">{unit}</span>
              <div className="text-sky-600 dark:text-sky-400 font-medium">
                {format(point[a])}
              </div>
              <div className="text-amber-700 dark:text-amber-400 font-medium">
                {format(point[b])}
              </div>
            </div>
            <div className={full ? 'h-[19vh] min-h-28' : 'h-28'}>
              <ResponsiveContainer width="100%" height="100%">
                <LineChart
                  data={visible}
                  margin={{ left: 0, right: 16, top: 6, bottom: 0 }}
                  syncId="rtp-path"
                  onClick={(ev) => {
                    const k = Number(ev.activeTooltipIndex)
                    if (Number.isInteger(k) && visible[k]) select(k + start)
                  }}
                >
                  <CartesianGrid
                    vertical={false}
                    stroke="currentColor"
                    strokeOpacity={0.1}
                  />
                  <XAxis
                    dataKey="time"
                    type="number"
                    domain={['dataMin', 'dataMax']}
                    tickFormatter={timestamp}
                    tick={{ fontSize: 10 }}
                    minTickGap={28}
                    tickLine={false}
                    axisLine={false}
                    height={j === 2 ? 22 : 0}
                    hide={j !== 2}
                  />
                  <YAxis
                    width={47}
                    tickLine={false}
                    axisLine={false}
                    tick={{ fontSize: 10 }}
                    domain={[0, 'auto']}
                    tickFormatter={(v) => format(Number(v))}
                  />
                  <ReferenceLine
                    x={point.time}
                    stroke="currentColor"
                    strokeOpacity={0.4}
                    strokeDasharray="2 3"
                  />
                  <Tooltip
                    isAnimationActive={false}
                    labelFormatter={(v) => timestamp(Number(v))}
                    formatter={(v) => format(Number(v)) + ' ' + unit}
                    contentStyle={{
                      background: 'var(--background)',
                      borderRadius: 8,
                    }}
                  />
                  <Line
                    dataKey={a}
                    name="Ingress"
                    isAnimationActive={false}
                    stroke="#0284c7"
                    strokeWidth={2}
                    dot={visible.length <= 2}
                    type="linear"
                  />
                  <Line
                    dataKey={b}
                    name={j === 0 ? 'Egress' : 'Receiver RTCP'}
                    strokeDasharray="5 3"
                    isAnimationActive={false}
                    stroke="#d97706"
                    strokeWidth={2}
                    dot={visible.length <= 2}
                    type="linear"
                  />
                </LineChart>
              </ResponsiveContainer>
            </div>
          </div>
        ))}
      </div>
      <div className="flex items-center gap-3">
        <strong>{timestamp(point.time)} ICT</strong>
        <input
          aria-label="RTP sample"
          type="range"
          className="min-w-0 flex-1 accent-sky-600"
          min={0}
          max={data.length - 1}
          value={i}
          onChange={(e) => select(Number(e.target.value))}
        />
        <span>
          {i + 1} / {data.length}
        </span>
        <button
          className="rounded-md border px-2 py-1"
          type="button"
          onClick={() => {
            onFocus(point.time)
            expand(false)
          }}
        >
          Focus timeline
        </button>
      </div>
      <div className="flex flex-wrap gap-x-4 gap-y-2 bg-muted/50 rounded-lg p-3">
        {Object.entries({
          Gaps: point.gap,
          Reordered: point.reordered,
          Duplicate: point.duplicate,
          Late: point.late,
          Resets: point.resets,
          ...(down ? { 'UDP drops': point.udp } : {}),
          ...(down && video
            ? {
                'Queue peak': point.peak,
                'Max wait (ms)': point.delay,
                'Evicted groups': point.drops,
              }
            : {}),
          'Leg write errors': point.errors,
        }).map(([k, v]) => (
          <span key={k} className="text-muted-foreground">
            {k} <b className="text-foreground">{format(v)}</b>
            <MetricHelp name={k} />
          </span>
        ))}
      </div>
      {flags.length > 0 && (
        <p className="text-amber-700 dark:text-amber-400">
          {flags.join(' · ')}
        </p>
      )}
      <p className="text-muted-foreground">
        Select a point or move the slider. Bitrate compares gateway reads and
        successful writes. Ingress loss estimates missing sequences. Egress loss
        and jitter use the latest matching receiver report. A dash means
        unavailable. Different rates alone do not prove network loss.
      </p>
    </div>
  )
  return (
    <section className="min-w-0 space-y-3 rounded-xl border p-3">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="mr-auto font-semibold text-sm">
          RTP ingress / egress <MetricHelp name="RTP ingress / egress" />
        </h3>
        {controls}
        <ExpandChartButton
          label="Expand RTP path"
          onClick={() => expand(true)}
        />
      </div>
      {!full && body}
      <FullscreenChartDialog
        open={full}
        onOpenChange={expand}
        title="RTP ingress / egress"
        description="Compare the incoming stream with gateway writes and receiver reports."
        controls={controls}
      >
        {full && body}
      </FullscreenChartDialog>
    </section>
  )
}
