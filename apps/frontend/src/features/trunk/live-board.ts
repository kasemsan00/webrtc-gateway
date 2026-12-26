import type { ActiveSession } from '@/features/active-sessions/types'
import type { Trunk } from '@/features/trunk/types'
import type { WSClient } from '@/features/ws-clients/types'
import { resolveWSClientPresenceLabel } from '@/features/ws-clients/types'
import {
  normalizeSessions,
  normalizeTrunks,
  normalizeWSClients,
} from '@/features/trunk/live-normalize'

/** Phase of one live call as seen from GET /api/sessions `state`. */
export type CallPhase = 'dialing' | 'incoming' | 'talking' | 'reconnecting'

/**
 * Overall state of one trunk on the live board, highest priority first:
 * talking > reconnecting > dialing/incoming > busy > online > error > offline > disabled.
 * `busy` means /api/trunks reports active calls that this gateway instance does
 * not list in /api/sessions (e.g. the call lives on another instance).
 */
export type TrunkLiveStatus =
  | 'talking'
  | 'reconnecting'
  | 'dialing'
  | 'incoming'
  | 'busy'
  | 'online'
  | 'error'
  | 'offline'
  | 'disabled'

export type LiveFilter = 'all' | 'online' | 'calling' | 'talking' | 'offline'

export interface SipParty {
  /** Main label: number / SIP user part, or the raw value if it is not a URI. */
  label: string
  /** Optional display name or host. */
  detail?: string
}

export type ScreenShareMode = 'sending' | 'receiving' | 'both'

export interface LiveCall {
  sessionId: string
  phase: CallPhase
  direction: 'inbound' | 'outbound' | 'unknown'
  remote: SipParty
  local: SipParty
  durationSec: number
  /** Server time the call started (RFC3339). */
  createdAt: string
  /** Server time the call was first answered (RFC3339), null while ringing. */
  answeredAt: string | null
  trunkId: number
  trunkName: string
  sipUsername: string
  /** Who on our side is on this call (agent / app / user), when known. */
  operator: CallOperator | null
  /** Active auxiliary screen-share direction on this session, or null when idle. */
  screenShare: ScreenShareMode | null
  /** True once the far end confirmed displaying an outbound screen share. */
  screenShareConfirmed: boolean
  /** True when the WS client handling this call opted into multiVideo. */
  multiVideo: boolean
  /** Negotiated audio codec label (e.g. Opus, PCMU). */
  audioCodec: string
  /** Negotiated video codec label (e.g. H264). */
  videoCodec: string
}

export type OperatorKind = 'agent' | 'app' | 'user' | 'line'

export type OperatorPlatform = 'ios' | 'android'

export interface CallOperator {
  kind: OperatorKind
  label: string
  platform?: OperatorPlatform
}

export interface TrunkLiveRow {
  trunk: Trunk
  status: TrunkLiveStatus
  calls: Array<LiveCall>
  /** Connected WS clients (apps/agents) bound to this trunk. */
  clients: Array<WSClient>
  /** Destinations from /api/trunks when sessions are not visible here. */
  fallbackDestinations: Array<string>
  /** True when at least one connected WS client on this trunk enabled multiVideo. */
  multiVideoReady: boolean
}

export interface LiveSummary {
  trunks: number
  online: number
  calling: number
  /** Outbound calls still dialing / ringing (subset of `calling`). */
  dialing: number
  /** Inbound calls still ringing (subset of `calling`). */
  incoming: number
  /** Connected calls, including reconnecting ones. */
  talking: number
  /** Connected calls currently reconnecting (subset of `talking`). */
  reconnecting: number
  /** Active calls currently sharing or viewing a screen (subset of `talking`). */
  screenSharing: number
  offline: number
  appsConnected: number
}

