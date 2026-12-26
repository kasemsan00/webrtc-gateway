import { expect, it } from 'vitest'
import { routeEvents } from './route-diagnostics'

it('keeps peer changes separate from reported route changes', () => {
  const sample = (time: number, route: string, peer: string) => ({
    time,
    path: {
      route,
      peer: [peer, ''],
      dest: ['', ''],
      step: 1,
      rx: Array(4).fill(Array(7).fill(0)),
      tx: [0, 0],
      j: Array(4).fill(null),
      rr: Array(4).fill(null),
      udp: [null, null],
      q: [0, 0, 0, 0],
      errors: [0, 0],
    },
  })
  const events = routeEvents([
    sample(1, 'direct', 'a'),
    sample(2, 'unknown', 'b'),
    sample(3, 'relay', 'b'),
  ])
  expect(events.map((e) => e.label)).toEqual([
    'Audio source changed · a → b',
    'Route changed · direct → relay',
  ])
})
