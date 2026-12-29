import { useMemo } from 'react'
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
import { isPath } from './rtp-path'
import { MetricHelp } from './metric-help'
import { validBridge } from './media-evidence'
import { validDetails } from './playout-data'
import type { Bridge } from './media-evidence'
import type { FlowDetails, Reserve } from './playout-data'
import type { PathSample } from './rtp-path'

type OpusClock = {
  packets: number
  secondGapMs?: number
  firstMs: number
  peakGapMs: number
  gapAtMs: number
  peakStepMs: number
  fastPackets: number
  gaps: number
}

export type QueueSample = FlowDetails & {
  state?: 'direct' | 'unknown' | 'waiting-video' | 'switching' | 'agent-live'
  evidence?: string
  sourceChange?: string
  peerView?: boolean
  answerMs?: number
  idrReadyMs?: number
  deliveredMs?: number
  lastPromptMs?: number
  lastPromptRtpMs?: number
  promptFrames?: number
  audioPaced?: number
  rejectedAUs?: number
  cameraRequests?: number
  incompleteIDR?: number
  cameraAssemblyMs?: number
  cameraTimeouts?: number
  promptPackets?: number
  promptMarkers?: number
  promptLongestGapMs?: number
  cameraDuplicates?: number
  cameraReordered?: number
  deferredRequests?: number
  firstRequestMs?: number
  firstCameraIdrMs?: number
  nextCameraIdrMs?: number
  audioTiming?: {
    bridge?: Bridge
    in: OpusClock
    out: OpusClock
    leadMs: number
    peakPackets: number
    reserve?: Reserve
  }
  firstMs: number
  clockChecked?: boolean
  correctedHz?: number
  earlyMs?: number
  lateMs?: number
  agentMs?: number
  waitingBytes: number
  agentBytes: number
}
type Point = { time: number; waiting: number | null; agent: number | null }
const count = (x: unknown): x is number =>
  typeof x === 'number' && Number.isSafeInteger(x) && x >= 0
function validClock(v: OpusClock | undefined) {
  return (
    !!v &&
    (v.secondGapMs === undefined || count(v.secondGapMs)) &&
    [
      v.packets,
      v.firstMs,
      v.peakGapMs,
      v.gapAtMs,
      v.peakStepMs,
      v.fastPackets,
      v.gaps,
    ].every(count)
  )
}
export function parseQueue(raw: unknown): QueueSample | undefined {
  if (!raw || typeof raw !== 'object') return
  const v = raw as Partial<QueueSample>
  if (
    !validDetails(v, v.audioTiming?.reserve) ||
    !count(v.firstMs) ||
    (!v.firstMs && !v.state) ||
    !count(v.waitingBytes) ||
    !count(v.agentBytes)
  )
    return
  if (v.agentMs != null && (!count(v.agentMs) || v.agentMs < v.firstMs)) return
  if (
    (v.state != null &&
      ![
        'direct',
        'unknown',
        'waiting-video',
        'switching',
        'agent-live',
      ].includes(v.state)) ||
    (v.peerView != null && typeof v.peerView !== 'boolean') ||
    (v.evidence != null && typeof v.evidence !== 'string') ||
    (v.sourceChange != null && typeof v.sourceChange !== 'string') ||
    [
      v.answerMs,
      v.idrReadyMs,
      v.deliveredMs,
      v.lastPromptMs,
      v.lastPromptRtpMs,
      v.promptFrames,
      v.audioPaced,
      v.rejectedAUs,
      v.cameraRequests,
      v.incompleteIDR,
      v.cameraAssemblyMs,
      v.cameraTimeouts,
      v.promptPackets,
      v.promptMarkers,
      v.promptLongestGapMs,
      v.cameraDuplicates,
      v.cameraReordered,
      v.deferredRequests,
      v.firstRequestMs,
      v.firstCameraIdrMs,
      v.nextCameraIdrMs,
    ].some((x) => x != null && !count(x)) ||
    (v.audioTiming != null &&
      (!validBridge(v.audioTiming.bridge) ||
        !validClock(v.audioTiming.in) ||
        !validClock(v.audioTiming.out) ||
        !count(v.audioTiming.leadMs) ||
        !count(v.audioTiming.peakPackets))) ||
    (v.idrReadyMs != null && (!v.agentMs || v.idrReadyMs < v.agentMs)) ||
    (v.deliveredMs != null &&
      (!v.idrReadyMs || v.deliveredMs < v.idrReadyMs)) ||
    (v.state === 'agent-live' && !v.deliveredMs)
  )
    return
  if (
    (v.clockChecked != null && typeof v.clockChecked !== 'boolean') ||
    (v.correctedHz != null && ![1000, 8000].includes(v.correctedHz)) ||
    (v.earlyMs != null && !count(v.earlyMs)) ||
    (v.lateMs != null && !count(v.lateMs))
  )
    return
  return v as QueueSample
}

