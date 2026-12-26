export interface Evidence {
  audioAsymmetric?: boolean
  sipServer?: string
  iceRoute?: string
  highRTT?: boolean
  answeredAt?: string
  cause?: string
  decision?: string
  sipCode?: number
  outcome?: string
  instance?: string
  gatewayVersion?: string
  audioGap?: boolean
  videoGap?: boolean
  reconnecting?: boolean
  audioCodec?: string
  videoCodec?: string
}
export interface Pulse {
  audioAsymmetric?: boolean
  iceRoute?: string
  rtt?: number
  highRTT?: boolean
  ice?: string
  held: boolean
  remoteHeld: boolean
  audioIn: number
  audioOut: number
  videoIn: number
  videoOut: number
  bytes: number[]
  frames: number[]
  audioGap: boolean
  videoGap: boolean
  reconnecting: boolean
}
export const results: Record<string, string> = {
  answered: 'Answered',
  busy: 'Busy / declined',
  no_answer: 'No answer',
  cancelled: 'Cancelled',
  failed: 'Setup failed',
  unknown: 'Unknown result',
  unverified: 'Open / unverified',
}
export function issues(e?: Evidence) {
  return [
    e?.highRTT && 'RTT >300 ms',
    e?.audioAsymmetric && 'Audio observed one way',
    e?.audioGap && 'Audio gap',
    e?.videoGap && 'Video gap',
    e?.reconnecting && 'Reconnecting',
  ]
    .filter(Boolean)
    .join(' · ')
}
export function timing(start?: string, end?: string) {
  if (!start || !end) return '—'
  const s = (Date.parse(end) - Date.parse(start)) / 1000
  if (!Number.isFinite(s) || s < 0) return '—'
  return Math.floor(s / 60) + 'm ' + Math.floor(s % 60) + 's'
}
export function age(ms: number) {
  return ms < 0 ? '—' : ms < 1000 ? ms + ' ms' : (ms / 1000).toFixed(1) + ' s'
}
