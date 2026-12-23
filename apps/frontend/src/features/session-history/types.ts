export interface SessionHistory {
  media?: import('@/components/MediaRoute').Profile
  sessionId: string
  createdAt: string
  updatedAt: string
  endedAt: string
  direction: string
  fromUri: string
  toUri: string
  sipCallId: string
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