// Split a sample that straddles the transfer at the actual SIP source
// transition. Never attribute all bytes in a 5s bucket to one participant.
export function queueSeries(samples: ReadonlyArray<PathSample>) {
  let prev: { time: number; q: QueueSample; step: number } | undefined
  const rows: Array<Point> = []
  for (const sample of samples) {
    if (!Number.isFinite(sample.time) || !isPath(sample.path)) continue
    const q = parseQueue(sample.path.queueVideo)
    if (
      !q ||
      !q.firstMs ||
      q.peerView ||
      q.state === 'direct' ||
      q.state === 'unknown' ||
      q.firstMs > sample.time ||
      sample.path.step <= 0
    )
      continue
    const time = sample.time,
      step = sample.path.step
    if (prev && time <= prev.time) continue
    const start = prev?.time ?? q.firstMs
    const reset = prev && prev.q.firstMs !== q.firstMs
    const gap =
      reset ||
      time - start > 1.6 * Math.max(prev?.step ?? 0, step) ||
      q.waitingBytes < (prev?.q.waitingBytes ?? 0) ||
      q.agentBytes < (prev?.q.agentBytes ?? 0)
    if (gap) {
      rows.push({ time, waiting: null, agent: null })
    } else {
      const transition = q.agentMs ?? Infinity
      const stop = Math.min(time, transition)
      if (start < stop && stop - start >= 80) {
        const waiting =
          (8 * (q.waitingBytes - (prev?.q.waitingBytes ?? 0))) / (stop - start)
        if (rows.length === 0) rows.push({ time: start, waiting, agent: null })
        rows.push({ time: stop, waiting, agent: null })
      }
      if (time > transition && time - Math.max(transition, start) >= 80) {
        const agent =
          (8 * (q.agentBytes - (prev?.q.agentBytes ?? 0))) /
          (time - Math.max(transition, start))
        const last = rows.at(-1)
        if (last?.time === transition) last.agent = agent
        else if (transition >= start)
          rows.push({ time: transition, waiting: null, agent })
        rows.push({ time, waiting: null, agent })
      }
    }
    prev = { time, q, step }
  }
  if (!prev || !rows.length) return
  return { rows, last: prev.q }
}
const at = (x: number) =>
  new Date(x).toLocaleTimeString('en-GB', {
    hour12: false,
    timeZone: 'Asia/Bangkok',
  })
export function QueueVideoChart({
  samples,
}: {
  samples: ReadonlyArray<PathSample>
}) {
  const data = useMemo(() => queueSeries(samples), [samples])
  if (!data) return null
  const { rows, last } = data
  const wait = rows
    .slice()
    .reverse()
    .find((p) => p.waiting != null)?.waiting
  const live = rows
    .slice()
    .reverse()
    .find((p) => p.agent != null)?.agent
  return (
    <section
      aria-label="Waiting and agent video bitrate"
      className="min-w-0 rounded-lg border p-3"
    >
      <div className="flex flex-wrap items-center gap-2">
        <strong>Waiting video / Agent video</strong>
        <MetricHelp name="Waiting video / Agent video" />
        <span className="text-muted-foreground">SIP ingress · kbps</span>
        {last.agentMs != null && (
          <span className="ml-auto tabular-nums">
            New RTP source at {at(last.agentMs)} ·{' '}
            {((last.agentMs - last.firstMs) / 1000).toFixed(2)} s after first
            packet
          </span>
        )}
      </div>
      <div className="my-2 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs tabular-nums">
        <span className="text-violet-600 dark:text-violet-400">
          ━ Waiting {wait == null ? '—' : Math.round(wait)}
        </span>
        <span className="text-emerald-700 dark:text-emerald-400">
          ┅ Agent {live == null ? '—' : Math.round(live)}
        </span>
        <span className="text-muted-foreground">
          {last.state
            ? 'Source change at Gateway ingress'
            : 'Source change estimated from RTP'}
        </span>
      </div>
      {last.clockChecked && (
        <div className="mb-2 flex flex-wrap items-center gap-2 text-xs tabular-nums">
          <span className="inline-flex items-center gap-1">
            Prompt timing <MetricHelp name="Prompt timing" />
          </span>
          {last.correctedHz && (
            <span>
              Adjusted {last.correctedHz.toLocaleString('en-US')} → 90,000
              ticks/s
            </span>
          )}
          {last.earlyMs && (
            <span>Early by up to {last.earlyMs} ms · paced</span>
          )}
          {last.lateMs && (
            <span className="font-medium text-amber-800 dark:text-amber-300">
              Late by up to {last.lateMs} ms · check PBX and network
            </span>
          )}
          {!last.correctedHz && !last.earlyMs && !last.lateMs && (
            <span className="text-muted-foreground">
              No timing correction triggered
            </span>
          )}
        </div>
      )}
      <div className="h-40 min-w-0">
        <ResponsiveContainer width="100%" height="100%">
          <LineChart
            data={rows}
            margin={{ top: 6, right: 16, left: 0, bottom: 0 }}
          >
            <CartesianGrid
              stroke="currentColor"
              strokeOpacity={0.1}
              vertical={false}
            />
            <XAxis
              type="number"
              dataKey="time"
              domain={['dataMin', 'dataMax']}
              tickFormatter={at}
              minTickGap={42}
              tickLine={false}
              axisLine={false}
              fontSize={10}
            />
            <YAxis
              width={44}
              tickLine={false}
              axisLine={false}
              fontSize={10}
              tickFormatter={(v) =>
                Math.round(Number(v)).toLocaleString('en-US')
              }
            />
            {last.agentMs != null && (
              <ReferenceLine
                x={last.agentMs}
                stroke="currentColor"
                strokeDasharray="3 4"
                strokeOpacity={0.55}
              />
            )}
            <Tooltip
              isAnimationActive={false}
              labelFormatter={(x) => at(Number(x))}
              formatter={(v) => Number(v).toFixed(1) + ' kbps'}
              contentStyle={{
                background: 'var(--background)',
                borderRadius: 8,
              }}
            />
            <Line
              type="stepBefore"
              name="Waiting video"
              dataKey="waiting"
              isAnimationActive={false}
              stroke="#8b5cf6"
              strokeWidth={2}
              dot={rows.length <= 4}
            />
            <Line
              type="stepBefore"
              name="Agent video"
              dataKey="agent"
              isAnimationActive={false}
              stroke="#059669"
              strokeWidth={2}
              strokeDasharray="5 3"
              dot={rows.length <= 4}
            />
          </LineChart>
        </ResponsiveContainer>
      </div>
    </section>
  )
}