export function sessionCallPhase(
  session: Pick<ActiveSession, 'state' | 'direction'>,
): CallPhase | null {
  const state = session.state.trim().toLowerCase()
  switch (state) {
    case 'active':
      return 'talking'
    case 'reconnecting':
      return 'reconnecting'
    case 'incoming':
      return 'incoming'
    case 'new':
    case 'connecting':
    case 'ringing':
      return session.direction === 'inbound' ? 'incoming' : 'dialing'
    default:
      return null
  }
}

/**
 * Turns `"Alice" <sip:1001@pbx.example.com;transport=udp>` into
 * `{ label: '1001', detail: 'Alice' }`. Plain numbers pass through.
 */
export function parseSipParty(raw?: string): SipParty {
  const value = (raw ?? '').trim()
  if (!value) return { label: 'Unknown' }

  let displayName: string | undefined
  let uri = value
  const angle = value.match(/^(.*)<([^>]*)>/)
  if (angle) {
    displayName =
      angle[1]
        .trim()
        .replace(/^"(.*)"$/, '$1')
        .trim() || undefined
    uri = angle[2].trim()
  }

  const sip = uri.match(/^(?:sips?|tel):([^@;?]*)(?:@([^;?>]*))?/i)
  if (!sip) {
    return displayName
      ? { label: uri || displayName, detail: displayName }
      : { label: uri }
  }
  const user = decodeURIComponentSafe(sip[1])
  // The host group is optional, so it can be undefined at runtime.
  const host = (sip[2] as string | undefined)?.trim()
  const label = user || host || uri
  const detail =
    displayName && displayName !== label ? displayName : user ? host : undefined
  return detail ? { label, detail } : { label }
}

function decodeURIComponentSafe(value: string) {
  try {
    return decodeURIComponent(value)
  } catch {
    return value
  }
}

function normalizeDirection(direction: string): LiveCall['direction'] {
  if (direction === 'inbound' || direction === 'outbound') return direction
  return 'unknown'
}

export function formatCallCodecs(
  videoCodec?: string,
  audioCodec?: string,
): string {
  return [videoCodec?.trim(), audioCodec?.trim()].filter(Boolean).join(' + ')
}

function normalizeScreenShareMode(
  active?: boolean,
  direction?: string,
): ScreenShareMode | null {
  if (!active) return null
  switch (direction?.trim().toLowerCase()) {
    case 'sending':
      return 'sending'
    case 'receiving':
      return 'receiving'
    case 'both':
      return 'both'
    default:
      return 'sending'
  }
}

export function toLiveCall(session: ActiveSession): LiveCall | null {
  const phase = sessionCallPhase(session)
  if (!phase) return null
  const direction = normalizeDirection(session.direction)
  const remoteRaw =
    direction === 'inbound' ? session.from : session.to || session.from
  const localRaw = direction === 'inbound' ? session.to : session.from
  return {
    sessionId: session.id,
    phase,
    direction,
    remote: parseSipParty(remoteRaw),
    local: parseSipParty(localRaw || session.sipUsername),
    durationSec: Math.max(0, session.durationSec || 0),
    createdAt: session.createdAt || '',
    answeredAt: session.answeredAt ?? null,
    trunkId: session.trunkId || 0,
    trunkName: session.trunkName || '',
    sipUsername: session.sipUsername || '',
    operator: null,
    screenShare: normalizeScreenShareMode(
      session.screenShareActive,
      session.screenShareDirection,
    ),
    screenShareConfirmed: Boolean(session.screenShareConfirmed),
    multiVideo: false,
    audioCodec: (session.audioCodec ?? '').trim(),
    videoCodec: (session.videoCodec ?? '').trim(),
  }
}

const UUID_LIKE =
  /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

function clientOperatorKind(client: WSClient): OperatorKind {
  switch (resolveWSClientPresenceLabel(client)) {
    case 'agent':
      return 'agent'
    case 'public':
      return 'user'
    case 'mobile':
    default:
      return 'app'
  }
}

function clientOperatorLabel(client: WSClient): string {
  const subject = client.authSubject?.trim() ?? ''
  if (subject && !UUID_LIKE.test(subject)) return subject
  return client.sipUsername?.trim() || subject || client.clientId
}

