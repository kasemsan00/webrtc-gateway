import type { Pulse } from '@/features/incidents/model'
import type { ClientInfo } from '@/components/ClientBadge'
import type { Profile } from '@/components/MediaRoute'

export interface ActiveSession extends ClientInfo {
  pulse?: Pulse
  media?: Profile
  id: string
  state: string
  direction: string
  from: string
  to: string
  sipCallId: string
  authMode: string
  trunkId: number
  trunkName: string
  sipUsername: string
  durationSec: number
  createdAt: string
  /** RFC3339 time the call was first answered; null while ringing. */
  answeredAt?: string | null
  updatedAt: string
  translatorEnabled: boolean
  translatorSrcLang?: string
  translatorTgtLang?: string
  translatorTtsVoice?: string
  screenShareActive?: boolean
  screenShareDirection?: 'sending' | 'receiving' | 'both' | string
  screenShareConfirmed?: boolean
  audioCodec?: string
  videoCodec?: string
}

export interface ActiveSessionsListResponse {
  items: Array<ActiveSession>
  total: number
  page: number
  pageSize: number
}

export interface ActiveSessionsListParams {
  page?: number
  pageSize?: number
}

export interface LiveMediaStreamStats {
  packets: number
  bytes: number
  frames?: number
  lost: number
  jitterMs: number
  width?: number
  height?: number
  lastPacketAt?: string
  receiving: boolean
}

export interface LiveTransportDiagnostics {
  connectionState: string
  iceConnectionState: string
  iceGatheringState: string
  turnConfigured: boolean
  route: 'direct' | 'relay' | 'unknown' | string
  localCandidateType?: string
  localProtocol?: string
  remoteCandidateType?: string
  remoteProtocol?: string
  rttMs?: number
  rtpAudioPort?: number
  rtpVideoPort?: number
  rtcpAudioPort?: number
  rtcpVideoPort?: number
}

export interface SessionLiveDiagnostics {
  sessionId: string
  sipCallId?: string
  state: string
  direction?: string
  from?: string
  to?: string
  createdAt: string
  answeredAt?: string
  sampledAt: string
  sampledAtMs: number
  audioCodec?: string
  videoCodec?: string
  videoQuality?: {
    badRtp: number
    badRtcp: number
    unexpectedPt: number
    downlink?: unknown
    uplink?: unknown
  }
  videoIn: LiveMediaStreamStats
  videoOut: LiveMediaStreamStats
  audioIn: LiveMediaStreamStats
  audioOut: LiveMediaStreamStats
  transport: LiveTransportDiagnostics
  pliSent: number
  pliResponse: number
  lastPliSentAt?: string
  lastKeyframeAt?: string
  audioRtcpRr: number
  audioRtcpSr: number
  videoRtcpRr: number
  videoRtcpSr: number
  mediaForwardReady: boolean
  videoRecoveryActive: boolean
  switchVideoGateActive: boolean
  held: boolean
  remoteHeld: boolean
  screenShareActive?: boolean
  screenShareDirection?: string
  screenShareConfirmed?: boolean
  translatorEnabled?: boolean
  translatorSrcLang?: string
  translatorTgtLang?: string
}
