import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'

import type { Pulse } from '@/features/incidents/model'
import type { SessionOverview, SessionStats } from '../types'

import { CaseReview, bitrate } from './case-review'
import {
  ChartTooltipContent,
  convertBitrate,
  formatBitrateValue,
} from './chart-controls'
import { VideoHistoryPanel } from './video-history-panel'

function makePulse(bytes: Array<number>, rtt: number): Pulse {
  return {
    held: false,
    remoteHeld: false,
    audioIn: 0,
    audioOut: 0,
    videoIn: 0,
    videoOut: 0,
    bytes,
    frames: [0, 0, 0, 0],
    audioGap: false,
    videoGap: false,
    reconnecting: false,
    rtt,
  }
}

function makeStats(
  id: number,
  sessionId: string,
  timestamp: string,
  data: Record<string, unknown>,
): SessionStats {
  return {
    id,
    sessionId,
    timestamp,
    pliSent: 0,
    pliResponse: 0,
    audioRtcpRr: 0,
    audioRtcpSr: 0,
    videoRtcpRr: 0,
    videoRtcpSr: 0,
    data,
  }
}

const mockFetchSessionEvents = vi.fn()
const mockFetchSessionStats = vi.fn()
const mockFetchClientDiagnosticSessionEvents = vi.fn()

vi.mock('recharts', async () => {
  const actual = await vi.importActual<typeof import('recharts')>('recharts')
  return {
    ...actual,
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => (
      <div data-testid="responsive-chart" style={{ width: 640, height: 320 }}>
        {children}
      </div>
    ),
  }
})

vi.mock('../services/session-detail-api', () => ({
  fetchSessionEvents: (...args: Array<unknown>) =>
    mockFetchSessionEvents(...args),
  fetchSessionStats: (...args: Array<unknown>) =>
    mockFetchSessionStats(...args),
}))

vi.mock(
  '@/features/client-diagnostics/services/client-diagnostics-api',
  () => ({
    fetchClientDiagnosticSessionEvents: (...args: Array<unknown>) =>
      mockFetchClientDiagnosticSessionEvents(...args),
  }),
)

beforeEach(() => {
  mockFetchSessionEvents.mockReset()
  mockFetchSessionStats.mockReset()
  mockFetchClientDiagnosticSessionEvents.mockReset()
  mockFetchSessionEvents.mockResolvedValue({ items: [], total: 0 })
  mockFetchClientDiagnosticSessionEvents.mockResolvedValue({
    items: [],
    total: 0,
  })
})

afterEach(() => {
  cleanup()
})

describe('chart-controls helpers and tooltip', () => {
  it('converts and formats kbps and Mbps accurately', () => {
    expect(convertBitrate(45.3, 'kbps')).toBe(45.3)
    expect(convertBitrate(45.3, 'mbps')).toBe(0.045)
    expect(convertBitrate(1250, 'mbps')).toBe(1.25)
    expect(convertBitrate(null, 'mbps')).toBeNull()
    expect(convertBitrate(undefined, 'kbps')).toBeNull()

    expect(formatBitrateValue(45.3, 'kbps')).toBe('45.3 kbps')
    expect(formatBitrateValue(0.045, 'mbps')).toBe('0.045 Mbps')
  })

  it('renders dark-theme-safe popover tooltip classes with readable label and values', () => {
    const { container } = render(
      <ChartTooltipContent
        active
        label={1700000000000}
        labelFormatter={() => '17:03:21'}
        valueFormatter={(v) => formatBitrateValue(v, 'kbps')}
        payload={[
          { name: 'down', dataKey: 'down', value: 22.4, stroke: '#0284c7' },
          { name: 'up', dataKey: 'up', value: 45.3, stroke: '#d97706' },
        ]}
      />,
    )

    const box = container.firstElementChild
    expect(box?.className).toContain('bg-popover')
    expect(box?.className).toContain('text-popover-foreground')
    expect(box?.className).toContain('border-border')
    expect(screen.getByText('17:03:21')).toBeTruthy()
    expect(screen.getByText('22.4 kbps')).toBeTruthy()
    expect(screen.getByText('45.3 kbps')).toBeTruthy()
  })
})

