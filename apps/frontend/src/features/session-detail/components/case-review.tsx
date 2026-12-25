import { useEffect, useMemo, useState } from 'react'
import {
  CartesianGrid,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { fetchClientDiagnosticSessionEvents } from '@/features/client-diagnostics/services/client-diagnostics-api'
import { issues, results, timing, type Pulse } from '@/features/incidents/model'
import type { SessionOverview, SessionStats } from '../types'
import {
  fetchSessionEvents,
  fetchSessionStats,
} from '../services/session-detail-api'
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

type Entry = { time: number; source: string; label: string; alert: boolean }
type Sample = { time: number; p: Pulse }
type EvidenceSet = {
  rows: Entry[]
  samples: Sample[]
  coverage: string[]
  partial: boolean
  clientCount: number
  clientVersion?: string
}
const clock = (value: number) =>
  new Date(value).toLocaleTimeString('en-GB', {
    timeZone: 'Asia/Bangkok',
    hour12: false,
  })
function sample(row: SessionStats): Sample[] {
  const p = row.data?.pulse as Pulse | undefined
  return p &&
    Array.isArray(p.bytes) &&
    p.bytes.length === 4 &&
    p.bytes.every(Number.isFinite)
    ? [{ time: Date.parse(row.timestamp), p }]
    : []
}

export function bitrate(samples: Sample[], unit: BitrateUnit = 'kbps') {
  return samples.map(({ time, p }, i) => {
    const prev = samples[i - 1]
    const rate = (k: number) => {
      if (!prev) return null
      const dt = time - prev.time
      const delta = p.bytes[k] - prev.p.bytes[k]
      if (dt <= 0 || dt > 60000 || delta < 0) return null
      const kbps = Math.round((delta * 80) / dt) / 10
      return convertBitrate(kbps, unit)
    }
    return {
      time,
      rtt: p.rtt,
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
    ) => Promise<{ items: T[]; total: number }>,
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
  const rows: Entry[] = []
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
  const [info, setInfo] = useState<EvidenceSet>()
  const [reload, setReload] = useState(0)
  const [limit, setLimit] = useState(1)
  const [filter, setFilter] = useState('all')
  const [chart, setChart] = useState('audio')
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
  const rows = [...milestones, ...(info?.rows ?? [])].sort(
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
  const chartData = useMemo(
    () => bitrate(info?.samples ?? [], unit),
    [info?.samples, unit],
  )
  const chartTitle =
    chart === 'rtt' ? 'ICE RTT · ms' : `RTP bitrate · ${bitrateUnitLabel(unit)}`

  const renderLineChart = () => (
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
        <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" />
        <XAxis
          dataKey="time"
          tickFormatter={clock}
          tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
          stroke="var(--border)"
          minTickGap={32}
        />
        <YAxis
          width={unit === 'mbps' && chart !== 'rtt' ? 54 : 46}
          tick={{ fontSize: 10, fill: 'var(--muted-foreground)' }}
          stroke="var(--border)"
        />
        <Tooltip
          cursor={{
            stroke: 'var(--muted-foreground)',
            strokeDasharray: '3 3',
            strokeOpacity: 0.5,
          }}
          content={
            <ChartTooltipContent
              labelFormatter={(v) => clock(Number(v))}
              valueFormatter={(value) =>
                chart === 'rtt'
                  ? `${value} ms`
                  : formatBitrateValue(value, unit)
              }
            />
          }
        />
        {chart === 'rtt' ? (
          <Line
            dataKey="rtt"
            name="ICE RTT"
            stroke="#0284c7"
            isAnimationActive={false}
          />
        ) : (
          <>
            <Line
              dataKey={video ? 'videoDown' : 'down'}
              name="down"
              stroke="#0284c7"
              dot={false}
              isAnimationActive={false}
            />
            <Line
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
        onChange={(ev) => setChart(ev.target.value)}
      >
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
      {(info?.samples.length ?? 0) > 1 ? (
        <>
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
            <strong>
              {chartTitle} ·{' '}
              <span className="text-sky-600 dark:text-sky-400">↓ to app</span> /{' '}
              <span className="text-amber-600 dark:text-amber-400">
                ↑ to SIP
              </span>
            </strong>
            <div className="flex flex-wrap items-center gap-2">
              {chartControls}
              <ExpandChartButton
                onClick={() => setChartFullscreen(true)}
                label="Expand call analysis chart to fullscreen"
              />
            </div>
          </div>
          <div className="h-36">{renderLineChart()}</div>
          <FullscreenChartDialog
            open={chartFullscreen}
            onOpenChange={setChartFullscreen}
            title={chartTitle}
            description={
              <span>
                <span className="text-sky-600 dark:text-sky-400">
                  ↓ to app (down)
                </span>{' '}
                /{' '}
                <span className="text-amber-600 dark:text-amber-400">
                  ↑ to SIP (up)
                </span>
                {' · Bangkok time · click any point to focus timeline'}
              </span>
            }
            controls={chartControls}
          >
            {renderLineChart()}
          </FullscreenChartDialog>
        </>
      ) : (
        <p className="text-xs text-muted-foreground">
          Bitrate requires two comparable RTP samples.
        </p>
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
      <div className="max-h-52 overflow-auto text-xs">
        {filtered.map((r, i) => (
          <div
            key={i}
            className={
              'grid grid-cols-[60px_76px_1fr] gap-2 border-t py-1.5 ' +
              (r.alert ? 'text-amber-700 dark:text-amber-300' : '')
            }
          >
            <time>{clock(r.time)}</time>
            <b className="truncate">{r.source}</b>
            <span className="break-words">{r.label}</span>
          </div>
        ))}
        {!filtered.length && 'No events in view'}
      </div>
    </section>
  )
}
