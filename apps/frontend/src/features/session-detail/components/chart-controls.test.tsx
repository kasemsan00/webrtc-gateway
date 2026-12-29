import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cloneElement, isValidElement } from 'react'
import { rttLevel } from './ice-rtt'

import {
  CaseReview,
  bitrate,
  formatCaseReviewTooltipValue,
} from './case-review'
import {
  ChartTooltipContent,
  convertBitrate,
  formatBitrateValue,
} from './chart-controls'
import { VideoHistoryPanel } from './video-history-panel'
import type * as Recharts from 'recharts'
import type { ComponentProps, ReactElement, ReactNode } from 'react'
import type { SessionOverview, SessionStats } from '../types'
import type { Pulse } from '@/features/incidents/model'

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

const mockGraph = vi.fn()
vi.mock('@/lib/http-client', () => ({
  resolveGatewayApiBaseUrl: () => '/api',
  fetchJson: (...args: Array<unknown>) => mockGraph(...args),
}))
const mockFetchSessionEvents = vi.fn()
const mockFetchSessionStats = vi.fn()
const mockFetchClientDiagnosticSessionEvents = vi.fn()

type RecordedLine = {
  dataKey?: string | number
  name?: string | number
  yAxisId?: string | number
  stroke?: string
  strokeDasharray?: string | number
}

type RecordedYAxis = {
  yAxisId?: string | number
  orientation?: string
  tickFormatter?: (value: unknown) => string
}

const recordedLines: Array<RecordedLine> = []
const recordedYAxes: Array<RecordedYAxis> = []

