import { afterEach, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { combineSamples, useLiveSession } from './live-session'
import type { SessionOverview } from '../types'
import type { Pulse } from '@/features/incidents/model'
import { subscribeAuthenticatedSse } from '@/lib/sse-subscriber'

const close = vi.hoisted(() => vi.fn())
vi.mock('@/lib/sse-subscriber', () => ({
  subscribeAuthenticatedSse: vi.fn(() => close),
}))
vi.mock('@/lib/http-client', () => ({
  fetchJson: vi.fn(() => Promise.resolve({ events: [], now: 1234 })),
  resolveGatewayApiBaseUrl: () => '/api',
}))
afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})
function Demo({ ended = false }) {
  const live = useLiveSession({
    sessionId: 'call',
    liveState: 'active',
    endedAt: ended ? 'done' : undefined,
  } as SessionOverview)
  return live.bar
}
it('closes the observer on pause and hangup and resumes on demand', async () => {
  const view = render(<Demo />)
  await act(async () => {
    await Promise.resolve()
    vi.mocked(subscribeAuthenticatedSse).mock.calls[0][0].onEvent({
      time: 100000,
      p: { bytes: [0, 0, 0, 0] },
      pli: 7,
    })
  })
  expect(screen.getByText('PLI 7')).toBeTruthy()
  fireEvent.click(screen.getByText('Pause'))
  expect(close).toHaveBeenCalledTimes(1)
  await act(async () => {
    await Promise.resolve()
    fireEvent.click(screen.getByText('Resume'))
  })
  expect(subscribeAuthenticatedSse).toHaveBeenCalledTimes(2)
  view.rerender(<Demo ended />)
  expect(close).toHaveBeenCalledTimes(2)
})
it('merges time ordered samples with a bounded window and prefers live counters', () => {
  const point = (time: number, n = 0) => ({
    time,
    p: { bytes: [n, 0, 0, 0] } as Pulse,
  })
  expect(
    combineSamples(
      [point(1), point(70000)],
      [point(70000, 5), point(60000)],
      1,
    ),
  ).toEqual([point(60000), point(70000, 5)])
})
