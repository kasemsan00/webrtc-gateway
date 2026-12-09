// @vitest-environment jsdom
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { TrunkLiveBoard } from './trunk-live-board'
import type { ActiveSession } from '@/features/active-sessions/types'
import type { Trunk } from '@/features/trunk/types'

function makeTrunk(overrides?: Partial<Trunk>): Trunk {
  return {
    id: 1,
    public_id: 'uid-1',
    name: 'Primary',
    domain: 'sip.example.com',
    port: 5060,
    username: '1001',
    transport: 'udp',
    enabled: true,
    isDefault: false,
    activeCallCount: 0,
    leaseOwner: '',
    leaseUntil: '',
    lastRegisteredAt: '',
    isRegistered: true,
    lastError: '',
    createdAt: '',
    updatedAt: '',
    ...overrides,
  }
}

function makeSession(overrides?: Partial<ActiveSession>): ActiveSession {
  return {
    id: 's-1',
    state: 'active',
    direction: 'outbound',
    from: 'sip:1001@sip.example.com',
    to: 'sip:0812345678@sip.example.com',
    sipCallId: '',
    authMode: 'trunk',
    trunkId: 1,
    trunkName: 'Primary',
    sipUsername: '1001',
    durationSec: 12,
    createdAt: '2026-10-27T06:00:00Z',
    updatedAt: '2026-10-27T06:00:12Z',
    translatorEnabled: false,
    ...overrides,
  }
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('TrunkLiveBoard transitions', () => {
  it('keeps the live call list mounted for its exit animation when the last call finishes', async () => {
    const trunks = [
      makeTrunk({ id: 1, name: 'Primary', username: '1001' }),
      makeTrunk({ id: 2, name: 'Backup', username: '1002' }),
    ]
    const session = makeSession({ id: 's-1', trunkId: 1 })
    const now = Date.now()

    const { rerender } = render(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={[session]}
        clients={[]}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={now}
      />,
    )

    const liveSection = screen.getByRole('region', { name: 'Live calls' })
    const idleSection = screen.getByRole('region', {
      name: 'Trunks not in a call',
    })
    expect(within(liveSection).getByText('0812345678')).toBeTruthy()
    expect(within(idleSection).getByText('Backup')).toBeTruthy()
    expect(within(idleSection).queryByText('Primary')).toBeNull()

    // End the last active call: liveCount goes 1 -> 0.
    rerender(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={[]}
        clients={[]}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={now}
      />,
    )

    // Both the returning empty placeholder and the exiting live call list
    // coexist briefly while AnimatePresence runs the exit transition.
    expect(within(liveSection).getByText('No calls right now.')).toBeTruthy()
    expect(within(liveSection).getByText('0812345678')).toBeTruthy()
    expect(within(idleSection).getByText('Primary')).toBeTruthy()

    // Once the exit animation finishes, the live call lane unmounts cleanly.
    await waitFor(
      () => {
        expect(within(liveSection).queryByText('0812345678')).toBeNull()
      },
      { timeout: 1500 },
    )
    expect(within(liveSection).getByText('No calls right now.')).toBeTruthy()
    expect(within(idleSection).getByText('Primary')).toBeTruthy()
    expect(within(idleSection).getByText('Backup')).toBeTruthy()
  })

  it('animates direct (no-trunk) calls out when they finish', async () => {
    const trunks = [makeTrunk({ id: 1, name: 'Primary', username: '1001' })]
    const directCall = makeSession({
      id: 'direct-1',
      trunkId: 0,
      authMode: 'public',
      to: 'sip:0899999999@sip.example.com',
    })
    const now = Date.now()

    const { rerender } = render(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={[directCall]}
        clients={[]}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={now}
      />,
    )

    const liveSection = screen.getByRole('region', { name: 'Live calls' })
    expect(within(liveSection).getByText('Direct call')).toBeTruthy()
    expect(within(liveSection).getByText('0899999999')).toBeTruthy()

    rerender(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={[]}
        clients={[]}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={now}
      />,
    )

    expect(within(liveSection).getByText('No calls right now.')).toBeTruthy()
    expect(within(liveSection).getByText('Direct call')).toBeTruthy()

    await waitFor(
      () => {
        expect(within(liveSection).queryByText('Direct call')).toBeNull()
      },
      { timeout: 1500 },
    )
  })

  it('transitions smoothly when the only trunk enters and leaves a call', async () => {
    const trunks = [makeTrunk({ id: 1, name: 'Solo', username: '1001' })]
    const session = makeSession({ id: 's-solo', trunkId: 1 })
    const now = Date.now()

    const { rerender } = render(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={[]}
        clients={[]}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={now}
      />,
    )

    expect(screen.getByText('No calls right now.')).toBeTruthy()
    expect(
      within(
        screen.getByRole('region', { name: 'Trunks not in a call' }),
      ).getByText('Solo'),
    ).toBeTruthy()

    // Start call on the only trunk: idleRows goes 1 -> 0.
    rerender(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={[session]}
        clients={[]}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={now}
      />,
    )

    const liveSection = screen.getByRole('region', { name: 'Live calls' })
    expect(within(liveSection).getByText('0812345678')).toBeTruthy()
    await waitFor(
      () => {
        expect(
          screen.queryByRole('region', { name: 'Trunks not in a call' }),
        ).toBeNull()
      },
      { timeout: 1500 },
    )

    // Finish call: liveCount goes 1 -> 0 and idleRows goes 0 -> 1.
    rerender(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={[]}
        clients={[]}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={now}
      />,
    )

    expect(within(liveSection).getByText('No calls right now.')).toBeTruthy()
    expect(within(liveSection).getByText('0812345678')).toBeTruthy()
    expect(
      within(
        screen.getByRole('region', { name: 'Trunks not in a call' }),
      ).getByText('Solo'),
    ).toBeTruthy()

    await waitFor(
      () => {
        expect(within(liveSection).queryByText('0812345678')).toBeNull()
      },
      { timeout: 1500 },
    )
  })

  it('displays Multi-stream capability and live screen share badges on trunks and calls', () => {
    const trunks = [
      makeTrunk({ id: 1, name: 'Agent 00025', username: '00025' }),
      makeTrunk({ id: 2, name: 'Agent 9001', username: 'lab9001' }),
    ]
    const sessions = [
      makeSession({
        id: 's-share',
        trunkId: 1,
        screenShareActive: true,
        screenShareDirection: 'both',
        screenShareConfirmed: true,
      }),
    ]
    const clients = [
      {
        clientId: 'c-1',
        sessionId: 's-share',
        connectedAt: '2026-10-27T06:00:00Z',
        trunkResolved: true,
        resolvedTrunkId: 1,
        sipUsername: '00025',
        agentOnly: true,
        multiVideo: true,
      },
      {
        clientId: 'c-2',
        connectedAt: '2026-10-27T06:00:00Z',
        trunkResolved: true,
        resolvedTrunkId: 2,
        sipUsername: 'lab9001',
        agentOnly: true,
        multiVideo: true,
      },
    ]

    render(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={sessions}
        clients={clients}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={Date.now()}
      />,
    )

    const liveSection = screen.getByRole('region', { name: 'Live calls' })
    const idleSection = screen.getByRole('region', {
      name: 'Trunks not in a call',
    })
    expect(within(liveSection).getByText('Dual screen')).toBeTruthy()
    expect(within(liveSection).getByText('Multi-stream')).toBeTruthy()
    expect(within(idleSection).getByText('Multi-stream')).toBeTruthy()
    expect(screen.getByText('1 screen share')).toBeTruthy()
  })

  it('shows iOS, Android, and fallback app icons for connected online apps', () => {
    const trunks = [
      makeTrunk({ id: 1, name: 'iPhone Line', username: '1001' }),
      makeTrunk({ id: 2, name: 'Android Line', username: '1002' }),
      makeTrunk({ id: 3, name: 'Unknown Line', username: '1003' }),
      makeTrunk({
        id: 4,
        name: 'Fallback iOS Line',
        username: '1004',
        lastOnlinePlatform: 'ios',
      }),
      makeTrunk({ id: 5, name: 'Mixed Line', username: '1005' }),
    ]
    const clients = [
      {
        clientId: 'c-ios',
        connectedAt: '2026-10-27T06:00:00Z',
        trunkResolved: true,
        resolvedTrunkId: 1,
        sipUsername: '1001',
        devicePlatform: 'ios',
      },
      {
        clientId: 'c-android',
        connectedAt: '2026-10-27T06:00:00Z',
        trunkResolved: true,
        resolvedTrunkId: 2,
        sipUsername: '1002',
        devicePlatform: 'android',
      },
      {
        clientId: 'c-unknown',
        connectedAt: '2026-10-27T06:00:00Z',
        trunkResolved: true,
        resolvedTrunkId: 3,
        sipUsername: '1003',
      },
      {
        clientId: 'c-fallback',
        connectedAt: '2026-10-27T06:00:00Z',
        trunkResolved: true,
        resolvedTrunkId: 4,
        sipUsername: '1004',
      },
      {
        clientId: 'c-mix-ios',
        connectedAt: '2026-10-27T06:00:00Z',
        trunkResolved: true,
        resolvedTrunkId: 5,
        sipUsername: '1005',
        devicePlatform: 'ios',
      },
      {
        clientId: 'c-mix-android',
        connectedAt: '2026-10-27T06:00:00Z',
        trunkResolved: true,
        resolvedTrunkId: 5,
        sipUsername: '1005',
        devicePlatform: 'android',
      },
    ]

    const { container } = render(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={[]}
        clients={clients}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={Date.now()}
      />,
    )

    const iosBadges = container.querySelectorAll('[data-client-platform="ios"]')
    const androidBadges = container.querySelectorAll(
      '[data-client-platform="android"]',
    )
    const unknownBadges = container.querySelectorAll(
      '[data-client-platform="unknown"]',
    )

    expect(iosBadges).toHaveLength(3)
    expect(androidBadges).toHaveLength(2)
    expect(unknownBadges).toHaveLength(1)
    expect(iosBadges[0].textContent).toContain('1 iOS')
    expect(androidBadges[0].textContent).toContain('1 Android')
    expect(unknownBadges[0].textContent).toContain('1 app')
  })

  it('shows Last used with device icon when no client is online', () => {
    const trunks = [
      makeTrunk({
        id: 1,
        name: 'Offline iOS',
        username: '2001',
        lastOnlinePlatform: 'ios',
        lastOnlineAt: '2026-10-27T06:00:00Z',
      }),
      makeTrunk({
        id: 2,
        name: 'Offline Android',
        username: '2002',
        lastOnlinePlatform: 'android',
        lastOnlineAt: '2026-10-27T06:05:00Z',
      }),
      makeTrunk({
        id: 3,
        name: 'Offline Unknown',
        username: '2003',
        lastOnlineAt: '2026-10-27T06:10:00Z',
      }),
      makeTrunk({
        id: 4,
        name: 'Never Used',
        username: '2004',
      }),
    ]

    const { container } = render(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={[]}
        clients={[]}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={Date.now()}
      />,
    )

    const lastUsedBadges = container.querySelectorAll(
      '[data-client-presence="last-used"]',
    )
    expect(lastUsedBadges).toHaveLength(3)

    const iosBadge = container.querySelector(
      '[data-client-presence="last-used"][data-client-platform="ios"]',
    )
    const androidBadge = container.querySelector(
      '[data-client-presence="last-used"][data-client-platform="android"]',
    )
    const unknownBadge = container.querySelector(
      '[data-client-presence="last-used"][data-client-platform="unknown"]',
    )

    expect(iosBadge?.textContent).toContain('Last used')
    expect(iosBadge?.textContent).toContain('iOS')
    expect(androidBadge?.textContent).toContain('Last used')
    expect(androidBadge?.textContent).toContain('Android')
    expect(unknownBadge?.textContent).toContain('Last used')
  })

  it('displays negotiated codec badges on active calls and omits when absent', () => {
    const trunks = [
      makeTrunk({ id: 1, name: 'Video Trunk', username: '1001' }),
      makeTrunk({ id: 2, name: 'Audio Trunk', username: '1002' }),
      makeTrunk({ id: 3, name: 'Plain Trunk', username: '1003' }),
    ]
    const sessions = [
      makeSession({
        id: 's-av',
        trunkId: 1,
        videoCodec: 'H264',
        audioCodec: 'Opus',
      }),
      makeSession({
        id: 's-a',
        trunkId: 2,
        audioCodec: 'Opus',
      }),
      makeSession({
        id: 's-none',
        trunkId: 3,
      }),
    ]

    const { container } = render(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={sessions}
        clients={[]}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={Date.now()}
      />,
    )

    const codecBadges = container.querySelectorAll('[data-call-codecs]')
    expect(codecBadges).toHaveLength(2)
    expect(screen.getByText('H264 + Opus')).toBeTruthy()
    expect(screen.getByText('Opus')).toBeTruthy()
  })

  it('shows Android and iOS device icons on active call operator nodes', () => {
    const trunks = [
      makeTrunk({ id: 1, name: 'Android Device', username: '3001' }),
      makeTrunk({
        id: 2,
        name: 'iOS Fallback Device',
        username: '3002',
        lastOnlinePlatform: 'ios',
      }),
    ]
    const sessions = [
      makeSession({ id: 's-android', trunkId: 1 }),
      makeSession({ id: 's-ios', trunkId: 2 }),
    ]
    const clients = [
      {
        clientId: 'c-and',
        connectedAt: '2026-10-27T06:00:00Z',
        trunkResolved: true,
        resolvedTrunkId: 1,
        sessionId: 's-android',
        sipUsername: '3001',
        devicePlatform: 'android',
      },
      {
        clientId: 'c-ios',
        connectedAt: '2026-10-27T06:00:00Z',
        trunkResolved: true,
        resolvedTrunkId: 2,
        sessionId: 's-ios',
        sipUsername: '3002',
      },
    ]

    const { container } = render(
      <TrunkLiveBoard
        trunks={trunks}
        sessions={sessions}
        clients={clients}
        filter="all"
        onFilterChange={() => {}}
        sessionsFetchedAt={Date.now()}
      />,
    )

    expect(
      container.querySelectorAll('[data-operator-platform="android"]'),
    ).toHaveLength(1)
    expect(
      container.querySelectorAll('[data-operator-platform="ios"]'),
    ).toHaveLength(1)
    expect(screen.getByText('Android')).toBeTruthy()
    expect(screen.getByText('iOS')).toBeTruthy()
  })
})