function normalizeOperatorPlatform(
  platform?: string,
): OperatorPlatform | undefined {
  const value = platform?.trim().toLowerCase()
  if (value === 'ios') return 'ios'
  if (value === 'android') return 'android'
  return undefined
}

/**
 * Who is on our side of a call: the WS client bound to the session first, then
 * the trunk's `inUseBy` (preferred_username of the caller), then the trunk line.
 */
export function resolveCallOperator(
  call: Pick<LiveCall, 'sessionId'>,
  trunk: Pick<
    Trunk,
    'inUseBy' | 'in_use_by' | 'username' | 'lastOnlinePlatform'
  > | null,
  clients: Array<WSClient>,
): CallOperator | null {
  const inUseBy = (trunk?.inUseBy ?? trunk?.in_use_by ?? '').trim()
  const bound = call.sessionId
    ? clients.find((client) => client.sessionId === call.sessionId)
    : undefined
  if (bound) {
    const kind = clientOperatorKind(bound)
    const platform =
      normalizeOperatorPlatform(bound.devicePlatform) ??
      (kind === 'app'
        ? normalizeOperatorPlatform(trunk?.lastOnlinePlatform)
        : undefined)
    return {
      kind,
      label: inUseBy || clientOperatorLabel(bound),
      platform,
    }
  }
  if (inUseBy) {
    return {
      kind: 'user',
      label: inUseBy,
      platform: normalizeOperatorPlatform(trunk?.lastOnlinePlatform),
    }
  }
  const username = trunk?.username.trim()
  return username ? { kind: 'line', label: username } : null
}

/**
 * Seconds to show on a call timer: time since answer for connected calls
 * (falls back to call start when `answeredAt` is missing), time since start
 * while ringing. Uses server-relative offsets so local clock skew is ignored.
 */
export function callTimerSec(
  call: Pick<LiveCall, 'phase' | 'durationSec' | 'createdAt' | 'answeredAt'>,
  nowMs: number,
  fetchedAtMs: number,
) {
  const sinceStart =
    call.durationSec + Math.max(0, (nowMs - fetchedAtMs) / 1000)
  if (call.phase !== 'talking' && call.phase !== 'reconnecting') {
    return sinceStart
  }
  if (!call.answeredAt || !call.createdAt) return sinceStart
  const answerOffset =
    (Date.parse(call.answeredAt) - Date.parse(call.createdAt)) / 1000
  if (!Number.isFinite(answerOffset) || answerOffset < 0) return sinceStart
  return Math.max(0, sinceStart - answerOffset)
}

/** Rows with a live call keep the wide link layout; the rest go in the grid. */
export function isActiveLiveRow(row: Pick<TrunkLiveRow, 'status'>) {
  return (
    row.status === 'talking' ||
    row.status === 'reconnecting' ||
    row.status === 'dialing' ||
    row.status === 'incoming' ||
    row.status === 'busy'
  )
}

const CALL_PHASE_RANK: Record<CallPhase, number> = {
  talking: 0,
  reconnecting: 1,
  dialing: 2,
  incoming: 2,
}

function sortCalls(calls: Array<LiveCall>) {
  return [...calls].sort(
    (left, right) =>
      CALL_PHASE_RANK[left.phase] - CALL_PHASE_RANK[right.phase] ||
      right.durationSec - left.durationSec,
  )
}

export function deriveTrunkLiveStatus(
  trunk: Pick<
    Trunk,
    'enabled' | 'isRegistered' | 'lastError' | 'activeCallCount'
  >,
  calls: Array<Pick<LiveCall, 'phase'>>,
): TrunkLiveStatus {
  const phases = new Set(calls.map((call) => call.phase))
  if (phases.has('talking')) return 'talking'
  if (phases.has('reconnecting')) return 'reconnecting'
  if (phases.has('dialing')) return 'dialing'
  if (phases.has('incoming')) return 'incoming'
  if (trunk.activeCallCount > 0) return 'busy'
  if (!trunk.enabled) return 'disabled'
  if (trunk.isRegistered) return 'online'
  if (trunk.lastError.trim()) return 'error'
  return 'offline'
}

