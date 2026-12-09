import {
  RiArrowDownSLine,
  RiArrowUpSLine,
  RiPauseLine,
  RiPlayLine,
  RiPulseLine,
} from '@remixicon/react'
import { useEffect, useRef, useState } from 'react'

import type { SessionLiveDiagnostics } from '@/features/active-sessions/types'
import { fetchSessionLiveDiagnostics } from '@/features/active-sessions/services/active-sessions-api'
import { cn } from '@/lib/utils'

const POLL_INTERVAL_MS = 1_000
const MAX_SPARKLINE_POINTS = 30

export interface LiveRates {
  videoInKbps: number | null
  videoOutKbps: number | null
  audioInKbps: number | null
  audioOutKbps: number | null
  fpsIn: number | null
  fpsOut: number | null
}

export type HealthStatus = 'pass' | 'warn' | 'fail' | 'idle'

export interface LiveHealth {
  receive: HealthStatus
  send: HealthStatus
  fps: HealthStatus
}

export function computeLiveRates(
  prev: SessionLiveDiagnostics | null,
  curr: SessionLiveDiagnostics,
): LiveRates {
  if (!prev) {
    return {
      videoInKbps: null,
      videoOutKbps: null,
      audioInKbps: null,
      audioOutKbps: null,
      fpsIn: null,
      fpsOut: null,
    }
  }
  const dtSec = (curr.sampledAtMs - prev.sampledAtMs) / 1000
  if (dtSec < 0.2) {
    return {
      videoInKbps: null,
      videoOutKbps: null,
      audioInKbps: null,
      audioOutKbps: null,
      fpsIn: null,
      fpsOut: null,
    }
  }
  const kbps = (prevBytes: number, currBytes: number) => {
    const delta = currBytes - prevBytes
    if (delta < 0) return 0
    return Math.round(((delta * 8) / 1000 / dtSec) * 10) / 10
  }
  const fps = (prevFrames = 0, currFrames = 0) => {
    const delta = currFrames - prevFrames
    if (delta < 0) return 0
    return Math.round((delta / dtSec) * 10) / 10
  }
  return {
    videoInKbps: kbps(prev.videoIn.bytes, curr.videoIn.bytes),
    videoOutKbps: kbps(prev.videoOut.bytes, curr.videoOut.bytes),
    audioInKbps: kbps(prev.audioIn.bytes, curr.audioIn.bytes),
    audioOutKbps: kbps(prev.audioOut.bytes, curr.audioOut.bytes),
    fpsIn: fps(prev.videoIn.frames, curr.videoIn.frames),
    fpsOut: fps(prev.videoOut.frames, curr.videoOut.frames),
  }
}

export function evaluateLiveHealth(
  diag: SessionLiveDiagnostics,
  rates: LiveRates,
): LiveHealth {
  const hasVideo = Boolean(
    diag.videoCodec || diag.videoIn.packets > 0 || diag.videoOut.packets > 0,
  )
  const inActive = diag.videoIn.receiving || diag.audioIn.receiving
  const outActive = diag.videoOut.receiving || diag.audioOut.receiving

  const receive: HealthStatus = !inActive
    ? diag.state === 'active'
      ? 'fail'
      : 'idle'
    : diag.videoIn.jitterMs > 80
      ? 'warn'
      : 'pass'

  const send: HealthStatus = !outActive
    ? diag.state === 'active'
      ? 'fail'
      : 'idle'
    : diag.videoOut.jitterMs > 80
      ? 'warn'
      : 'pass'

  let fps: HealthStatus = 'idle'
  if (hasVideo) {
    const minFps =
      rates.fpsIn !== null && rates.fpsOut !== null
        ? Math.min(rates.fpsIn, rates.fpsOut)
        : (rates.fpsIn ?? rates.fpsOut)
    if (minFps === null) {
      fps = 'idle'
    } else if (minFps >= 15) {
      fps = 'pass'
    } else if (minFps >= 5) {
      fps = 'warn'
    } else {
      fps = 'fail'
    }
  }

  return { receive, send, fps }
}

function formatKbps(value: number | null): string {
  if (value === null) return '—'
  return `${value.toFixed(1)} kbps`
}

function formatFps(value: number | null): string {
  if (value === null) return '—'
  return `${value.toFixed(1)} fps`
}

function formatResolution(width?: number, height?: number): string {
  if (!width || !height) return '—'
  return `${width}×${height}`
}

