import { afterEach, expect, it, vi } from 'vitest'
import { graphWindow } from './graph-history'
import { fetchJson } from '@/lib/http-client'

vi.mock('@/lib/http-client', () => ({
  resolveGatewayApiBaseUrl: () => '/api',
  fetchJson: vi.fn(),
}))
afterEach(() => vi.resetAllMocks())
const point = (time: number) => ({
  time,
  bytes: [1, 2, 3, 4],
  rtt: 30,
  step: 1,
})
it('requests earlier counters separately and returns ascending graph samples', async () => {
  const mock = vi.mocked(fetchJson)
  mock
    .mockResolvedValueOnce({ items: [point(3000), point(2000)], more: true })
    .mockResolvedValueOnce({ items: [point(1000)], more: false })
  const signal = new AbortController().signal
  const result = await graphWindow('call', signal)
  expect(mock).toHaveBeenLastCalledWith(
    '/api/sessions/call/graph?before=2000',
    { signal },
  )
  expect(result.samples.map((p) => p.time)).toEqual([1000, 2000, 3000])
  expect(result.samples[0].p).toEqual({ bytes: [1, 2, 3, 4], rtt: 30 })
  expect(result.more).toBe(false)
})
it('limits long calls to four pages and keeps a cursor for older data', async () => {
  const mock = vi.mocked(fetchJson)
  for (let i = 5; i > 0; i--)
    mock.mockResolvedValueOnce({ items: [point(i * 1000)], more: i > 1 })
  const signal = new AbortController().signal
  const result = await graphWindow('call', signal)
  expect(result.more).toBe(true)
  expect(result.samples).toHaveLength(4)
  const earlier = await graphWindow('call', signal, result.samples[0].time)
  expect(earlier.samples[0].time).toBe(1000)
})
it('rejects duplicate timestamps rather than double counting counters', async () => {
  vi.mocked(fetchJson).mockResolvedValueOnce({
    items: [point(2000), point(2000)],
    more: false,
  })
  await expect(
    graphWindow('call', new AbortController().signal),
  ).rejects.toThrow('Invalid graph sample')
})
