import { validEncoder, validIDR, validPackets } from './media-evidence'
import type { AudioPackets, CameraIdr, EncoderWindows } from './media-evidence'

export type Picture = {
  width?: number
  height?: number
  answerActionMs?: number
  actionUncertaintyMs?: number
  actionToFrameMs?: number
  matchedWriteMs?: number
  frameKind?: 'idr' | 'replay' | 'delta'
  receiveToRenderMs?: number
  decodeMs?: number
  callbackOrdinal?: number
  atMs: number
  uncertaintyMs: number
  frameIndex: number
  fromPrompt?: boolean
  skippedCallbacks?: number
  gapMs?: number
}
export type AudioData = {
  packets?: AudioPackets
  samples: number
  concealed: number
  events: number
}
const reasons = [
  'missing-marker',
  'age',
  'sequence-gap',
  'invalid-nal',
  'orphan-fragment',
  'unfinished-fu',
  'first-slice',
  'limit',
  'source-reset',
  'end-of-track',
  'headers-only',
  'unknown',
]
type VideoCadence = {
  inGaps60?: number
  outGaps60?: number
  sourcePaced?: number
  keyBypass?: number
  intervals: number
  idrs: number
  paced: number
  inGaps100: number
  outGaps100: number
  idrGaps100: number
  maxInMs: number
  maxOutMs: number
  maxIdrSpanMs: number
  maxLocalMs: number
  maxHoldMs: number
  peakInMs: number
  peakStepMs: number
  peakSpanMs: number
  peakLocalMs: number
  peakIdr: boolean
}