function formatShortTime(iso?: string): string {
  if (!iso) return '—'
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return '—'
  return date.toLocaleTimeString('en-GB', { hour12: false })
}

function formatCount(value: number): string {
  return value.toLocaleString('en-US')
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`
}

const HEALTH_PILL_STYLE: Record<HealthStatus, string> = {
  pass: 'border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300',
  warn: 'border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300',
  fail: 'border-rose-500/40 bg-rose-500/10 text-rose-700 dark:text-rose-300',
  idle: 'border-border bg-muted/60 text-muted-foreground',
}

const HEALTH_LABEL: Record<HealthStatus, string> = {
  pass: 'Pass',
  warn: 'Warn',
  fail: 'Low',
  idle: '—',
}

function HealthPill({
  label,
  status,
}: {
  label: string
  status: HealthStatus
}) {
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium whitespace-nowrap',
        HEALTH_PILL_STYLE[status],
      )}
    >
      <span className="opacity-75">{label}</span>
      <span className="font-semibold">{HEALTH_LABEL[status]}</span>
    </span>
  )
}

function Sparkline({
  values,
  strokeClass,
  label,
}: {
  values: Array<number>
  strokeClass: string
  label: string
}) {
  const width = 64
  const height = 18
  if (values.length < 2) {
    return (
      <svg
        width={width}
        height={height}
        viewBox={`0 0 ${width} ${height}`}
        className="shrink-0 opacity-40"
        aria-label={label}
      >
        <line
          x1={0}
          y1={height - 2}
          x2={width}
          y2={height - 2}
          className={cn('stroke-current', strokeClass)}
          strokeWidth={1.5}
          strokeDasharray="2 2"
        />
      </svg>
    )
  }
  const max = Math.max(...values, 1)
  const step = width / Math.max(values.length - 1, 1)
  const points = values
    .map((v, i) => {
      const x = i * step
      const y = height - 2 - (v / max) * (height - 4)
      return `${x.toFixed(1)},${y.toFixed(1)}`
    })
    .join(' ')

  return (
    <svg
      width={width}
      height={height}
      viewBox={`0 0 ${width} ${height}`}
      className="shrink-0"
      aria-label={label}
    >
      <polyline
        fill="none"
        points={points}
        className={cn('stroke-current', strokeClass)}
        strokeWidth={1.75}
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  )
}

function DetailRow({
  label,
  value,
  mono = true,
}: {
  label: string
  value: string
  mono?: boolean
}) {
  return (
    <div className="flex items-baseline justify-between gap-2 text-xs">
      <span className="shrink-0 text-muted-foreground">{label}</span>
      <span
        className={cn(
          'truncate text-right text-foreground',
          mono && 'font-mono tabular-nums',
        )}
        title={value}
      >
        {value}
      </span>
    </div>
  )
}

function DetailGroup({
  title,
  children,
}: {
  title: string
  children: React.ReactNode
}) {
  return (
    <div className="flex min-w-0 flex-col gap-1 rounded-lg border bg-background/70 px-3 py-2">
      <p className="text-[11px] font-semibold tracking-wide text-muted-foreground uppercase">
        {title}
      </p>
      <div className="flex flex-col gap-0.5">{children}</div>
    </div>
  )
}

export function LiveToggleButton({
  active,
  onClick,
}: {
  active: boolean
  onClick: () => void
}) {
  return (
    <button
      type="button"
      aria-pressed={active}
      onClick={onClick}
      data-live-metrics-toggle={active ? 'on' : 'off'}
      className={cn(
        'inline-flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-xs font-semibold whitespace-nowrap transition-colors',
        'focus-visible:ring-2 focus-visible:ring-ring/50 focus-visible:outline-none',
        active
          ? 'border-emerald-500/50 bg-emerald-500/15 text-emerald-700 hover:bg-emerald-500/20 dark:text-emerald-300'
          : 'border-border bg-background text-muted-foreground hover:border-foreground/30 hover:text-foreground',
      )}
      title={active ? 'Hide live telemetry' : 'Show real-time media telemetry'}
    >
      {active ? (
        <span className="relative flex size-2 shrink-0" aria-hidden>
          <span className="absolute inline-flex size-full animate-ping rounded-full bg-emerald-500 opacity-60 motion-reduce:animate-none" />
          <span className="relative inline-flex size-2 rounded-full bg-emerald-500" />
        </span>
      ) : (
        <RiPulseLine className="size-3.5" aria-hidden />
      )}
      Live
    </button>
  )
}

export function CallLiveMetricsPanel({
  sessionId,
  enabled,
}: {
  sessionId: string
  enabled: boolean
}) {
  const [diag, setDiag] = useState<SessionLiveDiagnostics | null>(null)
  const [rates, setRates] = useState<LiveRates>({
    videoInKbps: null,
    videoOutKbps: null,
    audioInKbps: null,
    audioOutKbps: null,
    fpsIn: null,
    fpsOut: null,
  })
  const [inHistory, setInHistory] = useState<Array<number>>([])
  const [outHistory, setOutHistory] = useState<Array<number>>([])
  const [paused, setPaused] = useState(false)
  const [expanded, setExpanded] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const prevRef = useRef<SessionLiveDiagnostics | null>(null)

  useEffect(() => {
    if (!enabled) {
      prevRef.current = null
      return
    }
    if (paused) return

    let cancelled = false
    let inFlight = false

    const poll = async () => {
      if (cancelled || inFlight) return
      if (
        typeof document !== 'undefined' &&
        document.visibilityState === 'hidden'
      ) {
        return
      }
      inFlight = true
      try {
        const next = await fetchSessionLiveDiagnostics(sessionId)
        if (cancelled) return
        const computed = computeLiveRates(prevRef.current, next)
        prevRef.current = next
        setDiag(next)
        setRates(computed)
        setError(null)
        const totalIn =
          computed.videoInKbps !== null || computed.audioInKbps !== null
            ? (computed.videoInKbps ?? 0) + (computed.audioInKbps ?? 0)
            : null
        const totalOut =
          computed.videoOutKbps !== null || computed.audioOutKbps !== null
            ? (computed.videoOutKbps ?? 0) + (computed.audioOutKbps ?? 0)
            : null
        if (totalIn !== null) {
          setInHistory((hist) =>
            [...hist, totalIn].slice(-MAX_SPARKLINE_POINTS),
          )
        }
        if (totalOut !== null) {
          setOutHistory((hist) =>
            [...hist, totalOut].slice(-MAX_SPARKLINE_POINTS),
          )
        }
      } catch (err) {
        if (cancelled) return
        setError(
          err instanceof Error ? err.message : 'Failed to load diagnostics',
        )
      } finally {
        inFlight = false
      }
    }

    void poll()
    const timer = setInterval(() => void poll(), POLL_INTERVAL_MS)
    const onVisibility = () => {
      if (document.visibilityState === 'visible') void poll()
    }
    document.addEventListener('visibilitychange', onVisibility)

    return () => {
      cancelled = true
      clearInterval(timer)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [sessionId, enabled, paused])

  if (!enabled) return null

  const health = diag ? evaluateLiveHealth(diag, rates) : null
  const hasVideo = Boolean(
    diag &&
      (diag.videoCodec ||
        diag.videoIn.packets > 0 ||
        diag.videoOut.packets > 0),
  )
  const displayInKbps = hasVideo ? rates.videoInKbps : rates.audioInKbps
  const displayOutKbps = hasVideo ? rates.videoOutKbps : rates.audioOutKbps

  const routeLabel =
    diag?.transport.route === 'relay'
      ? 'TURN'
      : diag?.transport.route === 'direct'
        ? 'Direct'
        : '—'
  const routeTone =
    diag?.transport.route === 'relay'
      ? 'border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300'
      : diag?.transport.route === 'direct'
        ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
        : 'border-border bg-muted/60 text-muted-foreground'

  const candidatePair =
    diag?.transport.localCandidateType || diag?.transport.remoteCandidateType
      ? `${diag.transport.localCandidateType ?? '?'} ↔ ${diag.transport.remoteCandidateType ?? '?'}`
      : '—'

  return (
    <div
      className="mt-2 flex flex-col gap-2 rounded-lg border bg-muted/35 p-2.5 text-xs"
      data-live-metrics-panel={sessionId}
    >
      {/* Level 1: Compact Real-time Live Ticker Strip */}
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
          {/* Controls: LIVE status + Pause */}
          <div className="flex items-center gap-1.5">
            <span
              className={cn(
                'inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[10px] font-bold tracking-wider uppercase',
                paused
                  ? 'bg-amber-500/15 text-amber-700 dark:text-amber-300'
                  : 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300',
              )}
            >
              <span
                className={cn(
                  'size-1.5 rounded-full',
                  paused ? 'bg-amber-500' : 'animate-pulse bg-emerald-500',
                )}
              />
              {paused ? 'Paused' : 'Live 1s'}
            </span>
            <button
              type="button"
              onClick={() => setPaused((p) => !p)}
              className="inline-flex size-6 items-center justify-center rounded border bg-background text-muted-foreground hover:text-foreground"
              aria-label={paused ? 'Resume live updates' : 'Pause live updates'}
              title={paused ? 'Resume live updates' : 'Pause live updates'}
            >
              {paused ? (
                <RiPlayLine className="size-3.5" aria-hidden />
              ) : (
                <RiPauseLine className="size-3.5" aria-hidden />
              )}
            </button>
          </div>

          {error && !diag ? (
            <span className="text-rose-600 dark:text-rose-400">{error}</span>
          ) : !diag ? (
            <span className="text-muted-foreground">Sampling media…</span>
          ) : (
            <>
              {/* Inbound (SIP -> Client) */}
              <div
                className="flex items-center gap-2"
                title="Inbound to client (SIP → WebRTC)"
              >
                <span className="font-semibold text-sky-700 dark:text-sky-300">
                  ↓ IN
                </span>
                <span className="font-mono font-semibold tabular-nums">
                  {formatKbps(displayInKbps)}
                </span>
                {hasVideo ? (
                  <>
                    <span className="font-mono text-muted-foreground tabular-nums">
                      {formatFps(rates.fpsIn)}
                    </span>
                    <span className="font-mono text-muted-foreground tabular-nums">
                      {formatResolution(diag.videoIn.width, diag.videoIn.height)}
                    </span>
                  </>
                ) : (
                  <span className="text-muted-foreground">audio</span>
                )}
                <Sparkline
                  values={inHistory}
                  strokeClass="text-sky-500"
                  label="Inbound bitrate trend"
                />
              </div>

              {/* Outbound (Client -> SIP) */}
              <div
                className="flex items-center gap-2"
                title="Outbound from client (WebRTC → SIP)"
              >
                <span className="font-semibold text-indigo-700 dark:text-indigo-300">
                  ↑ OUT
                </span>
                <span className="font-mono font-semibold tabular-nums">
                  {formatKbps(displayOutKbps)}
                </span>
                {hasVideo ? (
                  <>
                    <span className="font-mono text-muted-foreground tabular-nums">
                      {formatFps(rates.fpsOut)}
                    </span>
                    <span className="font-mono text-muted-foreground tabular-nums">
                      {formatResolution(
                        diag.videoOut.width,
                        diag.videoOut.height,
                      )}
                    </span>
                  </>
                ) : (
                  <span className="text-muted-foreground">audio</span>
                )}
                <Sparkline
                  values={outHistory}
                  strokeClass="text-indigo-500"
                  label="Outbound bitrate trend"
                />
              </div>

              {/* Route + Loss/Jitter */}
              <div className="flex flex-wrap items-center gap-2">
                <span
                  className={cn(
                    'inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-semibold',
                    routeTone,
                  )}
                  title={`ICE candidates: ${candidatePair}`}
                >
                  {routeLabel}
                  {diag.transport.rttMs !== undefined ? (
                    <span className="font-mono font-normal opacity-80 tabular-nums">
                      · {diag.transport.rttMs} ms
                    </span>
                  ) : null}
                </span>
                <span className="font-mono text-muted-foreground tabular-nums">
                  Loss {diag.videoIn.lost}/{diag.videoOut.lost} · Jitter{' '}
                  {diag.videoIn.jitterMs}/{diag.videoOut.jitterMs} ms
                </span>
              </div>

              {/* Health pills */}
              {health ? (
                <div className="flex items-center gap-1">
                  <HealthPill label="RX" status={health.receive} />
                  <HealthPill label="TX" status={health.send} />
                  {hasVideo ? <HealthPill label="FPS" status={health.fps} /> : null}
                </div>
              ) : null}
            </>
          )}
        </div>

        {/* Details toggle */}
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          aria-expanded={expanded}
          className="inline-flex items-center gap-1 rounded border bg-background px-2 py-0.5 text-[11px] font-medium text-muted-foreground hover:text-foreground"
        >
          Details
          {expanded ? (
            <RiArrowUpSLine className="size-3.5" aria-hidden />
          ) : (
            <RiArrowDownSLine className="size-3.5" aria-hidden />
          )}
        </button>
      </div>

      {/* Level 2: Expanded 4-group Details */}
      {expanded && diag ? (
        <div className="grid grid-cols-1 gap-2 border-t pt-2 sm:grid-cols-2 xl:grid-cols-4">
          <DetailGroup title="Session">
            <DetailRow label="Call ID" value={diag.sessionId} />
            <DetailRow label="SIP Call-ID" value={diag.sipCallId || '—'} />
            <DetailRow label="Direction" value={diag.direction || '—'} mono={false} />
            <DetailRow label="Destination" value={diag.to || '—'} />
            <DetailRow label="Lifecycle" value={diag.state || '—'} mono={false} />
            <DetailRow label="Call start" value={formatShortTime(diag.createdAt)} />
            <DetailRow label="Media start" value={formatShortTime(diag.answeredAt)} />
            <DetailRow
              label="SIP RTP ports"
              value={
                diag.transport.rtpAudioPort || diag.transport.rtpVideoPort
                  ? `A:${diag.transport.rtpAudioPort ?? '—'} V:${diag.transport.rtpVideoPort ?? '—'}`
                  : '—'
              }
            />
          </DetailGroup>

          <DetailGroup title="Video & Audio">
            <DetailRow label="Video codec" value={diag.videoCodec || '—'} />
            <DetailRow label="Audio codec" value={diag.audioCodec || '—'} />
            <DetailRow
              label="Observed inbound"
              value={formatResolution(diag.videoIn.width, diag.videoIn.height)}
            />
            <DetailRow
              label="Observed outbound"
              value={formatResolution(diag.videoOut.width, diag.videoOut.height)}
            />
            <DetailRow
              label="Audio bitrate in/out"
              value={`${formatKbps(rates.audioInKbps)} / ${formatKbps(rates.audioOutKbps)}`}
            />
            <DetailRow
              label="PLI sent / resp"
              value={`${diag.pliSent} / ${diag.pliResponse}`}
            />
            <DetailRow label="Last PLI" value={formatShortTime(diag.lastPliSentAt)} />
            <DetailRow
              label="Last keyframe"
              value={formatShortTime(diag.lastKeyframeAt)}
            />
          </DetailGroup>

          <DetailGroup title="RTP / RTCP">
            <DetailRow
              label="Video in pkts"
              value={`${formatCount(diag.videoIn.packets)} (${formatBytes(diag.videoIn.bytes)})`}
            />
            <DetailRow label="Video in lost" value={formatCount(diag.videoIn.lost)} />
            <DetailRow
              label="Video out pkts"
              value={`${formatCount(diag.videoOut.packets)} (${formatBytes(diag.videoOut.bytes)})`}
            />
            <DetailRow label="Video out lost" value={formatCount(diag.videoOut.lost)} />
            <DetailRow label="Jitter in" value={`${diag.videoIn.jitterMs} ms`} />
            <DetailRow label="Jitter out" value={`${diag.videoOut.jitterMs} ms`} />
            <DetailRow
              label="Audio pkts in/out"
              value={`${formatCount(diag.audioIn.packets)} / ${formatCount(diag.audioOut.packets)}`}
            />
            <DetailRow
              label="RTCP V(RR/SR) A(RR/SR)"
              value={`${diag.videoRtcpRr}/${diag.videoRtcpSr} · ${diag.audioRtcpRr}/${diag.audioRtcpSr}`}
            />
          </DetailGroup>

          <DetailGroup title="Transport & Recovery">
            <DetailRow label="Connection" value={diag.transport.connectionState} />
            <DetailRow label="ICE connection" value={diag.transport.iceConnectionState} />
            <DetailRow label="ICE gathering" value={diag.transport.iceGatheringState} />
            <DetailRow
              label="TURN configured"
              value={diag.transport.turnConfigured ? 'Yes' : 'No'}
              mono={false}
            />
            <DetailRow label="Observed route" value={diag.transport.route} />
            <DetailRow
              label="Local candidate"
              value={
                diag.transport.localCandidateType
                  ? `${diag.transport.localCandidateType}${diag.transport.localProtocol ? ` (${diag.transport.localProtocol})` : ''}`
                  : '—'
              }
            />
            <DetailRow
              label="Remote candidate"
              value={
                diag.transport.remoteCandidateType
                  ? `${diag.transport.remoteCandidateType}${diag.transport.remoteProtocol ? ` (${diag.transport.remoteProtocol})` : ''}`
                  : '—'
              }
            />
            <DetailRow
              label="Recovery / Gate"
              value={`${diag.videoRecoveryActive ? 'active' : 'idle'} · gate ${diag.switchVideoGateActive ? 'on' : 'off'}`}
              mono={false}
            />
          </DetailGroup>
        </div>
      ) : null}
    </div>
  )
}
