import { useEffect, useId, useMemo, useState } from 'react'
import {
  CartesianGrid,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import {
  fetchSessionEvents,
  fetchSessionStats,
} from '../services/session-detail-api'
import { useGraphHistory } from './graph-history'
import { rttLevel } from './ice-rtt'
import { MetricHelp } from './metric-help'
import { combineSamples, useLiveSession } from './live-session'
import { RouteRecoveryPanel } from './route-recovery-panel'
import { recoveryFromStats, recoveryWindows } from './route-recovery'
import { RouteDiagnostics, routeEvents } from './route-diagnostics'
import { RTPPathPanel } from './rtp-path-panel'
import { CallFlow } from './call-flow'
import {
  BitrateUnitToggle,
  ChartTooltipContent,
  ExpandChartButton,
  FullscreenChartDialog,
  bitrateUnitLabel,
  convertBitrate,
  formatBitrateValue,
} from './chart-controls'
import type { Recovery } from './route-recovery'
import type { SessionOverview, SessionStats } from '../types'
import type { BitrateUnit, ChartTooltipEntry } from './chart-controls'
import type { Pulse } from '@/features/incidents/model'
import { Badge } from '@/components/ui/badge'
import {
  Timeline,
  TimelineConnector,
  TimelineContent,
  TimelineDot,
  TimelineItem,
  TimelineTime,
} from '@/components/ui/timeline'
import { fetchClientDiagnosticSessionEvents } from '@/features/client-diagnostics/services/client-diagnostics-api'
import { issues, results, timing } from '@/features/incidents/model'
import { cn } from '@/lib/utils'

export type ChartMode = 'all' | 'audio' | 'video' | 'rtt'

export function formatCaseReviewTooltipValue(
  value: number,
  entry: ChartTooltipEntry,
  unit: BitrateUnit,
): string {
  return ['rtt', 'min', 'max'].includes(String(entry.dataKey))
    ? `${value} ms`
    : formatBitrateValue(value, unit)
}

type Entry = { time: number; source: string; label: string; alert: boolean }
type Sample = { time: number; p: Pulse; path?: unknown; recovery?: Recovery }
type EvidenceSet = {
  rows: Array<Entry>
  samples: Array<Sample>
  coverage: Array<string>
  partial: boolean
  clientCount: number
  clientVersion?: string
}
const clock = (value: number) =>
  new Date(value).toLocaleTimeString('en-GB', {
    timeZone: 'Asia/Bangkok',
    hour12: false,
  })
function sample(row: SessionStats): Array<Sample> {
  const p = row.data?.pulse as Pulse | undefined
  return p &&
    Array.isArray(p.bytes) &&
    p.bytes.length === 4 &&
    p.bytes.every(Number.isFinite)
    ? [
        {
          time: Date.parse(row.timestamp),
          p,
          path: row.data?.rtpPath,
          recovery: recoveryFromStats(row),
        },
      ]
    : []
}

type ChartSample = {
  time: number
  p: Pick<Pulse, 'bytes' | 'rtt'>
  path?: unknown
  min?: number
  max?: number
  step?: number
}
export function bitrate(
  samples: ReadonlyArray<ChartSample>,
  unit: BitrateUnit = 'kbps',
) {
  return samples.map(({ time, p, min, max, step }, i) => {
    const prev = i > 0 ? samples[i - 1] : undefined
    const rate = (k: number) => {
      if (!prev) return null
      const dt = time - prev.time
      const delta = p.bytes[k] - prev.p.bytes[k]
      if (step && prev.step && dt > 1600 * Math.max(step, prev.step))
        return null
      if (dt <= 0 || dt > 60000 || delta < 0) return null
      const kbps = Math.round((delta * 80) / dt) / 10
      return convertBitrate(kbps, unit)
    }
    return {
      time,
      min,
      max,
      rtt:
        p.rtt != null && Number.isFinite(p.rtt) && p.rtt >= 0
          ? p.rtt
          : undefined,
      down: rate(0),
      up: rate(1),
      videoDown: rate(2),
      videoUp: rate(3),
    }
  })
}
async function collect(id: string, limit: number): Promise<EvidenceSet> {
  async function pages<T>(
    fetcher: (
      id: string,
      params: { page: number; pageSize: number },
    ) => Promise<{ items: Array<T>; total: number }>,
  ) {
    const first = await fetcher(id, { page: 1, pageSize: 100 })
    const items = first.items.slice()
    for (let page = 2; page <= limit && items.length < first.total; page++) {
      const next = await fetcher(id, { page, pageSize: 100 })
      if (!next.items.length) break
      items.push(...next.items)
    }
    return { items, total: first.total }
  }
  const [events, stats, client] = await Promise.allSettled([
    pages(fetchSessionEvents),
    pages(fetchSessionStats),
    pages(fetchClientDiagnosticSessionEvents),
  ])
  const rows: Array<Entry> = []
  const coverage = [events, stats, client].map(
    (r, i) =>
      ['Events', 'Stats', 'Client'][i] +
      ' ' +
      (r.status === 'fulfilled'
        ? r.value.items.length + '/' + r.value.total
        : 'unavailable'),
  )
  if (events.status === 'fulfilled')
    for (const e of events.value.items) {
      if (
        e.category === 'client' &&
        client.status === 'fulfilled' &&
        client.value.items.some((c) => c.id === e.id)
      )
        continue
      rows.push({
        time: Date.parse(e.timestamp),
        source: e.category,
        label: [e.name, e.sipMethod, e.sipStatusCode, e.state]
          .filter(Boolean)
          .join(' · '),
        alert:
          /fail|timeout|error|disconnected|reject/.test(e.name) ||
          (!!e.sipStatusCode &&
            e.sipStatusCode >= 400 &&
            ![401, 407, 487].includes(e.sipStatusCode)),
      })
    }
  const clients = client.status === 'fulfilled' ? client.value.items : []
  for (const e of clients)
    rows.push({
      time: Date.parse(e.timestamp),
      source: 'client',
      label: e.name,
      alert: e.data?.level === 'error',
    })
  const samples =
    stats.status === 'fulfilled'
      ? stats.value.items.flatMap(sample).sort((a, b) => a.time - b.time)
      : []
  let previous = ''
  for (const { time, p } of samples) {
    const signal = issues(p)
    const label =
      [
        p.ice,
        p.iceRoute,
        p.held ? 'Local hold' : '',
        p.remoteHeld ? 'Remote hold' : '',
        signal,
      ]
        .filter(Boolean)
        .join(' · ') || 'Sample'
    if (label !== previous)
      rows.push({ time, source: 'media', label, alert: !!signal })
    previous = label
  }
  return {
    rows: rows.sort((a, b) => a.time - b.time),
    samples,
    coverage,
    partial: [events, stats, client].some(
      (r) => r.status === 'fulfilled' && r.value.total > r.value.items.length,
    ),
    clientCount: clients.length,
    clientVersion: clients
      .map((c) => c.data?.appVersion)
      .find((v): v is string => typeof v === 'string' && !!v),
  }
}
export function report(o: SessionOverview, info?: EvidenceSet) {
  const e = o.evidence
  return [
    'K2 Gateway · Call review',
    'Session ' + o.sessionId,
    'Started ' + (o.createdAt || '—') + ' · ' + (o.direction || '—'),
    'Trunk ' +
      (o.trunkId ?? '—') +
      ' · ' +
      (o.clientInferred ? '≈ ' : '') +
      (o.clientPlatform || 'Unknown') +
      ' ' +
      (o.clientOS || '') +
      ' ' +
      (o.clientVersion || ''),
    'Gateway ' + (e?.gatewayVersion || '—') + ' · ' + (e?.instance || '—'),
    'Codecs ' + (e?.audioCodec || '—') + ' / ' + (e?.videoCodec || '—'),
    'Result ' +
      (o.liveState && !o.endedAt
        ? 'Live'
        : results[e?.outcome ?? ''] || 'Unverified') +
      ' · INVITE response ' +
      (e?.sipCode || '—'),
    'Answered ' +
      (e?.answeredAt || '—') +
      ' · Connected ' +
      timing(e?.answeredAt, o.endedAt),
    'Ended ' + (o.endedAt || '—'),
    'End reason ' +
      (/^[a-z_]{2,48}$/.test(o.endReason ?? '') ? o.endReason : '—'),
    'Last ICE route ' + (e?.iceRoute || '—'),
    'Recorded signals ' + (issues(e) || 'None confirmed'),
    'Coverage ' + (info?.coverage.join(' · ') || 'Not loaded'),
    ...(info?.rows
      .filter((r) => r.alert)
      .slice(0, 12)
      .map(
        (r) =>
          new Date(r.time).toISOString() +
          ' · ' +
          (r.source === 'media'
            ? r.label
            : r.source === 'client'
              ? 'Client error'
              : 'Check gateway event'),
      ) ?? []),
    'Packet activity does not confirm playback. Verify hold, mute and endpoint diagnostics.',
  ].join('\n')
}
export function CaseReview({ overview: o }: { overview: SessionOverview }) {
  const [saved, setInfo] = useState<EvidenceSet>()
  const [reload, setReload] = useState(0)
  const [limit, setLimit] = useState(1)
  const [filter, setFilter] = useState('all')
  const [chart, setChart] = useState<ChartMode>('all')
  const [unit, setUnit] = useState<BitrateUnit>('kbps')
  const [chartFullscreen, setChartFullscreen] = useState(false)
  const video = chart === 'video'
  const [notice, setNotice] = useState('')
  const [focus, setFocus] = useState<number>()
  const id = o.sessionId,
    e = o.evidence
  useEffect(() => {
    let gone = false
    setInfo(undefined)
    setFocus(undefined)
    setNotice('')
    void collect(id, limit)
      .then((r) => {
        if (!gone) setInfo(r)
      })
      .catch(() => {
        if (!gone) setNotice('Evidence unavailable')
      })
    return () => {
      gone = true
    }
  }, [id, reload, o.endedAt, limit])
  const live = useLiveSession(o)
  const info = useMemo(() => {
    if (!saved || !live.enabled) return saved
    const samples = combineSamples(saved.samples, live.frames, live.minutes)
    const rows = saved.rows.slice()
    const seen = new Set(
      rows.map((r) => r.time + ' ' + r.source + ' ' + r.label),
    )
    for (const x of live.events) {
      const time = Date.parse(x.timestamp)
      const source = x.category
      const label =
        source === 'client'
          ? x.name
          : [x.name, x.sipMethod, x.sipStatusCode, x.state]
              .filter(Boolean)
              .join(' · ')
      if (!seen.has(time + ' ' + source + ' ' + label))
        rows.push({
          time,
          source,
          label,
          alert:
            x.level === 'error' ||
            /fail|timeout|error|disconnected|reject/.test(x.name) ||
            ((x.sipStatusCode ?? 0) >= 400 &&
              ![401, 407, 487].includes(x.sipStatusCode ?? 0)),
        })
    }
    let previous = ''
    for (const point of samples) {
      if (!point.state) continue
      const issue = issues(point.p)
      const label = [point.state, point.abr?.phase, issue]
        .filter(Boolean)
        .join(' · ')
      if (previous !== label)
        rows.push({ time: point.time, source: 'media', label, alert: !!issue })
      previous = label
    }
    return {
      ...saved,
      samples,
      rows,
      clientCount: Math.max(
        saved.clientCount,
        live.events.filter((x) => x.category === 'client').length,
      ),
    }
  }, [saved, live.enabled, live.frames, live.events, live.minutes])
  useEffect(() => {
    setFocus(undefined)
  }, [live.follow])
  const text = report(o, info)
  const milestones = [
    { at: o.createdAt, label: 'Created' },
    { at: e?.answeredAt, label: 'Answered' },
    { at: o.endedAt, label: 'Ended' },
  ].flatMap((m) =>
    m.at
      ? [
          {
            time: Date.parse(m.at),
            source: 'session',
            label: m.label,
            alert: false,
          },
        ]
      : [],
  )
  const { transitions, windows } = useMemo(() => {
    const points = info?.samples ?? []
    const events = routeEvents(points)
    return { transitions: events, windows: recoveryWindows(points, events) }
  }, [info?.samples])
  const rows = [...milestones, ...(info?.rows ?? []), ...transitions].sort(
    (a, b) => a.time - b.time,
  )
  const filtered = rows.filter(
    (r) =>
      (filter === 'all' ||
        (filter === 'signals' ? r.alert : r.source === filter)) &&
      (focus === undefined || Math.abs(r.time - focus) <= 15000),
  )
  const gaps = issues(e)
  const first = rows.find((r) => r.alert)
  const button = 'rounded-md border bg-background px-2.5 py-1 hover:bg-muted'
  const graph = useGraphHistory(id, o.endedAt, reload)
  const stored = graph.history?.samples
  const useStored = stored && (stored.length > 1 || !info?.samples.length)
  const chartSamples = useStored ? stored : info?.samples
  const range = useMemo(
    () => Array.from(new Set(stored?.map((x) => x.step))),
    [stored],
  )
  const rolled = stored?.some((x) => x.min != null)
  const chartData = useMemo(
    () => bitrate(chartSamples ?? [], unit),
    [chartSamples, unit],
  )
  const gradientId =
    'ice' + useId().replace(/:/g, '') + (chartFullscreen ? 'full' : 'inline')
  const stops = useMemo(() => {
    const out: Array<{ offset: number; color: string }> = []
    for (let i = 0; i < chartData.length; i++) {
      const color = rttLevel(chartData[i].rtt).color
      const prev = out.at(-1)?.color
      if (prev === color) continue
      const offset = i === 0 ? 0 : (i - 0.5) / (chartData.length - 1)
      if (prev) out.push({ offset, color: prev })
      out.push({ offset, color })
    }
    return out
  }, [chartData])
  const lastRtt = chartData.at(-1)?.rtt
  const level = rttLevel(lastRtt)
  const indicator = (
    <span className="inline-flex flex-wrap items-center gap-1 rounded-md border bg-background px-2 py-0.5 text-xs tabular-nums">
      <span>ICE RTT</span>
      <MetricHelp name="ICE RTT" />
      <span className="text-muted-foreground">ล่าสุด</span>
      <span className="font-semibold">
        {lastRtt == null ? '—' : lastRtt + ' ms'}
      </span>
      <span
        className="inline-flex items-center gap-1 rounded px-1.5 py-0.5"
        style={{ backgroundColor: level.color + '1a' }}
      >
        <i
          aria-hidden
          className="size-2 rounded-full"
          style={{ backgroundColor: level.color }}
        />
        {level.label}
      </span>
    </span>
  )
  const chartTitle =
    chart === 'all'
      ? `RTP bitrate · ${bitrateUnitLabel(unit)} · ICE RTT · ms`
      : chart === 'rtt'
        ? 'ICE RTT · ms'
        : `RTP bitrate · ${bitrateUnitLabel(unit)}`

  const chartLegend =
    chart === 'all' ? (
      <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-0.5 font-medium">
        <span className="text-sky-600 dark:text-sky-400">Audio ↓</span>
        <span className="text-amber-600 dark:text-amber-400">Audio ↑</span>
        <span className="text-emerald-600 dark:text-emerald-400">Video ↓</span>
        <span className="text-purple-600 dark:text-purple-400">Video ↑</span>
        {indicator}
      </span>
    ) : chart === 'rtt' ? (
      indicator
    ) : (
      <span>
        <span className="text-sky-600 dark:text-sky-400">↓ to app</span> /{' '}
        <span className="text-amber-600 dark:text-amber-400">↑ to SIP</span>
      </span>
    )

  const chartDescription =
    chart === 'all' ? (
      <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-0.5">
        <span className="text-sky-600 dark:text-sky-400">Audio ↓</span>
        <span className="text-amber-600 dark:text-amber-400">Audio ↑</span>
        <span className="text-emerald-600 dark:text-emerald-400">Video ↓</span>
        <span className="text-purple-600 dark:text-purple-400">Video ↑</span>
        <span>ICE RTT (ms)</span>
        <span>· Bangkok time · click any point to focus timeline</span>
      </span>
    ) : chart === 'rtt' ? (
      <span>
        <span>ICE RTT (ms)</span>
        {' · Bangkok time · click any point to focus timeline'}
      </span>
    ) : (
      <span>
        <span className="text-sky-600 dark:text-sky-400">↓ to app (down)</span>{' '}
        /{' '}
        <span className="text-amber-600 dark:text-amber-400">
          ↑ to SIP (up)
        </span>
        {' · Bangkok time · click any point to focus timeline'}
      </span>
    )

  const renderLineChart = (suffix: string) => (
    <ResponsiveContainer width="100%" height="100%">
      <LineChart
        data={chartData}
        onClick={(s) => {
          if (s.activeLabel) {
            setFocus(Number(s.activeLabel))
            setFilter('all')
          }
        }}
      >
        <defs>
          <linearGradient
            id={gradientId + suffix}
            x1="0%"
            x2="100%"
            y1="0%"
            y2="0%"
          >
            {stops.map((s, i) => (
              <stop key={i} offset={s.offset} stopColor={s.color} />
            ))}
          </linearGradient>
        </defs>
        <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" />
        <XAxis
          dataKey="time"
          tickFormatter={clock}
          tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
          stroke="var(--border)"
          minTickGap={32}
        />
        {chart !== 'rtt' ? (
          <YAxis
            yAxisId="bitrate"
            width={unit === 'mbps' ? 54 : 46}
            tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
            stroke="var(--border)"
          />
        ) : null}
        {chart === 'all' ? (
          <YAxis
            key="rtt-right"
            yAxisId="rtt"
            orientation="right"
            width={54}
            tickFormatter={(v) => `${v} ms`}
            tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
            stroke="var(--border)"
          />
        ) : null}
        {chart === 'rtt' ? (
          <YAxis
            key="rtt-left"
            yAxisId="rtt"
            orientation="left"
            width={54}
            tickFormatter={(v) => `${v} ms`}
            tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
            stroke="var(--border)"
          />
        ) : null}
        <Tooltip
          cursor={{
            stroke: 'var(--muted-foreground)',
            strokeDasharray: '3 3',
            strokeOpacity: 0.5,
          }}
          content={
            <ChartTooltipContent
              labelFormatter={(v) => clock(Number(v))}
              valueFormatter={(value, entry) =>
                formatCaseReviewTooltipValue(value, entry, unit)
              }
            />
          }
        />
        {rolled && (chart === 'all' || chart === 'rtt') && (
          <>
            <Line
              yAxisId="rtt"
              dataKey="max"
              name="Peak RTT"
              stroke="#dc2626"
              dot={false}
              isAnimationActive={false}
            />
            <Line
              yAxisId="rtt"
              dataKey="min"
              name="Minimum RTT"
              stroke="#16a34a"
              dot={false}
              isAnimationActive={false}
            />
          </>
        )}
        {chart === 'all' ? (
          <>
            <Line
              yAxisId="bitrate"
              dataKey="down"
              name="Audio ↓"
              stroke="#0284c7"
              dot={false}
              isAnimationActive={false}
            />
            <Line
              yAxisId="bitrate"
              dataKey="up"
              name="Audio ↑"
              stroke="#d97706"
              dot={false}
              isAnimationActive={false}
            />
            <Line
              yAxisId="bitrate"
              dataKey="videoDown"
              name="Video ↓"
              stroke="#059669"
              dot={false}
              isAnimationActive={false}
            />
            <Line
              yAxisId="bitrate"
              dataKey="videoUp"
              name="Video ↑"
              stroke="#9333ea"
              dot={false}
              isAnimationActive={false}
            />
            <Line
              yAxisId="rtt"
              dataKey="rtt"
              name="ICE RTT"
              stroke={
                stops.length > 1
                  ? 'url(#' + gradientId + suffix + ') ' + level.color
                  : level.color
              }
              activeDot={(props: {
                cx?: number
                cy?: number
                payload?: { rtt?: number }
              }) => (
                <circle
                  cx={props.cx}
                  cy={props.cy}
                  r={4}
                  fill={rttLevel(props.payload?.rtt).color}
                />
              )}
              strokeDasharray="4 2"
              dot={false}
              isAnimationActive={false}
            />
          </>
        ) : chart === 'rtt' ? (
          <Line
            yAxisId="rtt"
            dataKey="rtt"
            name="ICE RTT"
            stroke={
              stops.length > 1
                ? 'url(#' + gradientId + suffix + ') ' + level.color
                : level.color
            }
            activeDot={(props: {
              cx?: number
              cy?: number
              payload?: { rtt?: number }
            }) => (
              <circle
                cx={props.cx}
                cy={props.cy}
                r={4}
                fill={rttLevel(props.payload?.rtt).color}
              />
            )}
            isAnimationActive={false}
          />
        ) : (
          <>
            <Line
              yAxisId="bitrate"
              dataKey={video ? 'videoDown' : 'down'}
              name="down"
              stroke="#0284c7"
              dot={false}
              isAnimationActive={false}
            />
            <Line
              yAxisId="bitrate"
              dataKey={video ? 'videoUp' : 'up'}
              name="up"
              stroke="#d97706"
              dot={false}
              isAnimationActive={false}
            />
          </>
        )}
      </LineChart>
    </ResponsiveContainer>
  )

  const chartControls = (
    <div className="flex flex-wrap items-center gap-2">
      {chart !== 'rtt' ? (
        <BitrateUnitToggle unit={unit} onChange={setUnit} />
      ) : null}
      <select
        className={button}
        aria-label="Graph"
        value={chart}
        onChange={(ev) => setChart(ev.target.value as ChartMode)}
      >
        <option value="all">All</option>
        <option value="audio">Audio</option>
        <option value="video">Video</option>
        <option value="rtt">RTT</option>
      </select>
    </div>
  )
  function save() {
    const href = URL.createObjectURL(
      new Blob([text], { type: 'text/plain;charset=utf-8' }),
    )
    const a = document.createElement('a')
    a.href = href
    a.download = 'case-' + id + '.txt'
    a.click()
    setTimeout(() => URL.revokeObjectURL(href), 1000)
  }
  return (
    <section className="space-y-3 rounded-lg border bg-card p-4 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="mr-auto font-semibold">
          Call analysis ·{' '}
          {o.liveState && !o.endedAt
            ? 'Live'
            : results[e?.outcome ?? ''] || 'Unverified'}
        </h2>
        <button className={button} onClick={() => setReload((x) => x + 1)}>
          Refresh evidence
        </button>
        <button
          className={button}
          onClick={() =>
            navigator.clipboard.writeText(text).then(
              () => setNotice('Summary copied'),
              () => setNotice('Clipboard blocked. Download instead.'),
            )
          }
        >
          Copy summary
        </button>
        <button className={button} onClick={save}>
          Export case (.txt)
        </button>
        <button
          className={button}
          onClick={() =>
            navigator.clipboard.writeText(location.href).then(
              () => setNotice('Link copied'),
              () => setNotice('Clipboard blocked'),
            )
          }
        >
          Copy link
        </button>
      </div>
      {notice && <p role="status">{notice}</p>}
      <div className="grid gap-3 rounded-md bg-muted/50 p-3 text-xs sm:grid-cols-2 lg:grid-cols-4">
        {Object.entries({
          'Last WebRTC path': e?.iceRoute === 'relay' ? 'TURN' : e?.iceRoute,
          'Before answer': timing(o.createdAt, e?.answeredAt),
          'Connected incl. hold': timing(e?.answeredAt, o.endedAt),
          'INVITE response': e?.sipCode,
          'Recorded cause': e?.cause || e?.decision || o.endReason,
          'SIP server': e?.sipServer,
          Gateway: e?.gatewayVersion,
          Instance: e?.instance,
          Codecs: [e?.audioCodec, e?.videoCodec].filter(Boolean).join(' / '),
          'App version (client log)': info?.clientVersion,
        }).map(([key, value]) => (
          <div key={key}>
            <p className="text-muted-foreground">{key}</p>
            <strong className="break-all">{value || '—'}</strong>
          </div>
        ))}
      </div>
      {!o.liveState && !o.endedAt && (
        <p className="text-amber-700 dark:text-amber-300">
          No live confirmation on this gateway. Check the owning instance and
          Session Directory.
        </p>
      )}
      <p>
        {' '}
        {gaps ||
          first?.label ||
          (!info
            ? 'Loading evidence…'
            : 'No confirmed issue in loaded evidence.')}{' '}
        {e?.outcome === 'failed'
          ? 'Check the final INVITE response, authentication retries and SDP. '
          : e?.outcome === 'no_answer'
            ? 'Check inbound delivery and WS availability at the time of the call. '
            : e?.reconnecting
              ? 'Compare ICE recovery with packet activity. '
              : e?.highRTT
                ? 'Compare the RTT graph with the time of the symptom. '
                : ''}{' '}
        {first && (
          <button
            className="underline"
            onClick={() => {
              setFilter('all')
              setFocus(first.time)
            }}
          >
            First loaded signal · {clock(first.time)}
          </button>
        )}
      </p>
      <p className="text-xs text-muted-foreground">
        {info?.coverage.join(' · ') || 'Loading evidence…'} · Up to{' '}
        {limit * 100} per source, snapshot in Bangkok time.{' '}
        {info?.partial && limit < 10 && (
          <button className="underline" onClick={() => setLimit(10)}>
            Load up to 1,000 per source
          </button>
        )}{' '}
        {info && !info.clientCount ? 'No client evidence loaded. ' : ''}{' '}
        {e?.audioGap || e?.videoGap
          ? 'Check hold, mute, camera and ICE changes. '
          : ''}
        RTP does not confirm playback. Export excludes raw payloads, phone
        numbers and SIP identities.
      </p>
      {live.bar}
      {info && <CallFlow samples={info.samples} />}
      <RouteDiagnostics
        media={o.media}
        path={live.enabled ? info?.samples.at(-1)?.path : undefined}
      />
      <RouteRecoveryPanel
        windows={windows}
        focus={(ms) => {
          setFilter('all')
          setFocus(ms)
        }}
      />
      {o.endedAt && (
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          {graph.failed ? (
            'Graph history unavailable · showing available diagnostics'
          ) : useStored ? (
            <span>
              Graph history · {range.join(' / ')} s ·{' '}
              {stored.length.toLocaleString()} points
              {rolled && ' · Mean RTT with minimum and peak'}
            </span>
          ) : graph.history ? (
            'Using available diagnostic samples'
          ) : (
            'Loading graph history…'
          )}
          {graph.older && (
            <button type="button" className={button} onClick={graph.older}>
              Earlier points
            </button>
          )}
          {graph.newer && (
            <button type="button" className={button} onClick={graph.newer}>
              Later points
            </button>
          )}
        </div>
      )}
      {(chartSamples?.length ?? 0) > 1 ? (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
            <strong className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
              <span>{chartTitle}</span>
              {chart !== 'rtt' && <MetricHelp name="RTP bitrate / ICE RTT" />}
              <span>·</span>
              {chartLegend}
            </strong>
            <div className="flex flex-wrap items-center gap-2">
              {chartControls}
              <ExpandChartButton
                onClick={() => setChartFullscreen(true)}
                label="Expand call analysis chart to fullscreen"
              />
            </div>
          </div>
          <div className="h-36">{renderLineChart('small')}</div>
          <FullscreenChartDialog
            open={chartFullscreen}
            onOpenChange={setChartFullscreen}
            title={chartTitle}
            description={chartDescription}
            controls={
              <>
                {(chart === 'all' || chart === 'rtt') && indicator}
                {chartControls}
              </>
            }
          >
            {renderLineChart('large')}
          </FullscreenChartDialog>
        </>
      ) : (
        <p className="text-xs text-muted-foreground">
          {indicator} Bitrate requires two comparable RTP samples.
        </p>
      )}
      {chartSamples && (
        <RTPPathPanel
          key={live.follow}
          samples={chartSamples}
          diagnostics={info?.samples}
          onFocus={setFocus}
        />
      )}
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <strong>Timeline</strong>
        <select
          aria-label="Timeline source"
          className={button}
          value={filter}
          onChange={(ev) => setFilter(ev.target.value)}
        >
          {['all', 'signals', ...new Set(rows.map((r) => r.source))].map(
            (x) => (
              <option key={x}>{x}</option>
            ),
          )}
        </select>
        {focus !== undefined && (
          <button className={button} onClick={() => setFocus(undefined)}>
            {clock(focus)} ±15s · Clear
          </button>
        )}
      </div>
      <div className="max-h-52 overflow-auto rounded-md border border-border/60 p-2 text-xs">
        {filtered.length > 0 ? (
          <Timeline
            aria-label="Call analysis timeline"
            className="gap-0 [--timeline-connector-thickness:1px] [--timeline-dot-size:0.625rem]"
          >
            {filtered.map((r, i) => (
              <TimelineItem
                key={`${r.time}-${r.source}-${r.label}-${i}`}
                data-alert={r.alert ? 'true' : 'false'}
                className={cn(
                  'grid grid-cols-[58px_var(--timeline-dot-size)_1fr] items-stretch gap-x-2 rounded px-1.5 pb-0 text-xs',
                  r.alert &&
                    'bg-amber-500/10 text-amber-700 dark:text-amber-300',
                )}
              >
                <TimelineTime
                  dateTime={
                    Number.isFinite(r.time)
                      ? new Date(r.time).toISOString()
                      : undefined
                  }
                  className={cn(
                    'py-1 font-mono text-[11px] leading-4 tabular-nums',
                    r.alert
                      ? 'text-amber-700 dark:text-amber-300'
                      : 'text-muted-foreground',
                  )}
                >
                  {clock(r.time)}
                </TimelineTime>
                <div className="relative flex justify-center py-1">
                  <TimelineConnector className="start-[calc(var(--timeline-dot-size)/2-var(--timeline-connector-thickness)/2)] top-[calc(0.25rem+0.5rem)] h-full" />
                  <TimelineDot
                    data-alert={r.alert ? 'true' : 'false'}
                    className={cn(
                      'mt-[3px] border-[1.5px]',
                      r.alert
                        ? 'border-amber-500 bg-amber-500 dark:border-amber-400 dark:bg-amber-400'
                        : 'border-border bg-muted-foreground/60',
                    )}
                  />
                </div>
                <TimelineContent className="flex min-w-0 flex-wrap items-baseline gap-1.5 py-1 leading-4">
                  <Badge
                    variant={r.alert ? 'warning' : 'outline'}
                    className="h-4 px-1.5 text-[10px] font-medium"
                  >
                    {r.source}
                  </Badge>
                  <span className="min-w-0 break-words">{r.label}</span>
                </TimelineContent>
              </TimelineItem>
            ))}
          </Timeline>
        ) : (
          <p className="py-4 text-center text-muted-foreground">
            No events in view
          </p>
        )}
      </div>
    </section>
  )
}
