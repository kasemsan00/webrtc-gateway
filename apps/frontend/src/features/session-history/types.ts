import type { Evidence } from '@/features/incidents/model'
import type { ClientInfo } from '@/components/ClientBadge'
export interface SessionHistory extends ClientInfo {
  evidence?: Evidence
  media?: import('@/components/MediaRoute').Profile
  sessionId: string
  createdAt: string
  updatedAt: string
  endedAt: string
  direction: string
  fromUri: string
  toUri: string
  sipCallId: string
  liveState?: string
  finalState: string
  endReason: string
  authMode?: string
  trunkId?: number
  trunkName?: string
  sipUsername?: string
}

export interface SessionHistoryListResponse {
  items: Array<SessionHistory>
  total: number
  page: number
  pageSize: number
}

export interface SessionHistoryListParams {
  sipServer?: string
  minSeconds?: string
  maxSeconds?: string
  iceRoute?: string
  outcome?: string
  platform?: string
  trunk?: string
  issue?: string
  instance?: string
  clientVersion?: string
  gatewayVersion?: string
  codec?: string
  sipCode?: string
  after?: string
  before?: string
  mediaRoute?: string
  page?: number
  pageSize?: number
  search?: string
  direction?: string
  state?: string
  endReason?: string
  sessionId?: string
  createdAfter?: string
  createdBefore?: string
}
