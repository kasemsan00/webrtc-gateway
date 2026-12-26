import type { SessionStats } from '../types'

export type Recovery = {
  requestMs?: number
  keyframeMs?: number
  gaps?: number
  clientAt?: number
  freezes?: number
  frozenMs?: number
  genericRequest?: boolean
}

function field(v: unknown, k: string): unknown {
  if (v && typeof v === 'object' && k in v)
    return (v as Record<string, unknown>)[k]
  return undefined
}
function metric(v: unknown) {
  return typeof v === 'number' && Number.isFinite(v) && v >= 0 ? v : undefined
}

export function recoveryFromStats(
  row: Pick<SessionStats, 'data' | 'lastPliSentAt' | 'lastKeyframeAt'>,
): Recovery {
  const quality = row.data?.videoQuality
  const client = field(field(quality, 'insights'), 'Client')
  const video = field(client, 'Video')
  const written = field(field(quality, 'downlink'), 'written')
  const sip = metric(row.data?.sipRequestMs)
  return {
    requestMs: sip ?? metric(Date.parse(row.lastPliSentAt ?? '')),
    genericRequest: sip === undefined,
    keyframeMs: metric(Date.parse(row.lastKeyframeAt ?? '')),
    clientAt: metric(field(client, 'At')),
    gaps: metric(field(written, 'gaps')),
    freezes: metric(field(video, 'Freezes')),
    frozenMs: metric(field(video, 'FrozenMs')),
  }
}

type Change = { time: number; label: string }
type Point = { time: number; recovery?: Recovery }
function delta(old: unknown, next: unknown) {
  const a = metric(old),
    b = metric(next)
  return a === undefined || b === undefined || b < a ? undefined : b - a
}
function fresh(p: Point) {
  const at = metric(p.recovery?.clientAt)
  return at !== undefined && at <= p.time + 500 && p.time - at <= 5000
}

// A route transition happened between observations. Include that interval
// and up to 5 s afterwards, never cross into the next observed change.
export function recoveryWindows(
  samples: ReadonlyArray<Point>,
  changes: ReadonlyArray<Change>,
) {
  const groups: Array<{ time: number; labels: Array<string> }> = []
  for (const change of changes) {
    if (!/^(Route|Video (source|destination)) changed/.test(change.label))
      continue
    let group = groups.at(-1)
    if (!group || group.time !== change.time) {
      group = { time: change.time, labels: [] }
      groups.push(group)
    }
    group.labels.push(change.label)
  }
  let cursor = 0
  return groups.map((group, index) => {
    const { time, labels } = group
    while (cursor < samples.length && samples[cursor].time < time) cursor++
    const prev = cursor > 0 ? samples[cursor - 1] : undefined
    const start = prev?.time ?? time
    const next = groups.at(index + 1)
    let last = cursor
    while (
      last + 1 < samples.length &&
      samples[last + 1].time <= time + 5000 &&
      (!next || samples[last + 1].time < next.time)
    )
      last++
    const end = samples.at(last)
    const valid =
      !!prev &&
      !!end &&
      start < time &&
      end.time >= time &&
      time - start <= 15000
    let request: number | undefined
    let keyframe: number | undefined
    let generic = false
    let firstKey: number | undefined
    let lastClient: Point | undefined
    if (valid) {
      for (let i = cursor; i <= last; i++) {
        const sample = samples[i]
        const r = sample.recovery
        if (!r) continue
        const sent = metric(r.requestMs)
        const key = metric(r.keyframeMs)
        // Use the first *observed* pair. Older snapshots only retained a
        // combined PLI/FIR timestamp (either side), not a SIP-specific one.
        if (
          sent !== undefined &&
          sent > start &&
          sent <= sample.time + 100 &&
          request === undefined
        ) {
          request = sent
          generic = !!r.genericRequest
        }
        if (key !== undefined && key > start && key <= sample.time + 100) {
          firstKey ??= key
          if (request !== undefined && key >= request) keyframe ??= key
        }
        if (fresh(sample)) lastClient = sample
      }
    }
    const client =
      valid &&
      fresh(prev) &&
      lastClient &&
      (lastClient.recovery?.clientAt ?? 0) > (prev.recovery?.clientAt ?? 0)
    return {
      time,
      labels,
      start,
      until: end?.time ?? time,
      valid,
      request,
      generic,
      keyframe: keyframe ?? firstKey,
      delay:
        request !== undefined && keyframe !== undefined && !generic
          ? keyframe - request
          : undefined,
      gaps: valid ? delta(prev.recovery?.gaps, end.recovery?.gaps) : undefined,
      freezes: client
        ? delta(prev.recovery?.freezes, lastClient?.recovery?.freezes)
        : undefined,
      frozenMs: client
        ? delta(prev.recovery?.frozenMs, lastClient?.recovery?.frozenMs)
        : undefined,
    }
  })
}
