export type DashboardPeriod = 'day' | 'month' | 'year'

export type OperationalHealthState =
  | 'disabled'
  | 'connected'
  | 'degraded'
  | 'unavailable'
  | 'unknown'

export interface OperationalHealthComponent {
  state: OperationalHealthState
  reason?: string
  lastSuccessAt?: string
  lastFailureAt?: string
  details?: Record<string, number>
}

export interface DetailedHealthResponse {
  checkedAt: string
  components: Record<string, OperationalHealthComponent>
}

export interface DashboardSummaryMetrics {
  periodSessions: number
  activeSessions: number
  totalTrunks: number
  enabledTrunks: number
  registeredTrunks: number
  publicAccounts: number
  sessionDirectoryNow: number
  wsClients: number
  avgDurationSec: number
  maxDurationSec: number
}

export interface DashboardSummarySeriesPoint {
  bucket: string
  count: number
}

export interface DashboardSummaryStatePoint {
  state: string
  count: number
}

export interface DashboardSummaryTrunkPoint {
  trunkKey: string
  trunkName: string
  count: number
}

export interface DashboardSummaryDirectionPoint {
  direction: string
  count: number
}

export interface DashboardSummaryTerminalOutcomePoint {
  outcome: string
  direction: string
  sipStatusCode: number
  count: number
}

export interface DashboardSummaryTerminalTrunkPoint {
  trunkKey: string
  trunkName: string
  outcome: string
  count: number
}

export interface DashboardSummaryResponse {
  results?: DashboardSummaryTerminalOutcomePoint[]
  clients?: Array<{
    platform: string
    outcome: string
    count: number
    issues: number
  }>
  period: DashboardPeriod
  anchorDate: string
  timezone: string
  rangeStart: string
  rangeEnd: string
  metrics: DashboardSummaryMetrics
  series: Array<DashboardSummarySeriesPoint>
  states: Array<DashboardSummaryStatePoint>
  directions: Array<DashboardSummaryDirectionPoint>
  topTrunks: Array<DashboardSummaryTrunkPoint>
  terminalOutcomes: Array<DashboardSummaryTerminalOutcomePoint>
  terminalTrunks: Array<DashboardSummaryTerminalTrunkPoint>
}

export interface DashboardSummaryParams {
  period?: DashboardPeriod
  anchorDate?: string
}