vi.mock('recharts', async () => {
  const actual = await vi.importActual<typeof Recharts>('recharts')
  return {
    ...actual,
    ResponsiveContainer: ({ children }: { children?: ReactNode }) => (
      <div data-testid="responsive-chart" style={{ width: 640, height: 320 }}>
        {isValidElement(children)
          ? cloneElement(
              children as ReactElement<{ width?: number; height?: number }>,
              { width: 640, height: 320 },
            )
          : children}
      </div>
    ),
    YAxis: (props: ComponentProps<typeof actual.YAxis>) => {
      recordedYAxes.push({
        yAxisId: props.yAxisId,
        orientation: props.orientation,
        tickFormatter: props.tickFormatter as
          | ((value: unknown) => string)
          | undefined,
      })
      return <actual.YAxis {...props} />
    },
    Line: (props: ComponentProps<typeof actual.Line>) => {
      recordedLines.push({
        dataKey:
          typeof props.dataKey === 'string' || typeof props.dataKey === 'number'
            ? props.dataKey
            : undefined,
        name: props.name,
        yAxisId: props.yAxisId,
        stroke: props.stroke,
        strokeDasharray: props.strokeDasharray,
      })
      return <actual.Line {...props} />
    },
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
  recordedLines.length = 0
  recordedYAxes.length = 0
  mockGraph.mockReset().mockResolvedValue({ items: [], more: false })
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

  it('formats audio/video bitrates and ICE RTT ms accurately in mixed tooltip', () => {
    expect(
      formatCaseReviewTooltipValue(120.5, { dataKey: 'down' }, 'kbps'),
    ).toBe('120.5 kbps')
    expect(
      formatCaseReviewTooltipValue(1.25, { dataKey: 'videoDown' }, 'mbps'),
    ).toBe('1.250 Mbps')
    expect(formatCaseReviewTooltipValue(42, { dataKey: 'rtt' }, 'kbps')).toBe(
      '42 ms',
    )
    expect(formatCaseReviewTooltipValue(42, { dataKey: 'rtt' }, 'mbps')).toBe(
      '42 ms',
    )

    const { rerender } = render(
      <ChartTooltipContent
        active
        label={1700000000000}
        labelFormatter={() => '17:03:21'}
        valueFormatter={(v, entry) =>
          formatCaseReviewTooltipValue(v, entry, 'kbps')
        }
        payload={[
          { name: 'Audio ↓', dataKey: 'down', value: 22.4, stroke: '#0284c7' },
          {
            name: 'Video ↓',
            dataKey: 'videoDown',
            value: 1000,
            stroke: '#059669',
          },
          { name: 'ICE RTT', dataKey: 'rtt', value: 30, stroke: '#e11d48' },
        ]}
      />,
    )

    expect(screen.getByText('22.4 kbps')).toBeTruthy()
    expect(screen.getByText('1000.0 kbps')).toBeTruthy()
    expect(screen.getByText('30 ms')).toBeTruthy()

    rerender(
      <ChartTooltipContent
        active
        label={1700000000000}
        labelFormatter={() => '17:03:21'}
        valueFormatter={(v, entry) =>
          formatCaseReviewTooltipValue(v, entry, 'mbps')
        }
        payload={[
          { name: 'Audio ↓', dataKey: 'down', value: 0.022, stroke: '#0284c7' },
          {
            name: 'Video ↓',
            dataKey: 'videoDown',
            value: 1,
            stroke: '#059669',
          },
          { name: 'ICE RTT', dataKey: 'rtt', value: 30, stroke: '#e11d48' },
        ]}
      />,
    )

    expect(screen.getByText('0.022 Mbps')).toBeTruthy()
    expect(screen.getByText('1.000 Mbps')).toBeTruthy()
    expect(screen.getByText('30 ms')).toBeTruthy()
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

  it('renders stored RTT ranges when detailed stats have expired', async () => {
    mockFetchSessionStats.mockResolvedValue({ items: [], total: 0 })
    mockGraph.mockResolvedValue({
      items: [30000, 15000].map((time) => ({
        time,
        step: 15,
        bytes: [time, 0, 0, 0],
        rtt: 85,
        min: 30,
        max: 850,
        samples: 15,
        gaps: 0,
      })),
      more: false,
    })
    render(<CaseReview overview={overview} />)
    await screen.findByText(/Graph history · 15 s · 2 points/)
    expect(recordedLines.some((l) => l.name === 'Peak RTT')).toBe(true)
    expect(recordedLines.some((l) => l.name === 'Minimum RTT')).toBe(true)
  })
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

  it('defaults to All mode with 5 series, dual Y-axes, unit toggle, and fullscreen dialog', async () => {
    mockFetchSessionStats.mockResolvedValue({
      items: sampleStats,
      total: sampleStats.length,
    })

    render(<CaseReview overview={overview} />)

    await waitFor(() =>
      expect(
        screen.getByText('RTP bitrate · kbps · ICE RTT · ms'),
      ).toBeTruthy(),
    )

    const select = screen.getByLabelText<HTMLSelectElement>('Graph')
    expect(select.value).toBe('all')
    expect(Array.from(select.options).map((o) => o.value)).toEqual([
      'all',
      'audio',
      'video',
      'rtt',
    ])

    expect(screen.getByText('Audio ↓')).toBeTruthy()
    expect(screen.getByText('Audio ↑')).toBeTruthy()
    expect(screen.getByText('Video ↓')).toBeTruthy()
    expect(screen.getByText('Video ↑')).toBeTruthy()
    expect(screen.getByText('ICE RTT')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'คำอธิบาย ICE RTT' }))
    expect(screen.getByText('วิกฤต')).toBeTruthy()
    fireEvent.keyDown(document, { key: 'Escape' })
    const latestYAxes = recordedYAxes.slice(-2)
    expect(latestYAxes).toHaveLength(2)
    expect(latestYAxes[0]).toMatchObject({ yAxisId: 'bitrate' })
    expect(latestYAxes[1]).toMatchObject({
      yAxisId: 'rtt',
      orientation: 'right',
    })
    expect(latestYAxes[1]?.tickFormatter?.(30)).toBe('30 ms')

    const latestLines = recordedLines.slice(-5)
    expect(latestLines).toEqual([
      {
        dataKey: 'down',
        name: 'Audio ↓',
        yAxisId: 'bitrate',
        stroke: '#0284c7',
        strokeDasharray: undefined,
      },
      {
        dataKey: 'up',
        name: 'Audio ↑',
        yAxisId: 'bitrate',
        stroke: '#d97706',
        strokeDasharray: undefined,
      },
      {
        dataKey: 'videoDown',
        name: 'Video ↓',
        yAxisId: 'bitrate',
        stroke: '#059669',
        strokeDasharray: undefined,
      },
      {
        dataKey: 'videoUp',
        name: 'Video ↑',
        yAxisId: 'bitrate',
        stroke: '#9333ea',
        strokeDasharray: undefined,
      },
      {
        dataKey: 'rtt',
        name: 'ICE RTT',
        yAxisId: 'rtt',
        stroke: '#059669',
        strokeDasharray: '4 2',
      },
    ])

    fireEvent.click(screen.getByRole('button', { name: 'Mbps' }))
    expect(screen.getByText('RTP bitrate · Mbps · ICE RTT · ms')).toBeTruthy()

    fireEvent.click(
      screen.getByRole('button', {
        name: 'Expand call analysis chart to fullscreen',
      }),
    )

    const dialog = screen.getByRole('dialog')
    expect(
      within(dialog).getByText('RTP bitrate · Mbps · ICE RTT · ms'),
    ).toBeTruthy()
    expect(within(dialog).getByText('Audio ↓')).toBeTruthy()
    expect(within(dialog).getByText('ICE RTT (ms)')).toBeTruthy()

    fireEvent.click(within(dialog).getByRole('button', { name: 'kbps' }))
    expect(
      within(dialog).getByText('RTP bitrate · kbps · ICE RTT · ms'),
    ).toBeTruthy()

    fireEvent.change(within(dialog).getByLabelText('Graph'), {
      target: { value: 'rtt' },
    })
    expect(within(dialog).getByText('ICE RTT · ms')).toBeTruthy()
    expect(
      within(dialog).queryByRole('group', { name: 'Bitrate unit' }),
    ).toBeNull()
  })

  it('switches cleanly between all, audio, video, and rtt modes', async () => {
    mockFetchSessionStats.mockResolvedValue({
      items: sampleStats,
      total: sampleStats.length,
    })

    render(<CaseReview overview={overview} />)

    await waitFor(() =>
      expect(
        screen.getByText('RTP bitrate · kbps · ICE RTT · ms'),
      ).toBeTruthy(),
    )

    const select = screen.getByLabelText<HTMLSelectElement>('Graph')

    recordedLines.length = 0
    recordedYAxes.length = 0
    fireEvent.change(select, { target: { value: 'audio' } })
    expect(screen.getByText('RTP bitrate · kbps')).toBeTruthy()
    expect(screen.getByText('↓ to app')).toBeTruthy()
    expect(screen.getByText('↑ to SIP')).toBeTruthy()
    expect(screen.getByRole('group', { name: 'Bitrate unit' })).toBeTruthy()
    expect(recordedYAxes).toHaveLength(1)
    expect(recordedYAxes[0]).toMatchObject({ yAxisId: 'bitrate' })
    expect(recordedLines.map((l) => [l.dataKey, l.yAxisId])).toEqual([
      ['down', 'bitrate'],
      ['up', 'bitrate'],
    ])

    recordedLines.length = 0
    recordedYAxes.length = 0
    fireEvent.change(select, { target: { value: 'video' } })
    expect(screen.getByText('RTP bitrate · kbps')).toBeTruthy()
    expect(screen.getByRole('group', { name: 'Bitrate unit' })).toBeTruthy()
    expect(recordedYAxes).toHaveLength(1)
    expect(recordedYAxes[0]).toMatchObject({ yAxisId: 'bitrate' })
    expect(recordedLines.map((l) => [l.dataKey, l.yAxisId])).toEqual([
      ['videoDown', 'bitrate'],
      ['videoUp', 'bitrate'],
    ])

    recordedLines.length = 0
    recordedYAxes.length = 0
    fireEvent.change(select, { target: { value: 'rtt' } })
    expect(screen.getByText('ICE RTT · ms')).toBeTruthy()
    expect(screen.getByText('ICE RTT')).toBeTruthy()
    expect(screen.queryByText('↓ to app')).toBeNull()
    expect(screen.queryByText('↑ to SIP')).toBeNull()
    expect(screen.queryByRole('group', { name: 'Bitrate unit' })).toBeNull()
    expect(recordedYAxes).toHaveLength(1)
    expect(recordedYAxes[0]).toMatchObject({
      yAxisId: 'rtt',
      orientation: 'left',
    })
    expect(recordedYAxes[0]?.tickFormatter?.(25)).toBe('25 ms')
    expect(recordedLines.map((l) => [l.dataKey, l.yAxisId])).toEqual([
      ['rtt', 'rtt'],
    ])

    recordedLines.length = 0
    recordedYAxes.length = 0
    fireEvent.change(select, { target: { value: 'all' } })
    expect(screen.getByText('RTP bitrate · kbps · ICE RTT · ms')).toBeTruthy()
    expect(screen.getByRole('group', { name: 'Bitrate unit' })).toBeTruthy()
    expect(recordedYAxes).toHaveLength(2)
    expect(recordedLines).toHaveLength(5)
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

it('grades fractional ICE RTT measurements without gaps', () => {
  expect(
    [
      0,
      30,
      30.1,
      50,
      50.1,
      100,
      100.1,
      150,
      150.1,
      200,
      200.1,
      300,
      300.1,
      500,
      500.1,
      -1,
      undefined,
      NaN,
    ].map((v) => rttLevel(v).label),
  ).toEqual([
    'ดีเยี่ยม',
    'ดีเยี่ยม',
    'ดีมาก',
    'ดีมาก',
    'ดี',
    'ดี',
    'พอใช้',
    'พอใช้',
    'หน่วงปานกลาง',
    'หน่วงปานกลาง',
    'หน่วงสูง',
    'หน่วงสูง',
    'แย่',
    'แย่',
    'วิกฤต',
    'ไม่มีข้อมูล',
    'ไม่มีข้อมูล',
    'ไม่มีข้อมูล',
  ])
})