describe('CaseReview chart unit toggle and fullscreen dialog', () => {
  const sampleStats: Array<SessionStats> = [
    makeStats(1, 'sess-1', '2026-12-25T10:00:00.000Z', {
      pulse: makePulse([0, 0, 0, 0], 25),
    }),
    makeStats(2, 'sess-1', '2026-12-25T10:00:05.000Z', {
      pulse: makePulse([14000, 28312, 625000, 312500], 30),
    }),
  ]

  const overview: SessionOverview = {
    sessionId: 'sess-1',
    direction: 'outbound',
    fromUri: 'sip:1001@pbx',
    toUri: 'sip:9999@pbx',
    sipCallId: 'call-1',
    authMode: 'trunk',
    sipUsername: '1001',
    finalState: 'ended',
    endReason: 'hangup',
    createdAt: '2026-12-25T09:59:58.000Z',
    endedAt: '2026-12-25T10:00:10.000Z',
    videoRejected: false,
  }

  it('computes bitrate series in both kbps and Mbps', () => {
    const samples = [
      { time: 0, p: makePulse([0, 0, 0, 0], 20) },
      { time: 5000, p: makePulse([625000, 312500, 1250000, 625000], 24) },
    ]
    const inKbps = bitrate(samples, 'kbps')
    const inMbps = bitrate(samples, 'mbps')
    expect(inKbps[1]).toMatchObject({
      down: 1000,
      up: 500,
      videoDown: 2000,
      videoUp: 1000,
    })
    expect(inMbps[1]).toMatchObject({
      down: 1,
      up: 0.5,
      videoDown: 2,
      videoUp: 1,
    })
  })

  it('switches between kbps and Mbps and opens fullscreen chart dialog', async () => {
    mockFetchSessionStats.mockResolvedValue({
      items: sampleStats,
      total: sampleStats.length,
    })

    render(<CaseReview overview={overview} />)

    await waitFor(() =>
      expect(screen.getByText(/RTP bitrate · kbps/)).toBeTruthy(),
    )

    fireEvent.click(screen.getByRole('button', { name: 'Mbps' }))
    expect(screen.getByText(/RTP bitrate · Mbps/)).toBeTruthy()

    fireEvent.click(
      screen.getByRole('button', {
        name: 'Expand call analysis chart to fullscreen',
      }),
    )

    const dialog = screen.getByRole('dialog')
    expect(within(dialog).getByText('RTP bitrate · Mbps')).toBeTruthy()

    fireEvent.click(within(dialog).getByRole('button', { name: 'kbps' }))
    expect(within(dialog).getByText('RTP bitrate · kbps')).toBeTruthy()
  })
})

describe('VideoHistoryPanel bitrate unit toggle and fullscreen dialog', () => {
  const samples: Array<SessionStats> = [
    makeStats(1, 'sess-2', '2026-12-25T10:00:00.000Z', {
      videoQuality: {
        in: {
          frames: 0,
          packets: 0,
          bytes: 0,
          lost: 0,
          gaps: 0,
          rr: true,
        },
        out: {
          frames: 0,
          packets: 0,
          bytes: 0,
          lost: 0,
          gaps: 0,
          rr: true,
        },
      },
    }),
    makeStats(2, 'sess-2', '2026-12-25T10:00:02.000Z', {
      videoQuality: {
        in: {
          frames: 60,
          packets: 200,
          bytes: 250000,
          lost: 0,
          gaps: 0,
          rr: true,
        },
        out: {
          frames: 60,
          packets: 180,
          bytes: 125000,
          lost: 0,
          gaps: 0,
          rr: true,
        },
      },
    }),
  ]

  it('toggles bitrate heading between kbps and Mbps and opens fullscreen dialog', () => {
    render(<VideoHistoryPanel samples={samples} />)

    expect(screen.getByText('RTP bitrate (kbps)')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Mbps' }))
    expect(screen.getByText('RTP bitrate (Mbps)')).toBeTruthy()

    fireEvent.click(
      screen.getByRole('button', {
        name: 'Expand RTP bitrate (Mbps) chart to fullscreen',
      }),
    )

    const dialog = screen.getByRole('dialog')
    expect(within(dialog).getByText('RTP bitrate (Mbps)')).toBeTruthy()
    fireEvent.click(within(dialog).getByRole('button', { name: 'kbps' }))
    expect(within(dialog).getByText('RTP bitrate (kbps)')).toBeTruthy()
  })
})
