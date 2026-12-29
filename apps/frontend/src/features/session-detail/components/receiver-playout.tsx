import { MetricHelp } from './metric-help'
import { diff, milliseconds as ms } from './playout-data'
import type { Leg, WireGap } from './playout-data'
import type { QueueSample } from './queue-video-chart'

function Cards({ rows }: { rows: ReadonlyArray<readonly [string, string]> }) {
  return (
    <dl className="grid grid-cols-2 gap-px overflow-hidden rounded-md border bg-border sm:grid-cols-4">
      {rows.map(([label, value]) => (
        <div key={label} className="bg-background px-3 py-2">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="mt-1 text-sm font-semibold">{value}</dd>
        </div>
      ))}
    </dl>
  )
}

export function WireEvidence({ gap: g }: { gap: WireGap }) {
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-1 font-semibold">
        SIP video at the socket <MetricHelp name="SIP video at the socket" />
        {g.inProgress && (
          <span className="text-amber-800 dark:text-amber-300">
            Waiting for video
          </span>
        )}
      </div>
      <Cards
        rows={[
          ['No video RTP', ms(g.endMs - g.startMs)],
          ['Audio packets', String(g.audioPackets)],
          ['Socket drops', g.socketDrops?.toString() ?? '—'],
          ['Local evictions', String(g.localEvictions)],
        ]}
      />
      <p className="leading-5 text-muted-foreground">
        Last packet marker {g.lastMarked ? 'set' : 'clear'} · Video sender
        reports {g.senderReports}
        {!g.inProgress && (
          <>
            {' '}
            · {g.sameSource ? 'Same SSRC' : 'New SSRC'} ·{' '}
            {g.samePeer ? 'Same endpoint' : 'New endpoint'}
            {g.sequenceStep != null && <> · Sequence step {g.sequenceStep}</>}
          </>
        )}
      </p>
      {g.sender && (
        <p className="leading-5 text-muted-foreground">
          Same-source RTCP SR at +{ms(g.sender.afterMs)} · Sender{' '}
          {g.sender.packets} packets / {g.sender.octets.toLocaleString('en-US')}{' '}
          payload bytes · Observed {g.videoBefore} packets{' '}
          <MetricHelp name="Video sender report" />
        </p>
      )}
    </div>
  )
}

function rendered(start?: number, leg?: Leg) {
  const p = leg?.presentation
  const n = diff(start, p?.atMs)
  return n == null || !p ? '—' : ms(n) + ' ± ' + ms(p.uncertaintyMs)
}
function audio(leg?: Leg) {
  return !leg?.audio ? '—' : ms(leg.audio.concealed / 48)
}

function DirectTiming({ leg, sender }: { leg?: Leg; sender?: Leg }) {
  if (!sender && !leg) return null
  return (
    <div className="space-y-2">
      <strong className="inline-flex items-center gap-1">
        Direct timing <MetricHelp name="Direct timing" />
      </strong>
      <Cards
        rows={[
          ['Answer → RTP', ms(diff(leg?.sipAnswerMs, leg?.sipRtpMs))],
          ['RTP → IDR', ms(diff(leg?.sipRtpMs, leg?.idrReadyMs))],
          ['Answer → IDR', ms(diff(leg?.sipAnswerMs, leg?.idrReadyMs))],
          ['Answer → Write', ms(diff(leg?.sipAnswerMs, leg?.writtenMs))],
        ]}
      />
      <p className="leading-5 text-muted-foreground">
        Caller SIP answer → first IDR sent{' '}
        {ms(diff(sender?.sipAnswerMs, sender?.sentIdrMs))} · Recipient IDR →
        Write {ms(diff(leg?.idrReadyMs, leg?.writtenMs))}
      </p>
    </div>
  )
}

export function ReceiverPlayout({ q }: { q: QueueSample }) {
  if (!q.playout) return null
  const direct = q.state === 'direct'
  const { caller, recipient } = q.playout
  const viewer = direct ? recipient : caller
  const answer = direct ? viewer?.sipAnswerMs : q.answerMs
  const p = viewer?.presentation
  const a = q.agentAudio
  const r = q.audioTiming?.reserve
  const rows: Array<[string, string]> = [
    [
      direct ? 'Recipient sees caller' : 'Caller sees agent',
      rendered(answer, viewer),
    ],
    direct
      ? ['Caller sees recipient', rendered(caller?.sipAnswerMs, caller)]
      : ['Frame gap at handoff', ms(p?.fromPrompt ? p.gapMs : undefined)],
    ['Caller concealment', audio(caller)],
    ['Recipient concealment', audio(recipient)],
  ]
  return (
    <div className="space-y-3">
      {direct && <DirectTiming leg={recipient} sender={caller} />}
      <div className="space-y-2">
        <div className="flex flex-wrap items-center gap-1">
          <strong>Receiver playout</strong>
          <MetricHelp name="Receiver playout" />
          <span className="text-muted-foreground">
            {direct ? 'From each SIP 200 OK' : 'From agent answer'} ·{' '}
            <span className={p ? 'text-emerald-800 dark:text-emerald-300' : ''}>
              {p
                ? p.frameKind === 'replay'
                  ? 'Replay matched · Frame ' + (p.frameIndex + 1)
                  : p.frameIndex === 0
                    ? 'First IDR matched'
                    : 'Matched frame ' + (p.frameIndex + 1)
                : 'No matching frame report'}
            </span>
          </span>
        </div>
        <Cards rows={rows} />
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-muted-foreground">
          <span>
            {p?.matchedWriteMs ? 'First write → Render' : 'Write → Render'}{' '}
            {rendered(viewer?.writtenMs, viewer)}
          </span>
          {!direct && p?.gapMs != null && (
            <span>
              {p.fromPrompt
                ? 'Prompt frame matched'
                : 'Previous callback gap ' +
                  ms(p.gapMs) +
                  ' · Source unconfirmed'}
              {p.skippedCallbacks != null &&
                ' · Skipped callbacks ' + p.skippedCallbacks}
            </span>
          )}
          <span>
            Audio concealment <MetricHelp name="Audio concealment" /> ·{' '}
            {caller?.audio?.events ?? '—'} / {recipient?.audio?.events ?? '—'}{' '}
            events
          </span>
        </div>
      </div>
      {!direct && (a || r) && (
        <div className="space-y-1 leading-5 text-muted-foreground">
          {q.audioTiming?.out.secondGapMs != null && (
            <p>
              Prompt first packet held{' '}
              {ms(diff(q.audioTiming.in.firstMs, q.audioTiming.out.firstMs))} ·
              Next packet in {ms(q.audioTiming.in.secondGapMs)} · Out{' '}
              {ms(q.audioTiming.out.secondGapMs)}
            </p>
          )}
          {a && (
            <p>
              Agent first packet held {ms(diff(a.firstInMs, a.firstOutMs))} ·
              Next packet in{' '}
              {ms(a.second && a.consecutive ? a.secondGapMs : null)} · Out{' '}
              {ms(a.second && a.consecutive ? a.secondWriteGapMs : null)}{' '}
              <MetricHelp name="Agent first packet" />
            </p>
          )}
          {r && (
            <p>
              Prompt reserve target {ms(r.targetMs)} · Buffered {ms(r.depthMs)}{' '}
              · Recent excess delay {ms(r.lateMs)}{' '}
              <MetricHelp name="Prompt reserve" />
            </p>
          )}
        </div>
      )}
    </div>
  )
}
