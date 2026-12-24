import { expect, it } from 'vitest'
import { issues, timing, type Pulse } from './model'
import { report, bitrate } from '../session-detail/components/case-review'
import { hasCall, ownedCalls, type WSClient } from '../ws-clients/types'
import { readiness } from '../trunk/components/trunk-clients'
import type { Trunk } from '../trunk/types'

it('separates readiness, connectivity and multiple owned calls', () => {
  const t = { isRegistered: true, enabled: true } as Trunk
  const c = {
    sessionId: 'a',
    sessionIds: ['a', 'b'],
    callState: 'active',
    availability: 'idle',
  } as WSClient
  expect(readiness(t, [])).toBe('No linked client')
  expect(readiness({ ...t, pushContactReady: true }, [])).toBe(
    'Push contact only',
  )
  expect(readiness(t, null)).toBe('WS unavailable')
  expect(hasCall(c)).toBe(true)
  expect(ownedCalls(c)).toEqual(['a', 'b'])
  expect(readiness(t, [c])).toBe('In call')
})
it('handles missing answer, counter reset and simultaneous signals', () => {
  expect(timing(undefined, '2026-12-24')).toBe('—')
  expect(timing('2026-12-24T10:00:12Z', '2026-12-24T10:00:42Z')).toBe('0m 30s')
  expect(issues({ audioGap: true, reconnecting: true })).toMatch(
    /Audio gap.*Reconnecting/,
  )
  const p = (bytes: number[]) => ({ bytes }) as Pulse
  const data = bitrate([
    { time: 0, p: p([1, 3, 4, 5]) },
    { time: 1000, p: p([1001, 2, 4, 5]) },
  ])
  expect(data[1].down).toBe(8)
  expect(data[1].up).toBeNull()
})
it('omits SIP addresses, auth and payload text from exported summary', () => {
  const text = report({
    sessionId: 'sample',
    fromUri: 'PRIVATE',
    sipCallId: 'PRIVATE',
    sipUsername: 'PRIVATE',
    videoRejected: false,
    endReason: 'PRIVATE 0001',
    evidence: { outcome: 'failed' },
  })
  expect(text).not.toContain('PRIVATE')
  expect(text).toContain('Setup failed')
})