export type Leg = {
  offerTiming?: {
    totalMs: number
    remoteMs: number
    gatherMs: number
    early: boolean
  }
  encoderWindows?: EncoderWindows
  cameraCadence?: {
    widestIdr?: CameraIdr
    gaps60?: number
    idrGaps100?: number
    pictures: number
    intervals: number
    idrs: number
    closeIdrs: number
    gaps100: number
    skipped: number
    maxGapMs: number
    maxIdrSpanMs: number
    firstIdrSpanMs: number
    maxIdrPackets: number
  }
  videoCadence?: VideoCadence
  lateCameraCopies?: number
  audioSource?: { readMs: number; sentMs: number }
  audioMatch?: { sentMs: number; returnedMs: number }
  receiverJitter?: { reports: number; meanMs: number }
  opusCadence?: {
    queueLive?: boolean
    firstPair: boolean
    firstHoldMs: number
    secondInMs: number
    secondOutMs: number
    meanInDeviationMs: number
    meanOutDeviationMs: number
    meanHoldMs: number
    paced: number
    intervals: number
  }
  discardedH264?: {
    total: number
    counts: Record<string, number>
    first: { stage: string; reason: string; atMs: number; packets: number }
  }
  cameraRate?: { samples: number; capture: number; encode: number }
  liveFrames?: {
    cadence?: {
      short: number
      long: number
      rtpLate: number
      receivedLate: number
      afterReceive: number
      displayPairs: number
      displayGaps: number
      arrivalDisplayGaps?: number
      arrivalDisplayLong?: number
      p95Ms?: number
      maxDecodeMs?: number
      bufferMs?: number
      requestedMs?: number
    }
    atMs: number
    intervals: number
    maxGapMs: number
    gaps250: number
    excluded: number
  }
  acceptMs?: number
  audioRtpMs?: number
  audioWriteMs?: number
  earlyPliMs?: number
  renderer?: {
    stage: 'video-element' | 'native-sink'
    frames: number
    firstMs: number
    maxGapMs: number
  }
  stall?: {
    atMs: number
    spanMs: number
    evidence: string
    sipPackets: number
    sipMissing: number
    localDrops: number
    received: number
    lost: number
    decoded: number
  }
  sipAnswerMs?: number
  sipRtpMs?: number
  sentIdrMs?: number
  idrReadyMs?: number
  writtenMs?: number
  presentation?: Picture
  audio?: AudioData
}
export type WireGap = {
  startMs: number
  endMs: number
  inProgress?: boolean
  audioPackets: number
  senderReports: number
  sender?: { afterMs: number; packets: number; octets: number }
  videoBefore: number
  lastMarked: boolean
  clockTicks: number
  socketDrops?: number
  localEvictions: number
  sameSource: boolean
  samePeer: boolean
  sequenceStep?: number
}
export type Reserve = { targetMs: number; depthMs: number; lateMs: number }
export type FlowDetails = {
  firstPictureSync?: {
    reason: 'matched-opus' | 'video' | 'deadline'
    waitMs: number
  }
  restoredCameraSets?: boolean
  handoff?: {
    waitingRtp?: { beforeMs: number; afterMs: number }
    evidence?: string
    split: boolean
    answerAction?: { beforeMs: number; afterMs: number; uncertaintyMs: number }
    beforeAnswerMs: number
    afterAnswerMs: number
  }
  wireGap?: WireGap
  agentAudio?: {
    firstInMs: number
    firstOutMs?: number
    secondGapMs: number
    secondWriteGapMs: number
    second: boolean
    consecutive: boolean
  }
  playout?: { caller?: Leg; recipient?: Leg }
}
function record(x: unknown): boolean {
  return typeof x === 'object' && x !== null && !Array.isArray(x)
}
function uint(x: unknown): x is number {
  return typeof x === 'number' && Number.isSafeInteger(x) && x >= 0
}
const optional = (x: unknown) => x === undefined || uint(x)
function duration(n: unknown) {
  return typeof n === 'number' && Number.isFinite(n) && n >= 0
}
function validCamera(c: Leg['cameraCadence'], o: Leg['offerTiming']) {
  if (
    o !== undefined &&
    (!record(o) ||
      ![o.totalMs, o.remoteMs, o.gatherMs].every(duration) ||
      typeof o.early !== 'boolean' ||
      o.remoteMs + o.gatherMs > o.totalMs + 0.001)
  )
    return false
  if (c === undefined) return true
  return (
    record(c) &&
    [
      c.pictures,
      c.intervals,
      c.idrs,
      c.closeIdrs,
      c.gaps100,
      c.skipped,
      c.maxIdrPackets,
    ].every(uint) &&
    [c.maxGapMs, c.maxIdrSpanMs, c.firstIdrSpanMs].every(duration) &&
    validIDR(c.widestIdr, c.maxIdrSpanMs, c.maxIdrPackets) &&
    optional(c.gaps60) &&
    (c.gaps60 ?? 0) + c.gaps100 <= c.intervals &&
    optional(c.idrGaps100) &&
    (c.idrGaps100 ?? 0) <= Math.min(c.gaps100, c.idrs) &&
    c.pictures > 0 &&
    c.intervals < c.pictures &&
    c.gaps100 <= c.intervals &&
    c.gaps100 > 0 === c.maxGapMs >= 100 &&
    c.idrs <= c.pictures &&
    c.closeIdrs <= Math.max(0, c.idrs - 1) &&
    c.firstIdrSpanMs <= c.maxIdrSpanMs &&
    c.maxIdrPackets > 0 === c.idrs > 0
  )
}
function validFrameCadence(v: NonNullable<Leg['liveFrames']>) {
  const c = v.cadence
  if (c === undefined) return true
  if (
    !record(c) ||
    ![
      c.short,
      c.long,
      c.rtpLate,
      c.receivedLate,
      c.afterReceive,
      c.displayPairs,
      c.displayGaps,
    ].every(uint)
  )
    return false
  const slow = c.short + c.long
  const tail = Math.floor(v.intervals / 20)
  return (
    slow <= v.intervals &&
    c.long >= v.gaps250 &&
    slow > 0 === v.maxGapMs >= 60 &&
    c.long > 0 === v.maxGapMs >= 100 &&
    c.rtpLate + c.receivedLate + c.afterReceive <= slow &&
    c.displayPairs <= v.intervals &&
    c.displayGaps <= c.displayPairs &&
    [c.maxDecodeMs, c.bufferMs].every(
      (x) => x === undefined || (uint(x) && x <= 6000),
    ) &&
    (c.requestedMs === undefined ||
      (uint(c.requestedMs) &&
        c.requestedMs >= 17 &&
        c.requestedMs <= 42 &&
        c.bufferMs !== undefined)) &&
    optional(c.arrivalDisplayGaps) &&
    optional(c.arrivalDisplayLong) &&
    (c.arrivalDisplayGaps ?? 0) <= Math.min(c.receivedLate, c.displayGaps) &&
    (c.arrivalDisplayLong ?? 0) <=
      Math.min(c.arrivalDisplayGaps ?? 0, c.long) &&
    (c.arrivalDisplayGaps ?? 0) - (c.arrivalDisplayLong ?? 0) <= c.short &&
    (c.p95Ms === undefined ||
      (uint(c.p95Ms) &&
        c.p95Ms < 250 &&
        c.p95Ms <= v.maxGapMs &&
        v.intervals >= 20 &&
        v.gaps250 <= tail &&
        c.p95Ms >= 60 === slow > tail &&
        c.p95Ms >= 100 === c.long > tail))
  )
}
function validDrops(d: Leg['discardedH264']) {
  if (d === undefined) return true
  if (
    !record(d) ||
    !record(d.first) ||
    !record(d.counts) ||
    !uint(d.total) ||
    !d.total
  )
    return false
  const f = d.first
  const entries = Object.entries(d.counts)
  return (
    uint(f.atMs) &&
    f.atMs > 0 &&
    uint(f.packets) &&
    f.packets > 0 &&
    ['prompt', 'handoff', 'live', 'startup', 'direct'].includes(f.stage) &&
    entries.some(([reason]) => reason === f.reason) &&
    entries.every(
      ([reason, n]) => reasons.includes(reason) && uint(n) && n > 0,
    ) &&
    entries.reduce((sum, [, n]) => sum + n, 0) === d.total
  )
}
function validCadence(p?: VideoCadence) {
  if (p === undefined) return true
  return (
    record(p) &&
    typeof p.peakIdr === 'boolean' &&
    [
      p.intervals,
      p.idrs,
      p.paced,
      p.inGaps100,
      p.outGaps100,
      p.idrGaps100,
    ].every(uint) &&
    p.intervals > 0 &&
    [p.inGaps60, p.outGaps60, p.sourcePaced, p.keyBypass].every(optional) &&
    (p.inGaps60 ?? 0) + p.inGaps100 <= p.intervals &&
    (p.outGaps60 ?? 0) + p.outGaps100 <= p.intervals &&
    (p.sourcePaced ?? 0) <= p.paced &&
    (p.keyBypass ?? 0) <= p.intervals &&
    p.paced <= p.intervals &&
    p.inGaps100 <= p.intervals &&
    p.outGaps100 <= p.intervals &&
    p.idrGaps100 <= p.outGaps100 &&
    p.idrGaps100 <= p.idrs &&
    [
      p.maxInMs,
      p.maxOutMs,
      p.maxIdrSpanMs,
      p.maxLocalMs,
      p.maxHoldMs,
      p.peakInMs,
      p.peakStepMs,
      p.peakSpanMs,
      p.peakLocalMs,
    ].every(duration) &&
    p.peakInMs <= p.maxInMs &&
    p.peakLocalMs <= p.maxLocalMs &&
    (!p.peakIdr || p.peakSpanMs <= p.maxIdrSpanMs) &&
    p.maxInMs >= 100 === p.inGaps100 > 0 &&
    p.maxOutMs >= 100 === p.outGaps100 > 0
  )
}
function validTimes(start: unknown, end: unknown) {
  return uint(start) && start > 0 && uint(end) && end >= start
}
function leg(v?: Leg) {
  if (v === undefined) return true
  if (
    !record(v) ||
    ![
      v.acceptMs,
      v.lateCameraCopies,
      v.audioRtpMs,
      v.audioWriteMs,
      v.earlyPliMs,
      v.sipAnswerMs,
      v.sipRtpMs,
      v.sentIdrMs,
      v.idrReadyMs,
      v.writtenMs,
    ].every(optional)
  )
    return false
  if (
    v.writtenMs !== undefined &&
    (!v.idrReadyMs || v.writtenMs < v.idrReadyMs)
  )
    return false
  const source = v.audioSource
  const match = v.audioMatch
  if (
    !validCadence(v.videoCadence) ||
    !validCamera(v.cameraCadence, v.offerTiming) ||
    !validEncoder(v.encoderWindows) ||
    (source !== undefined &&
      (!record(source) || !validTimes(source.readMs, source.sentMs))) ||
    (match !== undefined &&
      (!record(match) || !validTimes(match.sentMs, match.returnedMs)))
  )
    return false
  const jitter = v.receiverJitter
  if (
    jitter !== undefined &&
    (!record(jitter) ||
      !uint(jitter.reports) ||
      !jitter.reports ||
      jitter.reports > 65535 ||
      !duration(jitter.meanMs) ||
      jitter.meanMs > 60000)
  )
    return false
  const c = v.opusCadence
  if (
    c !== undefined &&
    (!record(c) ||
      typeof c.firstPair !== 'boolean' ||
      (c.queueLive !== undefined && typeof c.queueLive !== 'boolean') ||
      !uint(c.intervals) ||
      !c.intervals ||
      c.intervals > 500 ||
      !uint(c.paced) ||
      c.paced > 501 ||
      ![
        c.firstHoldMs,
        c.secondInMs,
        c.secondOutMs,
        c.meanInDeviationMs,
        c.meanOutDeviationMs,
        c.meanHoldMs,
      ].every(duration))
  )
    return false
  if (!validDrops(v.discardedH264)) return false
  const rate = v.cameraRate
  if (
    rate !== undefined &&
    (!record(rate) ||
      !uint(rate.samples) ||
      !rate.samples ||
      ![rate.capture, rate.encode].every(
        (n) => Number.isFinite(n) && n >= 0 && n <= 240,
      ))
  )
    return false
  const live = v.liveFrames
  if (
    live !== undefined &&
    (!record(live) ||
      !v.presentation ||
      !validFrameCadence(live) ||
      ![
        live.atMs,
        live.intervals,
        live.maxGapMs,
        live.gaps250,
        live.excluded,
      ].every(uint) ||
      !live.intervals ||
      live.gaps250 > live.intervals ||
      live.maxGapMs > 3600000 ||
      live.maxGapMs >= 250 !== live.gaps250 > 0)
  )
    return false
  const observation = v.stall
  if (
    observation !== undefined &&
    (!record(observation) ||
      typeof observation.evidence !== 'string' ||
      ![
        observation.atMs,
        observation.spanMs,
        observation.sipPackets,
        observation.sipMissing,
        observation.localDrops,
        observation.received,
        observation.lost,
        observation.decoded,
      ].every(uint))
  )
    return false
  const sink = v.renderer
  if (
    sink !== undefined &&
    (!record(sink) ||
      !['video-element', 'native-sink'].includes(sink.stage) ||
      ![sink.frames, sink.firstMs, sink.maxGapMs].every(uint) ||
      !sink.frames)
  )
    return false
  const a = v.audio
  if (
    a !== undefined &&
    (!record(a) ||
      !validPackets(a.packets) ||
      ![a.samples, a.concealed, a.events].every(uint) ||
      !a.samples ||
      a.concealed > a.samples ||
      a.events > a.concealed)
  )
    return false
  const p = v.presentation
  return (
    p === undefined ||
    (record(p) &&
      !!v.writtenMs &&
      [p.atMs, p.uncertaintyMs, p.frameIndex].every(uint) &&
      p.frameIndex < 12 &&
      ((p.width === undefined && p.height === undefined) ||
        (uint(p.width) &&
          p.width > 0 &&
          p.width <= 16384 &&
          uint(p.height) &&
          p.height > 0 &&
          p.height <= 16384)) &&
      [
        p.answerActionMs,
        p.actionUncertaintyMs,
        p.actionToFrameMs,
        p.matchedWriteMs,
        p.receiveToRenderMs,
        p.decodeMs,
        p.callbackOrdinal,
      ].every(optional) &&
      (p.answerActionMs === undefined ||
        (!!v.acceptMs &&
          p.answerActionMs <= v.acceptMs &&
          (p.actionUncertaintyMs ?? 0) <= 251 &&
          (p.actionToFrameMs ?? 0) <= 15000)) &&
      (p.frameKind === undefined ||
        ['delta', 'idr', 'replay'].includes(p.frameKind)) &&
      (p.matchedWriteMs === undefined ||
        (p.matchedWriteMs >= v.writtenMs && p.matchedWriteMs <= p.atMs)) &&
      p.atMs >= v.writtenMs &&
      p.uncertaintyMs <= 251 &&
      optional(p.skippedCallbacks) &&
      (p.fromPrompt === undefined || typeof p.fromPrompt === 'boolean') &&
      optional(p.gapMs))
  )
}
export function validDetails(d: FlowDetails, reserve?: Reserve) {
  if (
    d.restoredCameraSets !== undefined &&
    typeof d.restoredCameraSets !== 'boolean'
  )
    return false
  const sync = d.firstPictureSync
  if (
    sync !== undefined &&
    (!record(sync) ||
      !uint(sync.waitMs) ||
      !['matched-opus', 'video', 'deadline'].includes(sync.reason))
  )
    return false
  const h = d.handoff
  if (
    h !== undefined &&
    (!record(h) ||
      typeof h.split !== 'boolean' ||
      (h.waitingRtp !== undefined &&
        (!record(h.waitingRtp) ||
          h.evidence !== 'sender-pause' ||
          !uint(h.waitingRtp.beforeMs) ||
          !uint(h.waitingRtp.afterMs))) ||
      (h.evidence !== undefined && typeof h.evidence !== 'string') ||
      (h.answerAction !== undefined &&
        (!record(h.answerAction) ||
          ![
            h.answerAction.beforeMs,
            h.answerAction.afterMs,
            h.answerAction.uncertaintyMs,
          ].every(uint) ||
          h.answerAction.uncertaintyMs > 502)) ||
      !uint(h.beforeAnswerMs) ||
      !uint(h.afterAnswerMs))
  )
    return false
  const g = d.wireGap
  const a = d.agentAudio
  const p = d.playout
  return (
    (p === undefined || (record(p) && leg(p.caller) && leg(p.recipient))) &&
    (reserve === undefined ||
      (record(reserve) &&
        [reserve.targetMs, reserve.depthMs, reserve.lateMs].every(uint))) &&
    (a === undefined ||
      (record(a) &&
        [a.firstInMs, a.secondGapMs, a.secondWriteGapMs].every(uint) &&
        optional(a.firstOutMs) &&
        typeof a.second === 'boolean' &&
        typeof a.consecutive === 'boolean')) &&
    (g === undefined ||
      (record(g) &&
        [
          g.startMs,
          g.endMs,
          g.audioPackets,
          g.senderReports,
          g.videoBefore,
          g.clockTicks,
          g.localEvictions,
        ].every(uint) &&
        g.endMs >= g.startMs &&
        optional(g.socketDrops) &&
        (g.sender === undefined ||
          (record(g.sender) &&
            [g.sender.packets, g.sender.octets, g.sender.afterMs].every(uint) &&
            g.sender.afterMs <= g.endMs - g.startMs)) &&
        [g.lastMarked, g.sameSource, g.samePeer].every(
          (b) => typeof b === 'boolean',
        ) &&
        (g.inProgress === undefined || typeof g.inProgress === 'boolean') &&
        (g.sequenceStep === undefined ||
          (Number.isSafeInteger(g.sequenceStep) &&
            g.sequenceStep >= -32768 &&
            g.sequenceStep <= 32767))))
  )
}

