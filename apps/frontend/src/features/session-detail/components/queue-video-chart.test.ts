import { expect, it } from 'vitest'
import { queueSeries } from './queue-video-chart'

const row = (
  time: number,
  waitingBytes: number,
  agentBytes: number,
  agentMs?: number,
) => ({
  time,
  p: { bytes: [0, 0, 0] },
  path: {
    rx: Array.from({ length: 4 }, () => Array(7).fill(0)),
    tx: [0, 0],
    j: [0, 0, 0, 0],
    rr: [null, null, null, null],
    peer: ['', ''],
    dest: ['', ''],
    route: 'direct',
    udp: [0, 0],
    q: [0, 0, 0, 0],
    errors: [0, 0],
    step: 5000,
    queueVideo: {
      firstMs: 1000,
      waitingBytes,
      agentBytes,
      agentMs,
    },
  },
})
it('splits each interval at the first agent RTP without averaging across sources', () => {
  const d = queueSeries([
    row(3000, 25000, 0),
    row(8000, 50000, 300000, 5000),
    row(13000, 50000, 925000, 5000),
  ])
  expect(d?.rows).toEqual([
    { time: 1000, waiting: 100, agent: null },
    { time: 3000, waiting: 100, agent: null },
    { time: 5000, waiting: 100, agent: 800 },
    { time: 8000, waiting: null, agent: 800 },
    { time: 13000, waiting: null, agent: 1000 },
  ])
})
it('shows no inferred queue on historical records or malformed evidence', () => {
  expect(queueSeries([{ time: 2000, p: { bytes: [0] } }])).toBeUndefined()
  expect(queueSeries([row(2000, -1, 0)])).toBeUndefined()
  expect(queueSeries([row(3500, 100, 200, 500)])).toBeUndefined()
  expect(
    queueSeries([row(3000, 500, 0), row(18000, 1200, 1300, 7500)])?.rows.at(-1)
      ?.agent,
  ).toBeNull()
})

it('preserves clock observations without requiring them on older calls', () => {
  const r = row(5000, 30000, 0)
  const meta = { clockChecked: true, correctedHz: 8000, earlyMs: 950 }
  Object.assign(r.path.queueVideo, meta)
  expect(queueSeries([r])?.last).toMatchObject(meta)
  Object.assign(r.path.queueVideo, { earlyMs: -1 })
  expect(queueSeries([r])).toBeUndefined()
})
