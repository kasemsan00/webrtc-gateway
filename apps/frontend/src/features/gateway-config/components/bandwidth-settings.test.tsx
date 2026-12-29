import { afterEach, expect, it, vi } from 'vitest'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { BandwidthSettings } from './bandwidth-settings'
import { fetchJson } from '@/lib/http-client'

vi.mock('@/lib/http-client', () => ({
  resolveGatewayApiBaseUrl: () => '/api',
  HttpError: Error,
  fetchJson: vi.fn(),
}))
afterEach(() => {
  cleanup()
  vi.resetAllMocks()
})
const policy = {
  revision: 7,
  abr: true,
  pacing: true,
  adaptiveRtx: true,
  recoverIdr: true,
  fastRecovery: true,
  agentHeight: 720,
  agentFps: 30,
  agentMotion: true,
  minKbps: 140,
  maxKbps: 4000,
  audioKbps: 80,
  repairPercent: 15,
  repairKbps: 400,
  retryMs: 60,
  ageMs: 500,
  retries: 2,
  burst: 6000,
  liveSeconds: 1,
  liveLimit: 100,
  pathEvery: 1,
  pathRetentionDays: 0,
  graphSeconds: 1,
  graphFineDays: 30,
  graphRollupSeconds: 15,
  graphDays: 90,
  diagnosticsDays: 30,
  lossPercent: 5,
  severePercent: 15,
  cleanReports: 3,
  growthPercent: 20,
  timeoutSeconds: 6,
}

it('shows the live call and validates limits before applying the current revision', async () => {
  const mock = vi.mocked(fetchJson)
  mock.mockImplementation((url, opts) => {
    if (url.endsWith('/live'))
      return Promise.resolve([
        {
          id: 'client',
          agent: 'agent',
          phase: 'recovering',
          audioJitterMs: 7.35,
          audioLossPct: 0,
          deliveredKbps: 385,
          transportLossPct: null,
          droppedFrames: 2,
          targetKbps: 300,
          videoKbps: 280,
          paceKbps: 360,
          lossPercent: 0,
          repairs: 5,
          limited: 12,
          paced: 80,
          idrRequests: 1,
        },
      ])
    return Promise.resolve({
      available: true,
      defaults: policy,
      policy:
        opts?.method === 'PUT'
          ? { ...policy, revision: 8, agentFps: 24 }
          : policy,
    })
  })
  render(<BandwidthSettings />)
  fireEvent.click(screen.getByText('Video bandwidth'))
  await screen.findByText('recovering')
  screen.getByText('7.3 ms')
  screen.getByText('0.00%')
  screen.getByText('385 kbps')
  screen.getByText('—')
  screen.getByLabelText('Sample every N ticks')
  const min = await screen.findByLabelText('Minimum video · kbps')
  const save = screen.getByText('Save & apply')
  screen.getByText(/Every 1 s for 30 days, then every 15 s until day 90/)
  const days = screen.getByLabelText('Total graph retention · days')
  fireEvent.change(days, { target: { value: '20' } })
  expect(save.hasAttribute('disabled')).toBe(true)
  fireEvent.change(days, { target: { value: '30' } })
  screen.getByText(/without downsampling/)
  fireEvent.change(min, { target: { value: '10' } })
  expect(save.hasAttribute('disabled')).toBe(true)
  fireEvent.click(screen.getByText('Restore defaults'))
  fireEvent.change(days, { target: { value: '30' } })
  fireEvent.change(screen.getByLabelText(/Agent frame rate ceiling/), {
    target: { value: '24' },
  })
  fireEvent.click(save)
  await waitFor(() =>
    expect(screen.getByRole('status').textContent).toContain('Revision 8'),
  )
  expect(mock).toHaveBeenCalledWith(
    expect.stringContaining('/config/bandwidth'),
    expect.objectContaining({
      method: 'PUT',
      body: JSON.stringify({ ...policy, graphDays: 30, agentFps: 24 }),
    }),
  )
})
