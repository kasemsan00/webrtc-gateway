import { useMemo } from 'react'
import { MetricHelp } from './metric-help'
import { BridgeDiagnostics } from './media-diagnostics'
import { FlowHistory } from './flow-summary'
import { ReceiverPlayout, WireEvidence } from './receiver-playout'
import { ReceiverEvidence } from './receiver-evidence'
import { parseQueue } from './queue-video-chart'
import { isPath } from './rtp-path'
import type { QueueSample } from './queue-video-chart'
import type { PathSample } from './rtp-path'

const states = {
  direct: ['Direct', 'bg-sky-500/10 text-sky-800 dark:text-sky-300'],
  'waiting-video': [
    'Waiting Video',
    'bg-violet-500/10 text-violet-800 dark:text-violet-300',
  ],
  switching: [
    'Switching',
    'bg-amber-500/10 text-amber-800 dark:text-amber-300',
  ],
  'agent-live': [
    'Agent Live',
    'bg-emerald-500/10 text-emerald-800 dark:text-emerald-300',
  ],
  unknown: ['Unknown', 'bg-muted text-muted-foreground'],
} as const

const sources = new Map([
  ['direct-peer', 'Matched direct peer'],
  ['clip-burst', 'Prompt frames arrived in a burst'],
  ['clip-clock', 'Abnormal prompt clock'],
  ['answered-peer', 'Agent joined an active call'],
  ['agent-offer', 'Agent rang during an active call'],
  ['prompt-reset', 'Prompt gap followed by a clock reset'],
  ['manual', 'Manual number list'],
  ['sip-182', 'SIP 182 Queued'],
  ['switch-signal', 'PBX switch signal'],
  ['paired-camera', 'Matched agent camera'],
  ['timestamp-jump', 'RTP clock jump'],
  ['sequence-restart', 'Sequence restart'],
  ['rtp-source', 'RTP endpoint changed'],
  ['ssrc', 'SSRC changed'],
])

export function latestFlow(samples: ReadonlyArray<PathSample>) {
  let latest: QueueSample | undefined
  let time = -Infinity
  for (const sample of samples) {
    if (
      !Number.isFinite(sample.time) ||
      time > sample.time ||
      !isPath(sample.path)
    )
      continue
    const q = parseQueue(sample.path.queueVideo)
    if (!q?.state) continue
    latest = q
    time = sample.time
  }
  return latest
}

function span(start?: number, end?: number) {
  return start && end && end >= start ? end - start : null
}
const ms = (n: number | null) =>
  n === null ? '—' : n.toLocaleString('en-US') + ' ms'

