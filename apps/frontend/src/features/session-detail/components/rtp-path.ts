export type PathSample = {
  time: number
  p: { bytes: ReadonlyArray<number> }
  path?: unknown
}
export type PathData = {
  queueVideo?: unknown
  rx: Array<Array<number>>
  tx: Array<number>
  j: Array<number | null>
  rr: Array<Array<number> | null>
  peer: Array<string>
  dest: Array<string>
  route: string
  asteriskSDP?: boolean
  udp: Array<number | null>
  q: Array<number>
  errors: Array<number>
  step: number
}
function list(value: unknown, n: number, check: (v: unknown) => boolean) {
  return Array.isArray(value) && value.length === n && value.every(check)
}
const num = (v: unknown) =>
  typeof v === 'number' && Number.isFinite(v) && v >= 0
const optional = (v: unknown) => v === null || num(v)
const text = (v: unknown) => typeof v === 'string' && v.length < 128
export function isPath(raw: unknown): raw is PathData {
  if (!raw || typeof raw !== 'object') return false
  const v = raw as Partial<PathData>
  return (
    list(v.rx, 4, (x) => list(x, 7, num)) &&
    list(v.tx, 2, num) &&
    list(v.j, 4, optional) &&
    list(v.rr, 4, (x) => x === null || list(x, 2, num)) &&
    list(v.peer, 2, text) &&
    list(v.dest, 2, text) &&
    text(v.route) &&
    list(v.udp, 2, optional) &&
    list(v.q, 4, num) &&
    list(v.errors, 2, num) &&
    num(v.step) &&
    !!v.step
  )
}
export function pathSeries(
  samples: ReadonlyArray<PathSample>,
  video: boolean,
  down: boolean,
) {
  const m = video ? 1 : 0
  const src = down ? m : m + 2
  const dst = down ? m + 2 : m
  const data = samples.filter(
    (s): s is PathSample & { path: PathData } =>
      Number.isFinite(s.time) && isPath(s.path),
  )
  return data.map((s, i) => {
    const v = s.path,
      prev = i === 0 ? s : data[i - 1],
      old = prev.path
    const dt = s.time - prev.time
    const contiguous = dt > 0 && dt <= 1.6 * Math.max(v.step, old.step)
    const rx = v.rx[src],
      before = old.rx[src]
    const delta = (k: number) =>
      contiguous && rx[k] >= before[k] ? rx[k] - before[k] : null
    const rate = (n: number) =>
      contiguous && Number.isFinite(n) && n >= 0 ? (n * 8) / dt : null
    const egress = down
      ? s.p.bytes[2 * m] - prev.p.bytes[2 * m]
      : v.tx[m] - old.tx[m]
    const gap = delta(2)
    const received = (delta(1) ?? 0) - (delta(4) ?? 0) - (delta(5) ?? 0)
    const expected = Math.max(0, received) + (gap ?? 0)
    const loss =
      gap !== null && expected > 0 && delta(6) === 0
        ? (gap * 100) / expected
        : null
    const rr = v.rr[dst]
    const udp =
      down && contiguous && v.udp[m] != null && old.udp[m] != null
        ? Math.max(0, v.udp[m] - old.udp[m])
        : null
    return {
      time: s.time,
      inRate: rate(delta(0) ?? NaN),
      outRate: rate(egress),
      inLoss: loss,
      outLoss: rr?.[0] ?? null,
      inJitter: v.j[src],
      outJitter: rr?.[1] ?? null,
      gap,
      udp,
      late: delta(5),
      duplicate: delta(4),
      reordered: delta(3),
      resets: delta(6),
      peer: down ? v.peer[m] : v.dest[m],
      route: v.route,
      asteriskSDP: v.asteriskSDP === true && v.route === 'matched',
      drops:
        contiguous && down && video ? Math.max(0, v.q[3] - old.q[3]) : null,
      delay: down && video ? v.q[2] : null,
      peak: down && video ? v.q[1] : null,
      errors: contiguous
        ? Math.max(0, v.errors[down ? 1 : 0] - old.errors[down ? 1 : 0])
        : null,
    }
  })
}
export type PathPoint = ReturnType<typeof pathSeries>[number]
export function signals(p: PathPoint) {
  const flags = []
  if (p.udp) flags.push('UDP socket overflow')
  if (p.resets) flags.push('RTP source or sequence reset')
  if (p.gap && !p.resets) flags.push('Ingress sequence gaps')
  if (p.drops) flags.push('Video queue evictions')
  if (p.errors) flags.push('Write errors on this leg')
  if (p.outLoss != null && p.outLoss > 0) flags.push('Receiver reported loss')
  return flags
}
