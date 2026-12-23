export interface Trunk {
  id: number
  public_id?: string
  publicId?: string
  in_use_by?: string | null
  inUseBy?: string | null
  name: string
  domain: string
  port: number
  username: string
  rtpProfile?: string
  transport: string
  enabled: boolean
  isDefault: boolean
  activeCallCount: number
  activeDestinations?: Array<string>
  leaseOwner: string
  leaseUntil: string
  lastRegisteredAt: string
  lastUnregisteredAt?: string
  isRegistered: boolean
  lastError: string
  sipAutoRegister?: boolean
  pnAppId?: string
  pnType?: string
  pnTokenMasked?: string
  pnUpdatedAt?: string
  lastOnlinePlatform?: string
  lastOnlineAt?: string
  pushContactReady?: boolean
  fcmTokenReady?: boolean
  fcmTokenMasked?: string
  fcmUpdatedAt?: string
  notifyUserBound?: boolean
  createdAt: string
  updatedAt: string
}

export type TestIncomingPushStyle = 'data' | 'message'

export type TestIncomingPushChannel = 'device' | 'firebase' | 'apns'

export interface TestIncomingPushResponse {
  trunkId: number
  sessionId: string
  channel?: TestIncomingPushChannel
  channels: Array<string>
  style?: TestIncomingPushStyle
  status: string
}

export interface UpdateTrunkPayload {
  name?: string
  domain?: string
  port?: number
  username?: string
  password?: string
  transport?: 'tcp' | 'udp'
  enabled?: boolean
  isDefault?: boolean
  updatedBy?: string
}

export interface CreateTrunkPayload {
  name: string
  domain: string
  port: number
  username: string
  password: string
  transport: 'tcp' | 'udp'
  enabled: boolean
  isDefault: boolean
}

export function normalizeTrunkUid(
  trunk: Pick<Trunk, 'public_id' | 'publicId'>,
) {
  return trunk.public_id ?? trunk.publicId ?? ''
}

export interface TrunkListResponse {
  items: Array<Trunk>
  total: number
  page: number
  pageSize: number
}

export interface TrunkListParams {
  page?: number
  pageSize?: number
  trunkId?: number
  trunkPublicId?: string
  search?: string
  createdAfter?: string
  createdBefore?: string
  sortBy?: string
  sortDir?: 'asc' | 'desc'
}
