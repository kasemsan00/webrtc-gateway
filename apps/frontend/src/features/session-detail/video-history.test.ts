import { expect, it } from 'vitest'
import { videoHistory } from './video-history'

function sample(second: number, n: number, rr = false) {
  const total = {
    frames: n * 60,
    bytes: n * 250000,
    packets: n * 99,
    lost: n,
    gaps: n,
    rr,
  }
  return {
    timestamp: new Date(second * 1000).toISOString(),
    data: { videoQuality: { in: total, out: total } },
  }
}
it('uses elapsed seconds and chronological order for both directions', () => {
  const [point] = videoHistory([sample(3, 2), sample(1, 1)])
  expect(point.rx).toEqual({ fps: 30, bitrate: 1000, loss: 1, gaps: 1 })
  expect(point.rx).toEqual(point.tx)
})
it('skips legacy records, resets and zero intervals', () => {
  expect(
    videoHistory([
      sample(1, 2),
      sample(2, 1),
      sample(2, 3),
      { timestamp: new Date(3000).toISOString() },
    ]),
  ).toEqual([])
})
it('omits loss across receiver report transitions', () => {
  expect(
    videoHistory([sample(1, 1), sample(2, 2, true)])[0].rx?.loss,
  ).toBeNull()
})
