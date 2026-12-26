import { createContext, useContext, useEffect, useState } from 'react'
import { recoveryFromStats } from './route-recovery'
import { MetricHelp } from './metric-help'
import type { Recovery } from './route-recovery'
import type { Pulse } from '@/features/incidents/model'
import type { SessionEvent, SessionOverview, SessionStats } from '../types'
import { subscribeAuthenticatedSse } from '@/lib/sse-subscriber'
import { fetchJson, resolveGatewayApiBaseUrl } from '@/lib/http-client'

export const LiveTab = createContext(false)
export function useLiveTab(
  load: () => Promise<void>,
  loading: boolean,
  page: number,
  pages: number,
  move: (page: number) => void,
) {
  const active = useContext(LiveTab)
  const [follow, setFollow] = useState(true)
  useEffect(() => {
    if (!active || !follow || loading) return
    if (page < pages) {
      move(pages)
      return
    }
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') void load()
    }, 5000)
    return () => clearInterval(timer)
  }, [active, follow, page, pages, load, loading, move])
  return (n: number) => {
    setFollow(n >= pages)
    move(n)
  }
}

type Metrics = {
  phase: string
  targetKbps: number
  videoKbps: number
  paceKbps: number
  repairs: number
  limited: number
  idrRequests: number
  deliveredKbps?: number | null
  audioJitterMs?: number | null
  lossPercent: number
}
export type LivePoint = {
  time: number
  p: Pulse
  path?: unknown
  state?: string
  pli?: number
  recovery?: Recovery
  rr?: number
  abr?: Metrics
}
type Delta = {
  events: Array<
    SessionEvent & { level?: string; concealmentPct?: string | null }
  >
  stats?: Array<SessionStats>
  now: number
}
export function combineSamples(
  base: Array<LivePoint>,
  fresh: Array<LivePoint>,
  windowMin: number,
) {
  const points = new Map<number, LivePoint>()
  for (const s of [...base, ...fresh])
    if (
      Number.isFinite(s.time) &&
      Array.isArray(s.p.bytes) &&
      s.p.bytes.length === 4
    )
      points.set(s.time, s)
  const sorted = Array.from(points.values()).sort((a, b) => a.time - b.time)
  const end = sorted.at(-1)?.time ?? 0
  return sorted.filter((s) => !windowMin || s.time >= end - windowMin * 60000)
}
export function useLiveSession(o: SessionOverview) {
  const [paused, pause] = useState(false)
  const [visible, show] = useState(
    () =>
      typeof document === 'undefined' || document.visibilityState === 'visible',
  )
  const [interval, change] = useState(1)
  const [minutes, range] = useState(5)
  const [status, update] = useState('Connecting')
  const [frames, setFrames] = useState<Array<LivePoint>>([])
  const [events, setEvents] = useState<Delta['events']>([])
  const [warning, warn] = useState('')
  const [latest, setLatest] = useState<LivePoint>()
  const [follow, reset] = useState(0)
  const minimum = o.liveSeconds ?? 1
  const step = Math.max(interval, minimum)
  const remote = o.liveState === 'remote'
  const enabled = Boolean(o.liveState && !o.endedAt && minimum)
  const active = enabled && visible && !paused
  const id = o.sessionId
  useEffect(() => {
    const sync = () => show(document.visibilityState === 'visible')
    sync()
    document.addEventListener('visibilitychange', sync)
    return () => document.removeEventListener('visibilitychange', sync)
  }, [])
  useEffect(() => {
    if (!active) return
    const base =
      resolveGatewayApiBaseUrl() + '/sessions/' + encodeURIComponent(id)
    let gone = false,
      stop = () => {},
      retry: ReturnType<typeof setTimeout> | undefined,
      wait = 1000
    let last = Date.now(),
      cursor = 0,
      repair = true,
      busy = false
    let abort = new AbortController()
    const changes = async () => {
      if (gone || busy) return
      busy = true
      abort = new AbortController()
      const repairStart = repair
      const history = repairStart || remote
      repair = false
      try {
        const since = repairStart ? 0 : Math.max(0, cursor - 10000)
        const d = await fetchJson<Delta>(
          base + '/changes?since=' + since + '&history=' + Number(history),
          { signal: abort.signal },
        )
        if (abort.signal.aborted) return
        cursor = d.now
        warn(
          d.events.length === 100
            ? 'Recent events only · open Events for history'
            : '',
        )
        setEvents((old) => {
          const byId = new Map(old.map((e) => [e.id, e]))
          for (const e of d.events) byId.set(e.id, e)
          return [...byId.values()]
            .sort((a, b) => Date.parse(a.timestamp) - Date.parse(b.timestamp))
            .slice(-500)
        })
        if (d.stats?.length) {
          const back = d.stats.map((s) => ({
            time: Date.parse(s.timestamp),
            p: s.data?.pulse as Pulse,
            path: s.data?.rtpPath,
            recovery: recoveryFromStats(s),
          }))
          setFrames((old) =>
            combineSamples(
              back.filter(
                (s) => !old.some((v) => Math.abs(v.time - s.time) < 450),
              ),
              old,
              0,
            ).slice(-1800),
          )
        }
      } catch {
        if (!abort.signal.aborted) {
          repair = repairStart
          warn('History sync interrupted')
        }
      } finally {
        busy = false
      }
    }
    const reconnect = () => {
      if (gone || retry) return
      stop()
      update('Reconnecting')
      retry = setTimeout(() => {
        retry = undefined
        connect()
      }, wait)
      wait = Math.min(15000, wait * 2)
    }
    function connect() {
      update('Connecting')
      last = Date.now()
      stop = subscribeAuthenticatedSse<LivePoint>({
        url: base + '/live?interval=' + step,
        eventName: 'media',
        onError: reconnect,
        onEvent: (v) => {
          if (gone || !Number.isFinite(v.time) || !Array.isArray(v.p.bytes))
            return
          if (wait > 1000) repair = true
          last = Date.now()
          wait = 1000
          if (v.path && typeof v.path === 'object')
            v.path = { ...v.path, step: step * 1000 }
          setLatest(v)
          setFrames((old) =>
            [...old.filter((x) => x.time < v.time - 300), v].slice(-1800),
          )
          update('Live')
        },
      })
    }
    if (!remote) connect()
    else update('Remote · database')
    void changes()
    const sync = setInterval(() => {
      if (!remote && Date.now() - last > step * 2000 + 6000) reconnect()
      void changes()
    }, 5000)
    return () => {
      gone = true
      stop()
      abort.abort()
      clearInterval(sync)
      clearTimeout(retry)
    }
  }, [active, id, remote, step])
  const label = paused ? 'Paused' : !visible ? 'Hidden' : status
  const a = latest?.abr
  const quality = events
    .slice()
    .reverse()
    .find(
      (e) =>
        e.category === 'client' &&
        e.concealmentPct != null &&
        Number.isFinite(Number(e.concealmentPct)),
    )
  const bar = enabled ? (
    <div className="rounded-lg border bg-muted/30 p-3 space-y-2 text-xs tabular-nums">
      <div className="flex flex-wrap items-center gap-2">
        <span
          role="status"
          className="inline-flex items-center gap-1.5 font-semibold"
        >
          <span
            className={
              'size-2 rounded-full ' +
              (label === 'Live' ? 'bg-emerald-500' : 'bg-amber-500')
            }
          />
          {label}
        </span>
        <span className="text-muted-foreground mr-auto">
          {frames.length
            ? new Date(frames[frames.length - 1].time).toLocaleTimeString(
                'en-GB',
                { timeZone: 'Asia/Bangkok' },
              ) + ' ICT'
            : 'Waiting for samples'}
        </span>
        {!remote && (
          <select
            className="rounded border bg-background p-1"
            aria-label="Live interval"
            value={step}
            onChange={(e) => change(Number(e.target.value))}
          >
            {Array.from(new Set([minimum, 1, 2, 5, 10]))
              .filter((n) => n >= minimum)
              .map((n) => (
                <option key={n} value={n}>
                  {n} s
                </option>
              ))}
          </select>
        )}
        <select
          className="rounded border bg-background p-1"
          aria-label="Chart window"
          value={minutes}
          onChange={(e) => range(Number(e.target.value))}
        >
          {[1, 5, 15, 30, 0].map((n) => (
            <option key={n} value={n}>
              {n ? n + ' min' : 'All loaded'}
            </option>
          ))}
        </select>
        <button
          type="button"
          className="border bg-background rounded px-2 py-1"
          onClick={() => pause(!paused)}
        >
          {paused ? 'Resume' : 'Pause'}
        </button>
        <button
          type="button"
          className="border bg-background rounded px-2 py-1"
          onClick={() => {
            pause(false)
            reset((v) => v + 1)
          }}
        >
          Follow live
        </button>
      </div>
      {warning && <p className="text-amber-600">{warning}</p>}
      {latest && (
        <div className="flex gap-x-4 gap-y-1 flex-wrap text-muted-foreground">
          <strong>{latest.state}</strong>
          <span>
            PLI {latest.pli}
            <MetricHelp name="PLI" />
          </span>
          <span>
            Client audio concealment{' '}
            {quality
              ? Number(quality.concealmentPct).toFixed(2) +
                '% · ' +
                new Date(quality.timestamp).toLocaleTimeString('en-GB', {
                  timeZone: 'Asia/Bangkok',
                })
              : '—'}
            <MetricHelp name="Client audio concealment" />
          </span>
          <span>
            RTCP RR {latest.rr}
            <MetricHelp name="RTCP RR" />
          </span>
          {a && (
            <>
              <strong>
                ABR · {a.phase}
                <MetricHelp name="ABR" />
              </strong>
              <span>
                REMB {a.targetKbps || '—'} kbps
                <MetricHelp name="REMB" />
              </span>
              <span>
                Pacer {a.paceKbps || '—'} kbps
                <MetricHelp name="Pacer" />
              </span>
              <span>
                Delivered {a.deliveredKbps ?? '—'} kbps
                <MetricHelp name="Delivered" />
              </span>
              <span>
                RTX {a.repairs}
                <MetricHelp name="RTX" />
              </span>
              <span>
                Limited {a.limited}
                <MetricHelp name="Limited" />
              </span>
              <span>
                IDR {a.idrRequests}
                <MetricHelp name="IDR" />
              </span>
              <span>
                Audio jitter {a.audioJitterMs ?? '—'} ms
                <MetricHelp name="Audio jitter" />
              </span>
            </>
          )}
        </div>
      )}
      <p className="text-muted-foreground">
        Latest feedback · Queue maxima accumulate until the next stored sample.
        Live points are temporary.
      </p>
    </div>
  ) : null
  return { frames, events, minutes, enabled, bar, follow }
}