export const milliseconds = (n?: number | null) =>
  n == null
    ? '—'
    : n.toLocaleString('en-US', { maximumFractionDigits: 3 }) + ' ms'
export function diff(start?: number, end?: number) {
  return start && end && end >= start ? end - start : null
}
export type SummaryMetric = { n: number; meanMs?: number; p95Ms?: number }
type Group = {
  calls: number
  earliestMs?: number
  latestMs?: number
  metrics: Record<string, SummaryMetric>
}
export type FlowSummary = {
  retained?: boolean
  queue: Group
  direct: Group
  limit: number
  minimumP95: number
}
export function isSummary(raw: unknown): raw is FlowSummary {
  if (!record(raw)) return false
  const d = raw as FlowSummary
  const value = (v: unknown) =>
    typeof v === 'number' && Number.isFinite(v) && v >= 0
  return (
    (d.retained === undefined || typeof d.retained === 'boolean') &&
    uint(d.limit) &&
    uint(d.minimumP95) &&
    d.minimumP95 > 0 &&
    [d.queue, d.direct].every(
      (g) =>
        record(g) &&
        uint(g.calls) &&
        g.calls <= d.limit &&
        optional(g.earliestMs) &&
        optional(g.latestMs) &&
        record(g.metrics) &&
        Object.values(g.metrics).every(
          (m) =>
            record(m) &&
            uint(m.n) &&
            m.n <= g.calls &&
            (m.n > 0 ? value(m.meanMs) : m.meanMs === undefined) &&
            (m.n >= d.minimumP95 ? value(m.p95Ms) : m.p95Ms === undefined),
        ),
    )
  )
}
