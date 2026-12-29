export type AudioPackets = {
  received: number
  lost: number
  discarded?: number
}
type OpusRun = {
  packets: number
  skipped: number
  late: number
  clockSteps: number
  restarts: number
  maxGapMs: number
}
export type Bridge = {
  matched: boolean
  pendingPrompt: number
  inputChanged: boolean
  inputSeqStep: number
  inputTicks: number
  compared: boolean
  outputSeqStep: number
  outputTicks: number
  outputGapMs: number
  firstDelayMs: number
  writesFailed: number
  in: OpusRun
  out: OpusRun
}
export type CameraIdr = {
  packets: number
  payloadBytes: number
  pauses4: number
  maxPauseMs: number
  spanMs: number
  beforeMs?: number
}
type EncoderGroup = {
  windows: number
  frames: number
  keys: number
  packets: number
  bytes: number
  encodeMs: number
  sendMs?: number
  qp?: number
}
export type EncoderWindows = { withKey: EncoderGroup; withoutKey: EncoderGroup }
const nonnegative = (v: number) => Number.isFinite(v) && v >= 0
const count = (v: number) => Number.isSafeInteger(v) && v >= 0
function object(v: unknown) {
  return !!v && typeof v === 'object' && !Array.isArray(v)
}
export function validBridge(b?: Bridge) {
  if (b === undefined) return true
  if (
    !object(b) ||
    ![b.matched, b.inputChanged, b.compared].every(
      (x) => typeof x === 'boolean',
    ) ||
    ![b.inputSeqStep, b.outputSeqStep].every(
      (x) => Number.isSafeInteger(x) && x >= -32768 && x <= 32767,
    ) ||
    ![b.inputTicks, b.outputTicks].every(
      (x) => Number.isSafeInteger(x) && x >= -2147483648 && x <= 2147483647,
    ) ||
    ![b.pendingPrompt, b.writesFailed].every(count) ||
    b.pendingPrompt > 255 ||
    b.writesFailed > 25 ||
    ![b.firstDelayMs, b.outputGapMs].every(nonnegative) ||
    b.firstDelayMs > 500
  )
    return false
  return (
    [b.in, b.out].every(
      (r) =>
        object(r) &&
        [r.packets, r.skipped, r.late, r.clockSteps, r.restarts].every(count) &&
        r.packets <= 25 &&
        r.late + r.clockSteps + r.restarts <= r.packets &&
        nonnegative(r.maxGapMs),
    ) &&
    b.in.packets > 0 &&
    (!b.compared || b.out.packets > 0)
  )
}
export function validPackets(p?: AudioPackets) {
  return (
    p === undefined ||
    (object(p) &&
      count(p.received) &&
      p.received > 0 &&
      p.received <= 250000000 &&
      Number.isSafeInteger(p.lost) &&
      p.lost >= -p.received &&
      p.lost <= 250000000 &&
      (p.discarded === undefined ||
        (count(p.discarded) && p.discarded <= p.received)))
  )
}
export function validIDR(
  p: CameraIdr | undefined,
  max: number,
  packets: number,
) {
  return (
    p === undefined ||
    (object(p) &&
      [p.packets, p.payloadBytes, p.pauses4].every(count) &&
      p.packets > 0 &&
      p.packets <= packets &&
      p.pauses4 < p.packets &&
      p.payloadBytes >= p.packets &&
      nonnegative(p.maxPauseMs) &&
      p.maxPauseMs <= p.spanMs &&
      p.spanMs === max &&
      (p.beforeMs === undefined || nonnegative(p.beforeMs)))
  )
}
export function validEncoder(w?: EncoderWindows) {
  return (
    w === undefined ||
    (object(w) &&
      [w.withKey, w.withoutKey].every(
        (g) =>
          object(g) &&
          [g.windows, g.frames, g.keys, g.packets, g.bytes].every(count) &&
          g.windows <= 1000000 &&
          g.keys <= g.frames &&
          g.frames >= g.windows &&
          g.packets >= g.windows &&
          g.bytes >= g.windows &&
          nonnegative(g.encodeMs) &&
          g.encodeMs <= 2000 &&
          (g.sendMs === undefined ||
            (nonnegative(g.sendMs) && g.sendMs <= 6000)) &&
          (g.qp === undefined || (nonnegative(g.qp) && g.qp <= 51)),
      ) &&
      w.withKey.keys >= w.withKey.windows &&
      w.withoutKey.keys === 0)
  )
}