function QueueTiming({ q }: { q: QueueSample }) {
  const a = q.audioTiming
  if (!a && !q.promptPackets && !q.firstCameraIdrMs) return null
  const rows = [
    ['Prompt RTP span', span(q.firstMs, q.lastPromptRtpMs)],
    ['Prompt write span', span(q.firstMs, q.lastPromptMs)],
    ['Max audio gap in', a && a.in.packets > 1 ? a.in.peakGapMs : null],
    ['Max audio gap out', a && a.out.packets > 1 ? a.out.peakGapMs : null],
  ] as const
  return (
    <div className="space-y-2">
      <strong className="inline-flex items-center gap-1">
        Prompt media <MetricHelp name="Prompt media" />
      </strong>
      <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-md border bg-border sm:grid-cols-4">
        {rows.map(([name, value]) => (
          <div key={name} className="bg-background px-3 py-2">
            <dt className="text-muted-foreground">{name}</dt>
            <dd className="mt-1 text-sm font-semibold">{ms(value)}</dd>
          </div>
        ))}
      </dl>
      <details className="rounded-md bg-muted/40 px-3 py-2">
        <summary className="cursor-pointer font-medium">
          RTP timing and camera recovery
        </summary>
        {q.promptPackets != null && (
          <p className="mt-2 text-muted-foreground">
            Video packets {q.promptPackets} · RTP markers {q.promptMarkers ?? 0}{' '}
            · Longest prompt gap{' '}
            {ms(q.promptPackets > 1 ? (q.promptLongestGapMs ?? 0) : null)}
          </p>
        )}
        {a && (
          <>
            <p className="mt-3 flex flex-wrap items-center gap-1 font-medium">
              Opus packet timing <MetricHelp name="Opus packet timing" />
              <span className="font-normal text-muted-foreground">
                Reserve {ms(a.leadMs)} · Peak queue {a.peakPackets} packets
              </span>
            </p>
            {a.bridge && <BridgeDiagnostics bridge={a.bridge} />}
            <div className="mt-1 overflow-x-auto">
              <table
                aria-label="Opus packet timing"
                className="w-full whitespace-nowrap text-right [&_th]:font-medium [&_th]:text-muted-foreground [&_td]:px-2 [&_th]:px-2 [&_td]:py-1"
              >
                <thead>
                  <tr>
                    <th className="text-left">Path</th>
                    <th>Packets</th>
                    <th>Max gap</th>
                    <th>Gap at</th>
                    <th>Max RTP step</th>
                    <th>&lt;10 ms</th>
                    <th>&gt;35 ms</th>
                  </tr>
                </thead>
                <tbody>
                  {(
                    [
                      ['SIP in', a.in],
                      ['WebRTC out', a.out],
                    ] as const
                  ).map(([name, v]) => (
                    <tr key={name} className="border-t">
                      <th scope="row" className="text-left">
                        {name}
                      </th>
                      <td>{v.packets}</td>
                      <td>{ms(v.packets > 1 ? v.peakGapMs : null)}</td>
                      <td>{ms(v.peakGapMs ? v.gapAtMs : null)}</td>
                      <td>{ms(v.peakStepMs || null)}</td>
                      <td>{v.fastPackets}</td>
                      <td>{v.gaps}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        )}
        {q.answerMs != null && (
          <div className="mt-3 space-y-1">
            <strong className="inline-flex items-center gap-1">
              Camera recovery <MetricHelp name="Camera recovery" />
            </strong>
            <p>
              Answer → first IDR sent {ms(span(q.answerMs, q.firstCameraIdrMs))}{' '}
              · Answer → first PLI {ms(span(q.answerMs, q.firstRequestMs))} ·
              New RTP → next IDR sent {ms(span(q.agentMs, q.nextCameraIdrMs))}
            </p>
            <p className="text-muted-foreground">
              Deferred requests {q.deferredRequests ?? 0} · Duplicate packets
              removed {q.cameraDuplicates ?? 0} · Fragments reordered in{' '}
              {q.cameraReordered ?? 0} IDR units
            </p>
            {(q.cameraAssemblyMs != null || q.cameraTimeouts != null) && (
              <p>
                Longest IDR assembly {ms(q.cameraAssemblyMs ?? null)} · Timed
                out {q.cameraTimeouts ?? 0}
              </p>
            )}
          </div>
        )}
      </details>
    </div>
  )
}

export function CallFlow({ samples }: { samples: ReadonlyArray<PathSample> }) {
  const q = useMemo(() => latestFlow(samples), [samples])
  if (!q?.state) return null
  const [label, color] = states[q.state]
  const queue = q.state !== 'direct' && q.state !== 'unknown'
  const evidence =
    sources.get(q.evidence ?? '') ??
    (q.state === 'direct'
      ? 'Single stream observed'
      : 'Waiting for media evidence')
  const change = sources.get(q.sourceChange ?? '')
  const timing = [
    ['Answer → RTP', span(q.answerMs, q.agentMs)],
    ['RTP → IDR', span(q.agentMs, q.idrReadyMs)],
    ['IDR → Write', span(q.idrReadyMs, q.deliveredMs)],
    ['Answer → Write', span(q.answerMs, q.deliveredMs)],
  ] as const
  const gap = span(q.lastPromptRtpMs, q.agentMs)
  const idrWait = span(q.agentMs, q.idrReadyMs)
  return (
    <section
      aria-label="Call flow"
      className="min-w-0 space-y-3 rounded-xl border p-3 text-xs tabular-nums"
    >
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="inline-flex items-center gap-1 text-sm font-semibold">
          Call flow <MetricHelp name="Call flow" />
        </h3>
        <span
          className={'rounded-full px-2.5 py-1 font-medium ' + color}
          role="status"
        >
          {label}
        </span>
        <span className="text-muted-foreground">
          {evidence}
          {change && change !== evidence ? ' · ' + change : ''}
        </span>
        {q.peerView && queue && (
          <span className="ml-auto text-muted-foreground">Caller timeline</span>
        )}
      </div>
      <ReceiverPlayout q={q} />
      <ReceiverEvidence q={q} />
      {queue && (
        <>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
            <span>
              Prompt frames written{' '}
              <b className="text-foreground">{q.promptFrames ?? 0}</b>
            </span>
            <span>
              Audio packets paced{' '}
              <b className="text-foreground">{q.audioPaced ?? 0}</b>
            </span>
            {q.agentMs != null && (
              <span>
                Prompt gap <b className="text-foreground">{ms(gap)}</b>{' '}
                <MetricHelp name="Prompt gap" />
              </span>
            )}
          </div>
          {q.state !== 'waiting-video' && (
            <>
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                <strong>
                  Handoff timing <MetricHelp name="Handoff timing" />
                </strong>
                <span className="text-muted-foreground">
                  Camera requests {q.cameraRequests ?? 0} · Held frames{' '}
                  {q.rejectedAUs ?? 0} · Incomplete IDR {q.incompleteIDR ?? 0}
                </span>
              </div>
              <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-md border bg-border sm:grid-cols-4">
                {timing.map(([name, value]) => (
                  <div key={name} className="bg-background px-3 py-2">
                    <dt className="text-muted-foreground">{name}</dt>
                    <dd className="mt-1 text-sm font-semibold">{ms(value)}</dd>
                  </div>
                ))}
              </dl>
              {((!q.handoff?.evidence && gap !== null && gap > 1000) ||
                (idrWait !== null && idrWait > 300) ||
                q.state === 'switching') && (
                <p className="text-amber-800 dark:text-amber-300">
                  {!q.handoff?.evidence && gap !== null && gap > 1000
                    ? q.wireGap && !q.wireGap.inProgress
                      ? 'No new SIP video reached the socket during this gap. '
                      : 'The accepted video stream paused. No matching socket interval is available. '
                    : ''}
                  {idrWait !== null && idrWait > 300
                    ? 'The first usable keyframe took over 300 ms. '
                    : ''}
                  {q.state === 'switching'
                    ? 'No complete camera keyframe written in this sample yet.'
                    : ''}
                </p>
              )}
            </>
          )}
          {q.wireGap && <WireEvidence gap={q.wireGap} />}
          <QueueTiming q={q} />
        </>
      )}
      {(queue || q.evidence === 'direct-peer') && (
        <FlowHistory direct={!queue} />
      )}
    </section>
  )
}
