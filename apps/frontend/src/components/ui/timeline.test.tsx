import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  Timeline,
  TimelineConnector,
  TimelineContent,
  TimelineDescription,
  TimelineDot,
  TimelineHeader,
  TimelineItem,
  TimelineTime,
  TimelineTitle,
} from '@/components/ui/timeline'
import { CaseReview } from '@/features/session-detail/components/case-review'
import { EventTimeline } from '@/features/session-detail/components/session-detail-page'
import type {
  SessionEvent,
  SessionOverview,
} from '@/features/session-detail/types'

const mockFetchSessionEvents = vi.fn()
const mockFetchSessionStats = vi.fn()
const mockFetchClientDiagnosticSessionEvents = vi.fn()

vi.mock('@/features/session-detail/services/session-detail-api', () => ({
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
  mockFetchSessionStats.mockResolvedValue({ items: [], total: 0 })
  mockFetchClientDiagnosticSessionEvents.mockResolvedValue({
    items: [],
    total: 0,
  })
})

afterEach(() => {
  cleanup()
})

describe('Dice UI Timeline primitives', () => {
  it('assigns completed, active, and pending statuses and hides the last connector by default', () => {
    const { container } = render(
      <Timeline activeIndex={1} orientation="vertical" dir="ltr">
        <TimelineItem>
          <TimelineDot />
          <TimelineConnector />
          <TimelineContent>
            <TimelineHeader>
              <TimelineTime dateTime="2026-12-25T10:00:00.000Z">
                +0.000s
              </TimelineTime>
              <TimelineTitle>Step 1</TimelineTitle>
            </TimelineHeader>
            <TimelineDescription>Completed step</TimelineDescription>
          </TimelineContent>
        </TimelineItem>
        <TimelineItem>
          <TimelineDot />
          <TimelineConnector />
          <TimelineContent>
            <TimelineHeader>
              <TimelineTime dateTime="2026-12-25T10:00:01.000Z">
                +1.000s
              </TimelineTime>
              <TimelineTitle>Step 2</TimelineTitle>
            </TimelineHeader>
            <TimelineDescription>Active step</TimelineDescription>
          </TimelineContent>
        </TimelineItem>
        <TimelineItem>
          <TimelineDot />
          <TimelineConnector />
          <TimelineContent>
            <TimelineHeader>
              <TimelineTime dateTime="2026-12-25T10:00:02.000Z">
                +2.000s
              </TimelineTime>
              <TimelineTitle>Step 3</TimelineTitle>
            </TimelineHeader>
            <TimelineDescription>Pending step</TimelineDescription>
          </TimelineContent>
        </TimelineItem>
      </Timeline>,
    )

    const root = screen.getByRole('list')
    expect(root.getAttribute('data-slot')).toBe('timeline')
    expect(root.getAttribute('data-orientation')).toBe('vertical')
    expect(root.getAttribute('aria-orientation')).toBe('vertical')
    expect(root.getAttribute('dir')).toBe('ltr')

    const items = screen.getAllByRole('listitem')
    expect(items).toHaveLength(3)
    expect(items[0].getAttribute('data-status')).toBe('completed')
    expect(items[0].getAttribute('aria-current')).toBeNull()
    expect(items[1].getAttribute('data-status')).toBe('active')
    expect(items[1].getAttribute('aria-current')).toBe('step')
    expect(items[2].getAttribute('data-status')).toBe('pending')
    expect(items[2].getAttribute('aria-current')).toBeNull()

    const dots = container.querySelectorAll('[data-slot="timeline-dot"]')
    expect(
      Array.from(dots).map((el) => el.getAttribute('data-status')),
    ).toEqual(['completed', 'active', 'pending'])

    const contents = container.querySelectorAll(
      '[data-slot="timeline-content"]',
    )
    expect(
      Array.from(contents).map((el) => el.getAttribute('data-status')),
    ).toEqual(['completed', 'active', 'pending'])

    const times = container.querySelectorAll('[data-slot="timeline-time"]')
    expect(times).toHaveLength(3)
    expect(times[0].tagName).toBe('TIME')
    expect(times[0].textContent).toBe('+0.000s')

    const connectors = container.querySelectorAll(
      '[data-slot="timeline-connector"]',
    )
    expect(connectors).toHaveLength(2)
    expect(connectors[0].hasAttribute('data-completed')).toBe(true)
    expect(connectors[1].hasAttribute('data-completed')).toBe(false)
  })

  it('supports forceMount on TimelineConnector, alternate variant, and asChild via Slot.Root', () => {
    const { container } = render(
      <Timeline variant="alternate" activeIndex={0}>
        <TimelineItem>
          <TimelineDot />
          <TimelineConnector />
          <TimelineContent>
            <TimelineTitle asChild>
              <h3>Left item</h3>
            </TimelineTitle>
          </TimelineContent>
        </TimelineItem>
        <TimelineItem>
          <TimelineDot />
          <TimelineConnector forceMount />
          <TimelineContent>
            <TimelineTitle asChild>
              <h3>Right item</h3>
            </TimelineTitle>
          </TimelineContent>
        </TimelineItem>
      </Timeline>,
    )

    const items = screen.getAllByRole('listitem')
    expect(items[0].hasAttribute('data-alternate-right')).toBe(false)
    expect(items[1].hasAttribute('data-alternate-right')).toBe(true)

    const connectors = container.querySelectorAll(
      '[data-slot="timeline-connector"]',
    )
    expect(connectors).toHaveLength(2)

    const headings = screen.getAllByRole('heading', { level: 3 })
    expect(headings.map((h) => h.textContent)).toEqual([
      'Left item',
      'Right item',
    ])
  })
})

describe('EventTimeline', () => {
  const base = '2026-12-25T10:00:00.000Z'

  const sampleEvents: Array<SessionEvent> = [
    {
      id: 1,
      sessionId: 'sess-1',
      timestamp: '2026-12-25T10:00:00.000Z',
      category: 'sip',
      name: 'sip_invite_sent',
      state: 'calling',
      sipMethod: 'INVITE',
      payloadId: 101,
      data: { sdp: 'v=0' },
    },
    {
      id: 2,
      sessionId: 'sess-1',
      timestamp: '2026-12-25T10:00:01.250Z',
      category: 'sip',
      name: 'sip_response_received',
      state: 'connected',
      sipStatusCode: 200,
    },
    {
      id: 3,
      sessionId: 'sess-1',
      timestamp: '2026-12-25T10:00:02.500Z',
      category: 'client',
      name: 'ice_renegotiation_started',
      state: 'reconnecting',
    },
    {
      id: 4,
      sessionId: 'sess-1',
      timestamp: '2026-12-25T10:00:04.000Z',
      category: 'sip',
      name: 'sip_invite_failed',
      sipStatusCode: 486,
      data: { reason: 'Busy Here' },
    },
  ]

  it('renders empty state when there are no events', () => {
    render(<EventTimeline events={[]} base={base} onView={vi.fn()} />)
    expect(screen.getByText('No events recorded for this filter.')).toBeTruthy()
  })

  it('renders legend, direction icons, severity cues, metadata, connectors, and invokes onView', () => {
    const onView = vi.fn()
    const { container } = render(
      <EventTimeline events={sampleEvents} base={base} onView={onView} />,
    )

    expect(screen.getByText('Offset')).toBeTruthy()
    expect(screen.getByText(/sent by gateway/)).toBeTruthy()
    expect(screen.getByText(/received from far end/)).toBeTruthy()

    const items = screen.getAllByRole('listitem')
    expect(items).toHaveLength(4)

    // Connectors connect first 3 items and omit the last one
    const connectors = container.querySelectorAll(
      '[data-slot="timeline-connector"]',
    )
    expect(connectors).toHaveLength(3)

    // Left-aligned monospace offsets
    const times = container.querySelectorAll('[data-slot="timeline-time"]')
    expect(Array.from(times).map((t) => t.textContent)).toEqual([
      '+0.000s',
      '+1.250s',
      '+2.500s',
      '+4.000s',
    ])
    expect(times[0].getAttribute('title')).toBeTruthy()

    // Direction & severity attributes on dots
    const dots = container.querySelectorAll('[data-slot="timeline-dot"]')
    expect(dots[0].getAttribute('data-direction')).toBe('out')
    expect(dots[0].getAttribute('data-severity')).toBe('info')
    expect(dots[1].getAttribute('data-direction')).toBe('in')
    expect(dots[1].getAttribute('data-severity')).toBe('success')
    expect(dots[2].getAttribute('data-direction')).toBe('internal')
    expect(dots[2].getAttribute('data-severity')).toBe('warning')
    expect(dots[3].getAttribute('data-direction')).toBe('internal')
    expect(dots[3].getAttribute('data-severity')).toBe('error')

    expect(screen.getByLabelText('Sent by gateway')).toBeTruthy()
    expect(screen.getByLabelText('Received from far end')).toBeTruthy()

    // Row severity classes
    expect(items[2].className).toContain('bg-amber-500/5')
    expect(items[3].className).toContain('bg-rose-500/10')

    // Metadata preserved
    const inviteTitle = screen.getByText('INVITE sent')
    expect(inviteTitle.getAttribute('title')).toBe('sip_invite_sent')
    expect(screen.getByText('200')).toBeTruthy()
    expect(screen.getByText('486')).toBeTruthy()
    expect(screen.getByText('state: calling')).toBeTruthy()
    expect(screen.getByText('payload #101')).toBeTruthy()

    // Data button only on events with non-empty data
    const dataButtons = screen.getAllByRole('button', { name: 'data' })
    expect(dataButtons).toHaveLength(2)
    fireEvent.click(dataButtons[1])
    expect(onView).toHaveBeenCalledTimes(1)
    expect(onView).toHaveBeenCalledWith(sampleEvents[3])
  })
})

describe('CaseReview compact Timeline', () => {
  const overview: SessionOverview = {
    sessionId: 'sess-timeline-1',
    direction: 'outbound',
    fromUri: 'sip:1001@pbx',
    toUri: 'sip:9999@pbx',
    sipCallId: 'call-timeline-1',
    authMode: 'trunk',
    sipUsername: '1001',
    finalState: 'ended',
    endReason: 'hangup',
    createdAt: '2026-12-25T10:00:00.000Z',
    endedAt: '2026-12-25T10:02:00.000Z',
    videoRejected: false,
  }

  it('renders Dice UI Timeline with alert/normal dots, source filter, ±15s focus clear, and empty state', async () => {
    mockFetchSessionEvents.mockResolvedValue({
      items: [
        {
          id: 10,
          sessionId: 'sess-timeline-1',
          timestamp: '2026-12-25T10:00:30.000Z',
          category: 'sip',
          name: 'sip_invite_failed',
          sipMethod: 'INVITE',
          sipStatusCode: 503,
        },
      ],
      total: 1,
    })

    render(<CaseReview overview={overview} />)

    const list = screen.getByRole('list', { name: 'Call analysis timeline' })
    await waitFor(() =>
      expect(within(list).getByText(/sip_invite_failed/)).toBeTruthy(),
    )
    const items = within(list).getAllByRole('listitem')
    // Created, sip_invite_failed, Ended
    expect(items).toHaveLength(3)

    const connectors = list.querySelectorAll('[data-slot="timeline-connector"]')
    expect(connectors).toHaveLength(2)

    const dots = list.querySelectorAll('[data-slot="timeline-dot"]')
    expect(Array.from(dots).map((d) => d.getAttribute('data-alert'))).toEqual([
      'false',
      'true',
      'false',
    ])

    // Filter to signals only
    const sourceSelect = screen.getByLabelText(
      'Timeline source',
    ) as HTMLSelectElement
    fireEvent.change(sourceSelect, { target: { value: 'signals' } })
    expect(within(list).getAllByRole('listitem')).toHaveLength(1)

    // Focus around first signal -> shows ±15s · Clear button
    fireEvent.click(screen.getByRole('button', { name: /First loaded signal/ }))
    const clearBtn = screen.getByRole('button', { name: /±15s · Clear/ })
    expect(clearBtn).toBeTruthy()
    expect(within(list).getAllByRole('listitem')).toHaveLength(1)

    // Clear focus restores all 3 items
    fireEvent.click(clearBtn)
    expect(within(list).getAllByRole('listitem')).toHaveLength(3)

    // Empty state when filtering to signals on an alert-free session
    cleanup()
    mockFetchSessionEvents.mockResolvedValue({ items: [], total: 0 })
    render(<CaseReview overview={overview} />)
    await waitFor(() =>
      expect(
        screen.getByText(/No confirmed issue in loaded evidence/),
      ).toBeTruthy(),
    )
    fireEvent.change(screen.getByLabelText('Timeline source'), {
      target: { value: 'signals' },
    })
    expect(screen.getByText('No events in view')).toBeTruthy()
  })
})
