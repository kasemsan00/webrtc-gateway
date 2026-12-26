import type {
  SessionHistoryListParams,
  SessionHistoryListResponse,
} from '../types'
import { fetchJson, resolveGatewayApiBaseUrl } from '@/lib/http-client'
import { appendQuery } from '@/lib/http-query'

const API_BASE = resolveGatewayApiBaseUrl()

export async function fetchSessionHistory(
  params: SessionHistoryListParams = {},
): Promise<SessionHistoryListResponse> {
  const url = appendQuery(`${API_BASE}/sessions/history`, {
    minSeconds: params.minSeconds,
    maxSeconds: params.maxSeconds,
    sipServer: params.sipServer,
    iceRoute: params.iceRoute,
    outcome: params.outcome,
    platform: params.platform,
    trunk: params.trunk,
    issue: params.issue,
    instance: params.instance,
    clientVersion: params.clientVersion,
    gatewayVersion: params.gatewayVersion,
    codec: params.codec,
    sipCode: params.sipCode,
    page: params.page,
    pageSize: params.pageSize,
    search: params.search,
    direction: params.direction,
    state: params.state,
    endReason: params.endReason,
    mediaRoute: params.mediaRoute,
    sessionId: params.sessionId,
    createdAfter: params.createdAfter,
    createdBefore: params.createdBefore,
  })
  return fetchJson<SessionHistoryListResponse>(url)
}
