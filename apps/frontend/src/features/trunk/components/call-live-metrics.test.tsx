import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  CallLiveMetricsPanel,
  computeLiveRates,
  evaluateLiveHealth,
} from './call-live-metrics'
import type { SessionLiveDiagnostics } from '@/features/active-sessions/types'
import * as sessionsApi from '@/features/active-sessions/services/active-sessions-api'

function makeDiag(
  overrides: Partial<SessionLiveDiagnostics> = {},
): SessionLiveDiagnostics {
  return {
    sessionId: 'sess-live-1',
    sipCallId: 'sip-1234',
    state: 'active',
    direction: 'outbound',
    from: '00025',
    to: '9999',
    createdAt: '2026-12-09T06:13:11Z',
    answeredAt: '2026-12-09T06:13:11Z',
    sampledAt: '2026-12-09T06:13:12Z',
    sampledAtMs: 1_000_000,
    audioCodec: 'audio/opus',
    videoCodec: 'video/H264',
    videoIn: {
      packets: 4151,
      bytes: 1_000_000,
      frames: 100,
      lost: 0,
      jitterMs: 5,
      width: 640,
      height: 480,
      receiving: true,
    },
    videoOut: {
      packets: 4187,
      bytes: 900_000,
      frames: 100,
      lost: 0,
      jitterMs: 0.64,
      width: 640,
      height: 480,
      receiving: true,
    },
    audioIn: { packets: 200, bytes: 20_000, lost: 0, jitterMs: 1, receiving: true },
    audioOut: { packets: 200, bytes: 20_000, lost: 0, jitterMs: 1, receiving: true },
    transport: {
      connectionState: 'connected',
      iceConnectionState: 'connected',
      iceGatheringState: 'complete',
      turnConfigured: true,
      route: 'direct',
      localCandidateType: 'prflx',
      localProtocol: 'udp',
      remoteCandidateType: 'srflx',
      remoteProtocol: 'udp',
      rttMs: 18.5,
      rtpAudioPort: 10004,
      rtpVideoPort: 10006,
    },
    pliSent: 2,
    pliResponse: 2,
    audioRtcpRr: 5,
    audioRtcpSr: 5,
    videoRtcpRr: 8,
    videoRtcpSr: 8,
    mediaForwardReady: true,
    videoRecoveryActive: false,
    switchVideoGateActive: false,
    held: false,
    remoteHeld: false,
    ...overrides,
  }
}

describe('computeLiveRates', () => {
  it('computes kbps and fps from consecutive diagnostic samples', () => {
    const prev = makeDiag({ sampledAtMs: 1_000_000 })
    const curr = makeDiag({
      sampledAtMs: 1_001_000,
      videoIn: { ...prev.videoIn, bytes: prev.videoIn.bytes + 120_000, frames: 128 },
      videoOut: { ...prev.videoOut, bytes: prev.videoOut.bytes + 100_000, frames: 125 },
      audioIn: { ...prev.audioIn, bytes: prev.audioIn.bytes + 4_000 },
      audioOut: { ...prev.audioOut, bytes: prev.audioOut.bytes + 4_000 },
    })

    const rates = computeLiveRates(prev, curr)
    expect(rates.videoInKbps).toBe(960)
    expect(rates.videoOutKbps).toBe(800)
    expect(rates.audioInKbps).toBe(32)
    expect(rates.fpsIn).toBe(28)
    expect(rates.fpsOut).toBe(25)
  })
})

describe('evaluateLiveHealth', () => {
  it('returns pass when media is flowing and fps >= 15', () => {
    const diag = makeDiag()
    const health = evaluateLiveHealth(diag, {
      videoInKbps: 950,
      videoOutKbps: 900,
      audioInKbps: 32,
      audioOutKbps: 32,
      fpsIn: 27.6,
      fpsOut: 27.6,
    })
    expect(health).toEqual({ receive: 'pass', send: 'pass', fps: 'pass' })
  })
})

describe('CallLiveMetricsPanel', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('polls every 1s when enabled, renders live stats, pauses, and expands details', async () => {
    vi.useFakeTimers()
    const first = makeDiag({ sampledAtMs: 1_000_000 })
    const second = makeDiag({
      sampledAtMs: 1_001_000,
      videoIn: { ...first.videoIn, bytes: first.videoIn.bytes + 120_000, frames: 128 },
      videoOut: { ...first.videoOut, bytes: first.videoOut.bytes + 116_675, frames: 127 },
    })
    const spy = vi
      .spyOn(sessionsApi, 'fetchSessionLiveDiagnostics')
      .mockResolvedValueOnce(first)
      .mockResolvedValueOnce(second)

    render(<CallLiveMetricsPanel sessionId="sess-live-1" enabled />)

    await act(async () => {
      await Promise.resolve()
    })
    expect(spy).toHaveBeenCalledTimes(1)

    await act(async () => {
      vi.advanceTimersByTime(1_000)
      await Promise.resolve()
    })
    expect(spy).toHaveBeenCalledTimes(2)
    expect(screen.getByText('960.0 kbps')).toBeTruthy()
    expect(screen.getByText('28.0 fps')).toBeTruthy()
    expect(screen.getAllByText('640×480').length).toBeGreaterThanOrEqual(2)
    expect(screen.getByText(/Direct/)).toBeTruthy()

    // Pause stops polling
    fireEvent.click(screen.getByRole('button', { name: /Pause live updates/i }))
    await act(async () => {
      vi.advanceTimersByTime(3_000)
      await Promise.resolve()
    })
    expect(spy).toHaveBeenCalledTimes(2)

    // Expand details reveals session & transport groups
    fireEvent.click(screen.getByRole('button', { name: /Details/i }))
    expect(screen.getByText('sess-live-1')).toBeTruthy()
    expect(screen.getByText('sip-1234')).toBeTruthy()
    expect(screen.getByText('prflx (udp)')).toBeTruthy()
  })
})
