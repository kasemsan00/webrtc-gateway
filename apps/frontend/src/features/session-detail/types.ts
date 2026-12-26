import type { Profile } from '@/components/MediaRoute'
import type { Evidence } from '@/features/incidents/model'
import type { ClientInfo } from '@/components/ClientBadge'

export interface SessionEvent {
  id: number
  timestamp: string
  sessionId: string
  category: string
  name: string
  sipMethod?: string
  sipStatusCode?: number
  sipCallId?: string
  state?: string
  payloadId?: number
  data?: Record<string, unknown>
}

export interface SessionEventListResponse {
  items: Array<SessionEvent>
  total: number
  page: number
  pageSize: number
}

export interface SessionPayload {
  payloadId: number
  timestamp: string
  sessionId: string
  kind: string
  contentType?: string
  bodyText?: string
  bodyBytesB64?: string
  parsed?: Record<string, unknown>
}

export interface SessionPayloadListResponse {
  items: Array<SessionPayload>
  total: number
  page: number
  pageSize: number
}

export interface SessionDialog {
  id: number
  sessionId: string
  timestamp: string
  sipCallId?: string
  fromTag?: string
  toTag?: string
  remoteContact?: string
  cseq: number
  routeSet?: Array<string>
}

export interface SessionDialogListResponse {
  items: Array<SessionDialog>
  total: number
  page: number
  pageSize: number
}

export interface SessionStats {
  id: number
  timestamp: string
  sessionId: string
  pliSent: number
  pliResponse: number
  lastPliSentAt?: string
  lastKeyframeAt?: string
  audioRtcpRr: number
  audioRtcpSr: number
  videoRtcpRr: number
  videoRtcpSr: number
  data?: Record<string, unknown>
}

export interface SessionStatsListResponse {
  items: Array<SessionStats>
  total: number
  page: number
  pageSize: number
}

export interface SessionOverview extends ClientInfo {
  media?: Profile
  evidence?: Evidence
  sessionId: string
  createdAt?: string
  updatedAt?: string
  endedAt?: string
  direction?: string
  fromUri?: string
  toUri?: string
  sipCallId?: string
  finalState?: string
  endReason?: string
  authMode?: string
  trunkId?: number
  trunkName?: string
  sipUsername?: string
  rtpAudioPort?: number
  rtpVideoPort?: number
  rtcpAudioPort?: number
  rtcpVideoPort?: number
  sipOpusPt?: number
  audioProfile?: string
  videoProfile?: string
  videoRejected: boolean
  liveSeconds?: number
  liveState?: string
  liveDurationSec?: number
}
