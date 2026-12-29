import { MetricHelp } from './metric-help'
import { milliseconds as ms } from './playout-data'
import type { Leg } from './playout-data'
import type { Bridge } from './media-evidence'

export function CameraDiagnostics({
  label,
  leg,
}: {
  label: string
  leg?: Leg
}) {
  const picture = leg?.cameraCadence?.widestIdr
  const windows = leg?.encoderWindows
  if (!picture && !windows) return null
  return (
    <div className="space-y-1 tabular-nums">
      {picture && (
        <div className="flex flex-wrap items-center gap-x-2">
          <strong>{label} · Longest IDR</strong>
          <MetricHelp name="Longest IDR" />
          <span>
            {ms(picture.spanMs)} · {picture.packets} packets ·{' '}
            {picture.payloadBytes.toLocaleString('en-US')} B
          </span>
          <span className="text-muted-foreground">
            Packet gaps ≥ 4 ms × {picture.pauses4} · Max{' '}
            {ms(picture.maxPauseMs)}
          </span>
          {picture.beforeMs !== undefined && (
            <span className="text-muted-foreground">
              Previous marker → Start {ms(picture.beforeMs)}
            </span>
          )}
        </div>
      )}
      {windows && (
        <div className="flex flex-wrap items-center gap-x-2">
          <strong>{label} · Encoder</strong>
          <MetricHelp name="Encoder windows" />
          {(['withKey', 'withoutKey'] as const).map((key) => {
            const g = windows[key]
            return g.windows > 0 ? (
              <span key={key} className="text-muted-foreground">
                {key === 'withKey' ? 'With keyframe' : 'Without keyframe'} ×{' '}
                {g.windows} · Encode {ms(g.encodeMs)}/frame
                {g.sendMs !== undefined && (
                  <> · Send delay {ms(g.sendMs)}/packet</>
                )}
                {g.qp !== undefined && <> · QP {g.qp.toFixed(1)}</>}
              </span>
            ) : null
          })}
        </div>
      )}
    </div>
  )
}

export function BridgeDiagnostics({ bridge: b }: { bridge: Bridge }) {
  return (
    <div className="mt-2 space-y-1 tabular-nums">
      <div className="flex flex-wrap items-center gap-x-2">
        <strong>Opus handoff</strong>
        <MetricHelp name="Opus handoff" />
        <span>
          {b.matched ? 'Matched audio' : 'Source transition'} ·{' '}
          {b.pendingPrompt} prompt packets retired
        </span>
        <span>
          {b.inputChanged ? (
            'SIP source changed'
          ) : (
            <>
              SIP Δseq {b.inputSeqStep} · Δts {b.inputTicks}
            </>
          )}
        </span>
        {b.compared && (
          <span>
            WebRTC Δseq {b.outputSeqStep} · Δts {b.outputTicks} · Gap{' '}
            {ms(b.outputGapMs)}
          </span>
        )}
        {b.out.packets > 0 && <span>First write {ms(b.firstDelayMs)}</span>}
      </div>
      <div className="flex flex-wrap items-center gap-x-2 text-muted-foreground">
        {(['in', 'out'] as const).map((k) => (
          <span key={k}>
            {k === 'in' ? 'SIP input' : 'WebRTC writes'} {b[k].packets} ·
            Skipped {b[k].skipped} · Late {b[k].late} · Clock changes{' '}
            {b[k].clockSteps}
          </span>
        ))}
        <span>Failed writes {b.writesFailed}</span>
      </div>
    </div>
  )
}
