import type { SessionStats } from './types'

type Totals = {
  frames: number
  packets: number
  bytes: number
  lost: number
  gaps: number
  rr: boolean
}
function totals(value: unknown): Totals | undefined {
  if (!value || typeof value !== 'object') return
  const v = value as Totals
  if (
    typeof v.rr === 'boolean' &&
    [v.frames, v.packets, v.bytes, v.lost, v.gaps].every(
      (n) => Number.isSafeInteger(n) && n >= 0,
    )
  )
    return v
}
function rates(
  prev: Totals | undefined,
  next: Totals | undefined,
  seconds: number,
) {
  if (!prev || !next || seconds <= 0) return
  const packets = next.packets - prev.packets
  const lost = next.lost - prev.lost
  const frames = next.frames - prev.frames
  const bytes = next.bytes - prev.bytes
  const gaps = next.gaps - prev.gaps
  if (Math.min(packets, frames, bytes, gaps) < 0) return
  return {
    fps: +(frames / seconds).toFixed(1),
    bitrate: Math.round((bytes * 8) / seconds / 1000),
    loss:
      prev.rr === next.rr && lost >= 0 && packets + lost > 0
        ? +((100 * lost) / (packets + lost)).toFixed(2)
        : null,
    gaps,
  }
}
export function videoHistory(
  samples: Array<Pick<SessionStats, 'timestamp' | 'data'>>,
) {
  const rows = samples
    .map((sample) => {
      const q = sample.data?.videoQuality as Record<string, unknown> | undefined
      return {
        time: Date.parse(sample.timestamp),
        rx: totals(q?.in),
        tx: totals(q?.out),
      }
    })
    .filter((r) => Number.isFinite(r.time))
    .sort((a, b) => a.time - b.time)
  return rows.slice(1).flatMap((row, i) => {
    const prev = rows[i]
    const seconds = (row.time - prev.time) / 1000
    const rx = rates(prev.rx, row.rx, seconds)
    const tx = rates(prev.tx, row.tx, seconds)
    return rx || tx ? [{ time: row.time, rx, tx }] : []
  })
}