const STATUS_RANK: Record<TrunkLiveStatus, number> = {
  talking: 0,
  reconnecting: 1,
  dialing: 2,
  incoming: 2,
  busy: 3,
  // Idle trunks: online (ready) first, then register failures, offline,
  // and disabled last.
  online: 4,
  error: 5,
  offline: 6,
  disabled: 7,
}

export function groupClientsByTrunk(clients: Array<WSClient>) {
  const clientsByTrunk = new Map<number, Array<WSClient>>()
  for (const client of clients) {
    const trunkId = client.resolvedTrunkId ?? 0
    if (!client.trunkResolved || trunkId <= 0) continue
    const list = clientsByTrunk.get(trunkId) ?? []
    list.push(client)
    clientsByTrunk.set(trunkId, list)
  }
  return clientsByTrunk
}

/**
 * Inputs may be raw API payloads (fields missing / null, null entries); they
 * are normalised here first so nothing below calls methods on raw values.
 */
export function buildTrunkLiveRows(
  rawTrunks: ReadonlyArray<Trunk> | unknown,
  rawSessions: ReadonlyArray<ActiveSession> | unknown,
  rawClients: ReadonlyArray<WSClient> | unknown,
): Array<TrunkLiveRow> {
  const trunks = normalizeTrunks(rawTrunks)
  const sessions = normalizeSessions(rawSessions)
  const clients = normalizeWSClients(rawClients)
  const callsByTrunk = new Map<number, Array<LiveCall>>()
  for (const session of sessions) {
    const call = toLiveCall(session)
    if (!call || call.trunkId <= 0) continue
    const list = callsByTrunk.get(call.trunkId) ?? []
    list.push(call)
    callsByTrunk.set(call.trunkId, list)
  }

  const clientsByTrunk = groupClientsByTrunk(clients)

  const rows = trunks.map((trunk, index) => {
    const trunkClients = clientsByTrunk.get(trunk.id) ?? []
    const multiVideoReady = trunkClients.some((client) =>
      Boolean(client.multiVideo),
    )
    const calls = sortCalls(
      (callsByTrunk.get(trunk.id) ?? []).map((call) => {
        const boundClient = call.sessionId
          ? clients.find((client) => client.sessionId === call.sessionId)
          : undefined
        return {
          ...call,
          operator: resolveCallOperator(call, trunk, clients),
          multiVideo: Boolean(boundClient?.multiVideo || multiVideoReady),
        }
      }),
    )
    // Normalised destinations are already trimmed and non-empty.
    const fallbackDestinations =
      calls.length === 0 ? (trunk.activeDestinations ?? []) : []
    return {
      index,
      row: {
        trunk,
        status: deriveTrunkLiveStatus(trunk, calls),
        calls,
        clients: trunkClients,
        fallbackDestinations,
        multiVideoReady,
      } satisfies TrunkLiveRow,
    }
  })

  return rows
    .sort(
      (left, right) =>
        STATUS_RANK[left.row.status] - STATUS_RANK[right.row.status] ||
        left.index - right.index,
    )
    .map((entry) => entry.row)
}

/** Live calls that are not bound to any trunk (public / user-auth sessions). */
export function collectNonTrunkCalls(
  rawSessions: ReadonlyArray<ActiveSession> | unknown,
  rawClients: ReadonlyArray<WSClient> | unknown = [],
): Array<LiveCall> {
  const clients = normalizeWSClients(rawClients)
  return sortCalls(
    normalizeSessions(rawSessions)
      .map(toLiveCall)
      .filter((call): call is LiveCall => call !== null && call.trunkId <= 0)
      .map((call) => {
        const boundClient = call.sessionId
          ? clients.find((client) => client.sessionId === call.sessionId)
          : undefined
        return {
          ...call,
          operator: resolveCallOperator(call, null, clients) ?? {
            kind: 'user',
            label: call.sipUsername || call.local.label,
          },
          multiVideo: Boolean(boundClient?.multiVideo),
        }
      }),
  )
}

