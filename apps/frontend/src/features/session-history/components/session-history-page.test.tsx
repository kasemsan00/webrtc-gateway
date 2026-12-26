import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ReactNode } from 'react'

import type { SessionsSearch } from '@/lib/search-params'

import { SessionHistoryPage } from './session-history-page'

let mockSearch: SessionsSearch = {}
const mockNavigate = vi.fn()
const mockFetchSessionHistory = vi.fn()

vi.mock('@tanstack/react-router', () => ({
  Link: ({ children }: { children?: ReactNode }) => <a>{children}</a>,
  useSearch: () => mockSearch,
  useNavigate: () => mockNavigate,
}))

vi.mock('@/components/Header', () => ({
  default: ({
    subBar,
    children,
  }: {
    subBar?: ReactNode
    children?: ReactNode
  }) => (
    <header>
      <div>{children}</div>
      <div>{subBar}</div>
    </header>
  ),
}))

vi.mock('@/features/active-sessions/services/active-sessions-api', () => ({
  subscribeSessionEvents: () => () => {},
}))

vi.mock('@/features/session-history/services/session-history-api', () => ({
  fetchSessionHistory: (...args: Array<unknown>) =>
    mockFetchSessionHistory(...args),
}))

vi.mock('@/lib/use-visibility-realtime-reload', () => ({
  useVisibilityRealtimeReload: () => {},
}))

beforeEach(() => {
  mockSearch = {}
  mockNavigate.mockReset()
  mockFetchSessionHistory.mockReset()
  mockFetchSessionHistory.mockResolvedValue({ items: [], total: 0 })
})

afterEach(() => {
  cleanup()
})

describe('SessionHistoryPage filters', () => {
  it('uses a select dropdown for direction instead of toggle buttons', async () => {
    render(<SessionHistoryPage />)
    await waitFor(() => expect(mockFetchSessionHistory).toHaveBeenCalled())

    expect(screen.queryByRole('group', { name: 'Direction' })).toBeNull()

    const directionSelect = screen.getByRole('combobox', {
      name: 'Direction filter',
    }) as HTMLSelectElement
    expect(
      Array.from(directionSelect.options).map((o) => [o.value, o.text]),
    ).toEqual([
      ['', 'All directions'],
      ['inbound', 'Inbound'],
      ['outbound', 'Outbound'],
    ])

    fireEvent.change(directionSelect, { target: { value: 'inbound' } })
    expect(mockNavigate).toHaveBeenCalledTimes(1)
    const arg = mockNavigate.mock.calls[0]?.[0] as {
      search: (prev: SessionsSearch) => SessionsSearch
    }
    expect(arg.search({})).toEqual({ direction: 'inbound' })
  })

  it('uses a single date range picker that updates from/to and clears exact timestamps', async () => {
    mockSearch = {
      from: '2026-11-01',
      to: '2026-11-05',
      after: '2026-11-01T00:00:00.000Z',
      before: '2026-11-05T23:59:59.999Z',
    }
    render(<SessionHistoryPage />)
    await waitFor(() => expect(mockFetchSessionHistory).toHaveBeenCalled())

    expect(
      screen.queryByRole('button', {
        name: 'Started on or after (Bangkok date)',
      }),
    ).toBeNull()
    expect(
      screen.queryByRole('button', {
        name: 'Started on or before (Bangkok date)',
      }),
    ).toBeNull()

    const trigger = screen.getByRole('button', {
      name: 'Date range (Bangkok date)',
    })
    expect(trigger.textContent).toContain('01 Nov 2026 – 05 Nov 2026')

    fireEvent.click(trigger)
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }))

    expect(mockNavigate).toHaveBeenCalledTimes(1)
    const arg = mockNavigate.mock.calls[0]?.[0] as {
      search: (prev: SessionsSearch) => SessionsSearch
    }
    expect(arg.search(mockSearch)).toEqual({})
  })
})

describe('SessionHistoryPage live state', () => {
  it('uses live evidence only for open calls and ignores stale recorded activity', async () => {
    const createdAt = '2026-12-25T00:00:00Z'
    const items = [
      { liveState: 'active' },
      { liveState: 'remote' },
      { finalState: 'active' },
      { endedAt: '2026-12-25T00:01:00Z', finalState: 'ended', liveState: 'active' },
    ].map((row, index) => ({
      sessionId: `session-${index}`,
      createdAt,
      updatedAt: createdAt,
      finalState: 'new',
      direction: 'outbound',
      fromUri: '1001',
      toUri: '1002',
      endReason: '',
      ...row,
    }))
    mockFetchSessionHistory.mockResolvedValue({ items, total: items.length })
    render(<SessionHistoryPage />)
    await screen.findByText('remote')
    for (const state of ['active', 'unverified', 'ended']) {
      expect(screen.getAllByText(state)).toHaveLength(1)
    }
  })
})
