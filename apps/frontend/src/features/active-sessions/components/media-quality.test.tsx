// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { MediaQuality } from './media-quality'
import type { ActiveSession } from '../types'

const sample = vi.hoisted(() => vi.fn())
vi.mock('../services/active-sessions-api', () => ({
  fetchSessionLiveDiagnostics: sample,
}))
const calls = ['direct', 'relay'].map(
  (actual, i) =>
    ({
      id: String(i),
      from: 'a',
      to: 'b',
      media: { Actual: actual },
    }) as ActiveSession,
)
const counter = { packets: 12, bytes: 1024, lost: 0, jitterMs: 3, frames: 10 }
const stats = (sessionId: string, rttMs: number) => ({
  sessionId,
  transport: { rttMs },
  sampledAtMs: Date.now(),
  audioIn: counter,
  audioOut: counter,
  videoIn: counter,
  videoOut: counter,
  sampledAt: new Date().toISOString(),
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  sample.mockReset()
})
it('only polls the selected session, discards stale replies and stops on hangup', async () => {
  vi.useFakeTimers()
  let finish = (_s: unknown) => {}
  sample
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve
        }),
    )
    .mockResolvedValue(stats('1', 36))
  const { rerender } = render(<MediaQuality sessions={calls} />)
  expect(screen.getByText('Direct RTP 1')).toBeTruthy()
  expect(screen.getByText('RTPengine 1')).toBeTruthy()
  expect(sample).not.toHaveBeenCalled()
  const select = screen.getByRole('combobox')
  fireEvent.change(select, { target: { value: '0' } })
  await act(async () => {
    fireEvent.change(select, { target: { value: '1' } })
    await Promise.resolve()
  })
  await act(async () => {
    finish(stats('0', 99))
    await Promise.resolve()
  })
  expect(screen.getByText(/36.0 ms/)).toBeTruthy()
  expect(screen.getAllByText(/Jitter N.A/)).toHaveLength(2)
  expect(screen.getAllByText(/N.A lost/)).toHaveLength(2)
  expect(screen.queryByText(/99.0 ms/)).toBeNull()
  await act(async () => {
    await vi.advanceTimersByTimeAsync(3100)
  })
  expect(sample.mock.calls).toEqual([['0'], ['1'], ['1']])
  rerender(<MediaQuality sessions={[]} />)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(6000)
  })
  expect(sample).toHaveBeenCalledTimes(3)
})

it('calculates rates from two samples and hides stale metrics on error', async () => {
  vi.useFakeTimers()
  const first = stats('0', 25)
  const next = {
    ...first,
    sampledAtMs: first.sampledAtMs + 3000,
    videoIn: { ...counter, frames: 100, bytes: 376024 },
  }
  sample
    .mockResolvedValueOnce(first)
    .mockResolvedValueOnce(next)
    .mockRejectedValueOnce(Error('ended'))
  render(<MediaQuality sessions={calls} />)
  await act(async () => {
    fireEvent.change(screen.getByRole('combobox'), { target: { value: '0' } })
    await Promise.resolve()
  })
  await act(async () => {
    await vi.advanceTimersByTimeAsync(3000)
  })
  expect(screen.getByText(/1000.0 kbps.*30.0 FPS/)).toBeTruthy()
  await act(async () => {
    await vi.advanceTimersByTimeAsync(3000)
  })
  expect(screen.getByRole('status').textContent).toContain('unavailable')
  expect(screen.queryByText(/30.0 FPS/)).toBeNull()
})