export function isCallingStatus(status: TrunkLiveStatus) {
  return status === 'dialing' || status === 'incoming'
}

export function isTalkingStatus(status: TrunkLiveStatus) {
  return status === 'talking' || status === 'reconnecting' || status === 'busy'
}

export function isOfflineStatus(status: TrunkLiveStatus) {
  return status === 'offline' || status === 'error' || status === 'disabled'
}

/**
 * Calls a row stands for: its visible sessions, or the trunk's own count when
 * the calls live on another gateway instance (`busy`).
 */
export function rowCallCount(
  row: Pick<TrunkLiveRow, 'calls' | 'status' | 'trunk'>,
) {
  if (row.calls.length > 0) return row.calls.length
  return row.status === 'busy' ? Math.max(1, row.trunk.activeCallCount) : 0
}

/**
 * Tile counts. Every live call lands in exactly one of Calling or In call, so
 * `calling + talking` equals the calls listed under "Live calls", including
 * direct (no-trunk) calls passed as `otherCalls`.
 */
export function summarizeLiveRows(
  rows: Array<TrunkLiveRow>,
  otherCalls: Array<Pick<LiveCall, 'phase' | 'screenShare'>> = [],
): LiveSummary {
  const summary: LiveSummary = {
    trunks: rows.length,
    online: 0,
    calling: 0,
    dialing: 0,
    incoming: 0,
    talking: 0,
    reconnecting: 0,
    screenSharing: 0,
    offline: 0,
    appsConnected: 0,
  }
  const countCall = (call: Pick<LiveCall, 'phase' | 'screenShare'>) => {
    if (call.screenShare) summary.screenSharing += 1
    switch (call.phase) {
      case 'dialing':
        summary.calling += 1
        summary.dialing += 1
        break
      case 'incoming':
        summary.calling += 1
        summary.incoming += 1
        break
      case 'reconnecting':
        summary.talking += 1
        summary.reconnecting += 1
        break
      case 'talking':
      default:
        summary.talking += 1
    }
  }
  for (const row of rows) {
    if (row.trunk.enabled && row.trunk.isRegistered) summary.online += 1
    if (isOfflineStatus(row.status)) summary.offline += 1
    if (row.clients.length > 0) summary.appsConnected += 1
    if (row.calls.length === 0) {
      summary.talking += rowCallCount(row)
      continue
    }
    row.calls.forEach(countCall)
  }
  otherCalls.forEach(countCall)
  return summary
}

export function matchesLiveFilter(row: TrunkLiveRow, filter: LiveFilter) {
  switch (filter) {
    case 'online':
      return row.trunk.enabled && row.trunk.isRegistered
    case 'calling':
      return row.calls.some(
        (call) => call.phase === 'dialing' || call.phase === 'incoming',
      )
    case 'talking':
      return (
        row.status === 'busy' ||
        row.calls.some(
          (call) => call.phase === 'talking' || call.phase === 'reconnecting',
        )
      )
    case 'offline':
      return isOfflineStatus(row.status)
    case 'all':
    default:
      return true
  }
}

/** `65` → `01:05`, `3725` → `1:02:05`. */
export function formatCallDuration(totalSec: number) {
  const safe = Math.max(0, Math.floor(totalSec))
  const hours = Math.floor(safe / 3600)
  const minutes = Math.floor((safe % 3600) / 60)
  const seconds = safe % 60
  const mm = String(minutes).padStart(2, '0')
  const ss = String(seconds).padStart(2, '0')
  return hours > 0 ? `${hours}:${mm}:${ss}` : `${mm}:${ss}`
}
