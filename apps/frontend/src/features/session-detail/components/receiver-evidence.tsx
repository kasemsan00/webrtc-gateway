import { MetricHelp } from './metric-help'
import { CameraDiagnostics } from './media-diagnostics'
import { diff, milliseconds as ms } from './playout-data'
import type { Leg } from './playout-data'
import type { QueueSample } from './queue-video-chart'

function description(code?: string) {
  switch (code) {
    case 'sender-pause':
      return 'Likely sender pause'
    case 'no-ingress':
      return 'No new SIP video'
    case 'gateway-drop':
      return 'Gateway drop observed'
    case 'source-change':
      return 'RTP source changed'
    case 'sequence-gap':
      return 'SIP sequence gap'
    case 'sip-loss':
      return 'Missing SIP packets'
    case 'downlink-loss':
      return 'Client packet loss'
    case 'decode-stall':
      return 'Decoder stalled'
    case 'render-stall':
      return 'Render stalled'
    default:
      return null
  }
}

function Observation({ label, leg }: { label: string; leg?: Leg }) {
  const s = leg?.stall
  const r = leg?.renderer
  const live = leg?.liveFrames
  const rate = leg?.cameraRate
  const offer = leg?.offerTiming
  const camera = leg?.cameraCadence
  const audio = leg?.audio?.packets
  const cadence = live?.cadence
  const c = leg?.opusCadence
  const video = leg?.videoCadence
  const copies = leg?.lateCameraCopies
  const j = leg?.receiverJitter
  const d = leg?.discardedH264
  const first = diff(leg?.sipAnswerMs, d?.first.atMs)
  if (
    !r &&
    !s &&
    !live &&
    !rate &&
    !c &&
    !j &&
    !d &&
    !video &&
    !copies &&
    !camera &&
    !leg?.encoderWindows &&
    !audio &&
    !offer
  )
    return null
  return (
    <div className="space-y-1 leading-5">
      {offer && (
        <div className="flex flex-wrap items-center gap-x-2 tabular-nums">
          <strong>{label} · WebRTC answer</strong>
          <MetricHelp name="WebRTC answer" />
          <span>Offer → Answer {ms(offer.totalMs)}</span>
          <span>Remote SDP {ms(offer.remoteMs)}</span>
          <span>ICE wait {ms(offer.gatherMs)}</span>
          <span className="text-muted-foreground">
            {offer.early ? 'Early answer · Trickle ICE' : 'Standard answer'}
          </span>
        </div>
      )}
      {camera && (
        <div className="space-y-1 tabular-nums">
          <div className="flex flex-wrap items-center gap-x-2">
            <strong>{label} · Camera → Gateway</strong>
            <MetricHelp name="Camera ingress" />
            <span>
              {camera.pictures} pictures · {camera.skipped} skipped
            </span>
            {camera.intervals > 0 && (
              <span>
                Max marker gap {ms(camera.maxGapMs)} · ≥ 100 ms ×{' '}
                {camera.gaps100}
              </span>
            )}
          </div>
          {camera.idrs > 0 && (
            <div className="flex flex-wrap items-center gap-x-2 text-muted-foreground">
              <span>
                {camera.idrs} IDRs · {camera.closeIdrs} within 1.5 s
              </span>
              <span>First IDR span {ms(camera.firstIdrSpanMs)}</span>
              <span>
                Max span {ms(camera.maxIdrSpanMs)} · Max packets{' '}
                {camera.maxIdrPackets}
              </span>
            </div>
          )}
        </div>
      )}
      <CameraDiagnostics label={label} leg={leg} />
      {audio && (
        <div className="flex flex-wrap items-center gap-x-2 tabular-nums">
          <strong>{label} · Audio packets</strong>
          <MetricHelp name="Audio packets" />
          <span>
            Received {audio.received} · Lost {audio.lost}
          </span>
          {audio.discarded !== undefined && (
            <span>Discarded {audio.discarded}</span>
          )}
        </div>
      )}
      {c && (
        <div className="flex flex-wrap items-center gap-x-2 tabular-nums">
          <strong>{label} · Opus spacing</strong>
          <MetricHelp name="Opus spacing" />
          {c.queueLive && (
            <span className="text-muted-foreground">Live queue</span>
          )}
          <span>
            Mean deviation {ms(c.meanInDeviationMs)} →{' '}
            {ms(c.meanOutDeviationMs)}
          </span>
          <span className="text-muted-foreground">
            {c.intervals} intervals · {c.paced} paced · Mean hold{' '}
            {ms(c.meanHoldMs)}
          </span>
          <span>
            {c.queueLive ? 'Initial sample hold' : 'First hold'}{' '}
            {ms(c.firstHoldMs)}
          </span>
          {c.firstPair && (
            <span>
              {c.queueLive ? 'Initial sample gap' : 'First gap'}{' '}
              {ms(c.secondInMs)} → {ms(c.secondOutMs)}
            </span>
          )}
        </div>
      )}
      {j && (
        <div className="flex flex-wrap items-center gap-x-2 tabular-nums">
          <strong>{label} · Audio jitter</strong>
          <MetricHelp name="Receiver audio jitter" />
          <span>{ms(j.meanMs)}</span>
          <span className="text-muted-foreground">
            {j.reports} RTCP {j.reports === 1 ? 'report' : 'reports'}
          </span>
        </div>
      )}
      {copies !== undefined && copies > 0 && (
        <div className="flex flex-wrap items-center gap-x-2">
          <strong>{label} · Camera duplicates</strong>
          <MetricHelp name="Camera duplicates" />
          <span>{copies} filtered before SIP after startup</span>
        </div>
      )}
      {video && (
        <div className="space-y-1 tabular-nums">
          <div className="flex flex-wrap items-center gap-x-2">
            <strong>{label} · Video spacing</strong>
            <MetricHelp name="Video spacing" />
            <span>Max ingress {ms(video.maxInMs)}</span>
            <span>Max write gap {ms(video.maxOutMs)}</span>
            {video.inGaps60 !== undefined && video.outGaps60 !== undefined && (
              <span>
                60–99 ms · In {video.inGaps60} · Out {video.outGaps60}
              </span>
            )}
            <span
              className={
                video.outGaps100
                  ? 'font-medium text-amber-800 dark:text-amber-300'
                  : 'text-muted-foreground'
              }
            >
              ≥ 100 ms · In {video.inGaps100} · Out {video.outGaps100} · Ending
              on IDR {video.idrGaps100}
            </span>
          </div>
          <div className="flex flex-wrap items-center gap-x-2 text-muted-foreground">
            <span>Largest write gap · {video.peakIdr ? 'IDR' : 'Delta'}</span>
            <span>RTP step {ms(video.peakStepMs)}</span>
            <span>Ingress gap {ms(video.peakInMs)}</span>
            <span>Packet span {ms(video.peakSpanMs)}</span>
            <span>Last packet → Write {ms(video.peakLocalMs)}</span>
          </div>
          <div className="flex flex-wrap items-center gap-x-2 text-muted-foreground">
            <span>
              {video.intervals} intervals · {video.idrs} IDRs
            </span>
            <span>Max IDR span {ms(video.maxIdrSpanMs)}</span>
            <span>
              {video.paced} paced · Max hold {ms(video.maxHoldMs)}
              {video.sourcePaced !== undefined &&
                video.keyBypass !== undefined && (
                  <>
                    {' '}
                    · Camera paced {video.sourcePaced} · Keyframe bypass{' '}
                    {video.keyBypass}
                  </>
                )}
            </span>
          </div>
        </div>
      )}
      {d && (
        <div className="flex flex-wrap items-center gap-x-2 tabular-nums">
          <strong>{label} · H.264 discards</strong>
          <MetricHelp name="H.264 discards" />
          <span className="font-medium text-amber-800 dark:text-amber-300">
            {d.total} {d.total === 1 ? 'unit' : 'units'}
          </span>
          <span>
            {Object.entries(d.counts)
              .map(([name, n]) => name.replaceAll('-', ' ') + ' × ' + n)
              .join(' · ')}
          </span>
          <span className="text-muted-foreground">
            First {d.first.reason.replaceAll('-', ' ')} · {d.first.stage} ·{' '}
            {d.first.packets} {d.first.packets === 1 ? 'packet' : 'packets'}
            {first !== null && ' · SIP answer + ' + ms(first)}
          </span>
        </div>
      )}
      {rate && (
        <div className="flex flex-wrap items-center gap-x-2 tabular-nums">
          <strong>{label} · Camera FPS</strong>
          <MetricHelp name="Camera FPS" />
          <span>
            Capture {rate.capture.toFixed(1)} → Encode {rate.encode.toFixed(1)}
          </span>
          <span className="text-muted-foreground">{rate.samples} samples</span>
        </div>
      )}
      {live && (
        <div className="flex flex-wrap items-center gap-x-2 tabular-nums">
          <strong>{label} · Live video</strong>
          <MetricHelp name="Live frame gaps" />
          <span>Max gap {ms(live.maxGapMs)}</span>
          <span
            className={
              live.gaps250 ? 'text-amber-800 dark:text-amber-300' : undefined
            }
          >
            ≥ 250 ms · {live.gaps250}
          </span>
          <span className="text-muted-foreground">
            {live.intervals} intervals · {live.excluded} excluded
          </span>
        </div>
      )}
      {cadence && (
        <div className="space-y-1 tabular-nums">
          <div className="flex flex-wrap items-center gap-x-2">
            <strong>{label} · Frame intervals</strong>
            <MetricHelp name="Frame intervals" />
            {cadence.p95Ms !== undefined && (
              <span>P95 {ms(cadence.p95Ms)}</span>
            )}
            <span>60–99 ms × {cadence.short}</span>
            <span>≥ 100 ms × {cadence.long}</span>
            {cadence.displayPairs > 0 && (
              <span>
                Expected display ≥ 60 ms · {cadence.displayGaps}/
                {cadence.displayPairs}
              </span>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-x-2 text-muted-foreground">
            {cadence.short + cadence.long > 0 && (
              <span>
                RTP {cadence.rtpLate} · Arrival {cadence.receivedLate} · After
                arrival {cadence.afterReceive} · Unknown{' '}
                {cadence.short +
                  cadence.long -
                  cadence.rtpLate -
                  cadence.receivedLate -
                  cadence.afterReceive}
              </span>
            )}
            {cadence.arrivalDisplayGaps !== undefined && (
              <span>
                Late arrival and display × {cadence.arrivalDisplayGaps}
              </span>
            )}
            {cadence.maxDecodeMs !== undefined && (
              <span>Max decode {ms(cadence.maxDecodeMs)}</span>
            )}
            {cadence.bufferMs !== undefined && (
              <span>Video buffer {ms(cadence.bufferMs)}</span>
            )}
            {cadence.requestedMs !== undefined && (
              <span>Target {ms(cadence.requestedMs)}</span>
            )}
          </div>
        </div>
      )}
      {r && (
        <div className="flex flex-wrap items-center gap-x-2 text-muted-foreground">
          <span>
            {label} ·{' '}
            {r.stage === 'native-sink' ? 'Native sink' : 'Video element'}
          </span>
          <MetricHelp name="Renderer observation" />
          <span>First {ms(r.firstMs)}</span>
          <span>Max gap {r.frames > 1 ? ms(r.maxGapMs) : '—'}</span>
          <span>{r.frames.toLocaleString('en-US')} frames</span>
        </div>
      )}
      {s && description(s.evidence) && (
        <div className="flex flex-wrap items-center gap-x-2">
          <strong className="text-amber-800 dark:text-amber-300">
            {label} · {description(s.evidence)}
          </strong>
          <MetricHelp name="Freeze evidence" />
          <span>Sample {ms(s.spanMs)}</span>
          <span>
            SIP in {s.sipPackets} · missing {s.sipMissing} · local drops{' '}
            {s.localDrops}
          </span>
          <span>
            Client in {s.received} · lost {s.lost} · decoded {s.decoded}
          </span>
        </div>
      )}
    </div>
  )
}

export function ReceiverEvidence({ q }: { q: QueueSample }) {
  const direct = q.state === 'direct'
  const leg = direct ? q.playout?.recipient : q.playout?.caller
  const p = leg?.presentation
  const source = leg?.audioSource
  const match = leg?.audioMatch
  const h = direct ? undefined : q.handoff
  const answer = direct ? leg?.sipAnswerMs : q.answerMs
  const note = description(h?.evidence)
  const waiting =
    h?.evidence === 'sender-pause' &&
    h.waitingRtp &&
    q.wireGap &&
    h.waitingRtp.beforeMs + h.waitingRtp.afterMs ===
      q.wireGap.endMs - q.wireGap.startMs &&
    q.wireGap.startMs + h.waitingRtp.beforeMs === q.answerMs
      ? h.waitingRtp
      : undefined
  const actionWrite = diff(
    q.playout?.recipient?.presentation?.answerActionMs,
    leg?.audioWriteMs,
  )
  const split =
    h?.split &&
    p?.fromPrompt &&
    p.skippedCallbacks === 0 &&
    p.gapMs &&
    h.beforeAnswerMs + h.afterAnswerMs === p.gapMs
  const action =
    split &&
    h.answerAction &&
    h.answerAction.beforeMs + h.answerAction.afterMs === p.gapMs
      ? h.answerAction
      : undefined
  const early = diff(leg?.sipAnswerMs, leg?.earlyPliMs)
  const kind =
    p?.frameKind === 'replay'
      ? 'Replayed IDR'
      : p?.frameKind === 'idr'
        ? 'Original IDR'
        : 'Delta frame'
  const rows = [
    ...(direct ? [['Accept → SIP 200', ms(diff(leg?.acceptMs, answer))]] : []),
    ['Answer → Matched write', ms(diff(answer, p?.matchedWriteMs))],
    ['Matched write → Render', ms(diff(p?.matchedWriteMs, p?.atMs))],
    ['Receive → Render', ms(p?.receiveToRenderMs)],
    ...(!direct ? [['Frame processing', ms(p?.decodeMs)]] : []),
  ]
  return (
    <>
      {waiting && (
        <div className="flex flex-wrap items-center gap-x-2 leading-5">
          <strong>Queue wait</strong>
          <MetricHelp name="Queue wait" />
          <span>Before answer {ms(waiting.beforeMs)}</span>
          <span>Answer → First RTP {ms(waiting.afterMs)}</span>
          <span className="text-muted-foreground">
            Video paused upstream · Audio continued
          </span>
        </div>
      )}
      {note && !waiting && (
        <div className="flex flex-wrap items-center gap-x-2">
          <strong>Freeze evidence</strong>
          <MetricHelp name="Freeze evidence" />
          <span className="font-medium text-amber-800 dark:text-amber-300">
            {note}
          </span>
          {h?.evidence === 'sender-pause' && (
            <span className="text-muted-foreground">
              Matching sender count · continuous sequence
            </span>
          )}
        </div>
      )}
      {!!split && (
        <div className="space-y-1.5">
          <div className="flex flex-wrap items-center gap-x-2">
            <strong>Frame gap split</strong>
            <MetricHelp name="Frame gap split" />
            <span className="text-muted-foreground">
              Gateway confirmation ± {ms(p.uncertaintyMs)}
            </span>
          </div>
          <div
            className="flex h-2 overflow-hidden rounded-full"
            aria-hidden="true"
          >
            <div
              className={waiting ? 'bg-muted-foreground/40' : 'bg-amber-500'}
              style={{ flexGrow: h.beforeAnswerMs }}
            />
            <div className="bg-sky-500" style={{ flexGrow: h.afterAnswerMs }} />
          </div>
          <div className="flex flex-wrap justify-between gap-x-3 tabular-nums">
            <span>
              Before answer <b>{ms(h.beforeAnswerMs)}</b>
            </span>
            <span>
              After answer <b>{ms(h.afterAnswerMs)}</b>
            </span>
          </div>
        </div>
      )}
      {action && (
        <div className="space-y-1.5">
          <div className="flex flex-wrap items-center gap-x-2">
            <strong>Agent answer action</strong>
            <MetricHelp name="Answer action" />
            <span className="text-muted-foreground">
              Cross-device ± {ms(action.uncertaintyMs)}
            </span>
          </div>
          <div
            className="flex h-2 overflow-hidden rounded-full"
            aria-hidden="true"
          >
            <div
              className={waiting ? 'bg-muted-foreground/40' : 'bg-amber-500'}
              style={{ flexGrow: action.beforeMs }}
            />
            <div className="bg-sky-500" style={{ flexGrow: action.afterMs }} />
          </div>
          <div className="flex flex-wrap justify-between gap-x-3 tabular-nums">
            <span>
              Before action <b>{ms(action.beforeMs)}</b>
            </span>
            <span>
              Action → Render <b>{ms(action.afterMs)}</b>
            </span>
          </div>
        </div>
      )}
      {direct && !!p?.answerActionMs && p.actionToFrameMs != null && (
        <div className="flex flex-wrap items-center gap-x-2">
          <strong>Recipient answer action</strong>
          <MetricHelp name="Answer action" />
          <span>
            Action → Render <b>{ms(p.actionToFrameMs)}</b>
          </span>
          <span className="text-muted-foreground">Same device</span>
        </div>
      )}
      {(leg?.acceptMs || p?.frameKind) && (
        <div className="space-y-1.5">
          <div className="flex flex-wrap items-center gap-x-2">
            <strong>First media</strong>
            <MetricHelp name="First media" />
            {p?.frameKind && (
              <span>
                {kind}
                {p.callbackOrdinal ? ' · Callback ' + p.callbackOrdinal : ''}
              </span>
            )}
            {p?.width && p.height && (
              <span>
                First callback {p.width} × {p.height}
              </span>
            )}
            {!direct && q.restoredCameraSets && (
              <span className="inline-flex items-center gap-1">
                Restored H.264 parameters
                <MetricHelp name="Camera parameters" />
              </span>
            )}
            {early !== null && <span>Startup PLI at {ms(early)}</span>}
            {direct && p?.decodeMs != null && (
              <span>Frame processing {ms(p.decodeMs)}</span>
            )}
          </div>
          <dl className="grid grid-cols-2 gap-x-3 gap-y-2 sm:grid-cols-4">
            {rows.map(([name, value]) => (
              <div key={name}>
                <dt className="text-muted-foreground">{name}</dt>
                <dd className="font-medium tabular-nums">{value}</dd>
              </div>
            ))}
          </dl>
        </div>
      )}
      {(leg?.audioRtpMs || leg?.acceptMs || h) && (
        <div className="flex flex-wrap items-center gap-x-2 leading-5">
          <strong>Live audio</strong>
          <MetricHelp name="Live audio" />
          <span>
            {direct ? 'First Opus' : 'Matched agent Opus'}{' '}
            {ms(diff(answer, leg?.audioRtpMs))}
          </span>
          <span>
            Answer → Audio write {ms(diff(answer, leg?.audioWriteMs))}
          </span>
          {actionWrite !== null && (
            <span>Action → Audio write ≈ {ms(actionWrite)}</span>
          )}
          <span className="text-muted-foreground">Gateway timing only</span>
        </div>
      )}
      {(source || match) && (
        <div className="flex flex-wrap items-center gap-x-2 leading-5 tabular-nums">
          <strong>Opus path</strong>
          <MetricHelp name="Opus path" />
          {source && (
            <>
              <span>
                Answer → Sender audio {ms(diff(answer, source.readMs))}
              </span>
              <span>Read → SIP {ms(diff(source.readMs, source.sentMs))}</span>
            </>
          )}
          {match && (
            <>
              {source && (
                <span>
                  First send → Matched send{' '}
                  {ms(diff(source.sentMs, match.sentMs))}
                </span>
              )}
              <span>
                Matched SIP transit {ms(diff(match.sentMs, match.returnedMs))}
              </span>
            </>
          )}
          {leg.audioWriteMs && leg.audioRtpMs && (
            <span>
              First RTP → Write {ms(diff(leg.audioRtpMs, leg.audioWriteMs))}
            </span>
          )}
        </div>
      )}
      {!direct && q.firstPictureSync && (
        <div className="flex flex-wrap items-center gap-x-2 leading-5 tabular-nums">
          <strong>First IDR sync</strong>
          <MetricHelp name="First IDR sync" />
          <span>
            {ms(q.firstPictureSync.waitMs)} ·{' '}
            {
              {
                'matched-opus': 'Matched agent Opus',
                video: 'Live video',
                deadline: 'Time limit',
              }[q.firstPictureSync.reason]
            }
          </span>
        </div>
      )}
      <Observation label="Caller" leg={q.playout?.caller} />
      <Observation label="Recipient" leg={q.playout?.recipient} />
    </>
  )
}
