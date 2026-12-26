import { describe, expect, it } from 'vitest'
import { recoveryFromStats, recoveryWindows } from './route-recovery'

const change = { time: 6000, label: 'Video source changed · a → b' }
const previous = {
  time: 1000,
  recovery: { gaps: 1, clientAt: 980, freezes: 2, frozenMs: 81 },
}
const current = {
  time: 6000,
  recovery: { gaps: 2, requestMs: 5299, keyframeMs: 5071 },
}
const next = {
  time: 11000,
  recovery: {
    gaps: 3,
    requestMs: 5299,
    keyframeMs: 6345,
    clientAt: 10300,
    freezes: 3,
    frozenMs: 638,
  },
}

describe('route and video recovery', () => {
  it('groups simultaneous changes and compares cumulative client counters', () => {
    const w = recoveryWindows(
      [previous, current, next],
      [change, { time: 6000, label: 'Route changed · direct → relay' }],
    )
    expect(w).toHaveLength(1)
    expect(w[0]).toMatchObject({
      freezes: 1,
      frozenMs: 557,
      gaps: 2,
      delay: 1046,
      keyframe: 6345,
    })
  })
  it('does not count missing, stale or reset counters as zero', () => {
    for (const point of [
      current,
      { ...current, recovery: { gaps: 0, clientAt: 500, freezes: 3 } },
      { ...current, recovery: { clientAt: 5500, freezes: 0 } },
    ]) {
      const w = recoveryWindows([previous, point], [change])[0]
      expect(w.freezes).toBeUndefined()
      expect(w.delay).toBeUndefined()
    }
  })
  it('isolates adjacent changes and excludes audio-only transitions', () => {
    const w = recoveryWindows(
      [previous, current, next],
      [
        { time: 1000, label: 'Audio source changed · a → b' },
        change,
        { time: 11000, label: 'Video destination changed · a → b' },
      ],
    )
    expect(w).toHaveLength(2)
    expect(w[0].until).toBe(6000)
    expect(w[0].delay).toBeUndefined()
    expect(w[1].request).toBeUndefined()
  })
  it('retains sampled PLI/FIR but does not pair a generic request across legs', () => {
    const r = recoveryFromStats({
      lastPliSentAt: new Date(5100).toISOString(),
      lastKeyframeAt: new Date(5310).toISOString(),
      data: {
        videoQuality: {
          insights: {
            Client: { At: 5700, Video: { Freezes: 2, FrozenMs: 81 } },
          },
          downlink: { written: { gaps: 1 } },
        },
      },
    })
    expect(r).toMatchObject({
      requestMs: 5100,
      genericRequest: true,
      keyframeMs: 5310,
    })
    const w = recoveryWindows(
      [previous, { time: 6000, recovery: r }],
      [change],
    )[0]
    expect(w.freezes).toBe(0)
    expect(w.delay).toBeUndefined()
  })
})
