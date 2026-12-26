import type { Trunk } from '../types'
import { hasCall } from '@/features/ws-clients/types'
import type { WSClient } from '@/features/ws-clients/types'
import { ClientBadge } from '@/components/ClientBadge'

export function TrunkClients({
  clients,
  lastPlatform,
}: {
  clients: Array<WSClient> | null
  lastPlatform?: string
}) {
  if (!clients)
    return <span className="text-muted-foreground">Unavailable</span>
  if (!clients.length) {
    const platform = lastPlatform?.trim().toLowerCase()
    return platform ? (
      <span className="inline-flex items-center gap-1 text-xs text-muted-foreground">
        Last <ClientBadge client={{ clientPlatform: platform }} />
      </span>
    ) : (
      <span className="text-muted-foreground" title="No connected client">
        —
      </span>
    )
  }
  const groups = new Map<string, { client: WSClient; count: number }>()
  for (const client of clients) {
    const key = JSON.stringify([
      client.clientPlatform,
      client.clientInferred,
      client.clientOS,
      client.clientVersion,
    ])
    const group = groups.get(key)
    if (group) group.count++
    else groups.set(key, { client, count: 1 })
  }
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {Array.from(groups, ([key, { client, count }]) => (
        <span key={key} className="inline-flex items-center gap-1">
          <ClientBadge client={client} />
          {count > 1 && (
            <span className="text-xs text-muted-foreground">×{count}</span>
          )}
        </span>
      ))}
    </div>
  )
}

export function readiness(t: Trunk, clients: WSClient[] | null) {
  if (!t.enabled) return 'Disabled'
  if (!t.isRegistered) return t.lastError ? 'SIP error' : 'Not registered'
  if (!clients) return 'WS unavailable'
  if (!clients.length)
    return t.pushContactReady ? 'Push contact only' : 'No linked client'
  if (clients.some((c) => c.availability === 'idle' && !hasCall(c)))
    return 'Registered · idle client'
  if (clients.every((c) => c.availability === 'unavailable'))
    return 'Client unavailable'
  return clients.some(hasCall) ? 'In call' : 'Check availability'
}
export function Readiness({
  trunk,
  clients,
}: {
  trunk: Trunk
  clients: WSClient[] | null
}) {
  return (
    <div className="mt-1 text-xs text-muted-foreground">
      <div>{readiness(trunk, clients)}</div>
      {clients?.map((c) => (
        <a
          className="mr-2 inline-block underline"
          key={c.clientId}
          title={c.clientId}
          href={
            import.meta.env.BASE_URL +
            'ws-clients?search=' +
            encodeURIComponent(c.clientId)
          }
        >
          {c.clientId.slice(0, 7)} · {c.availability || 'unknown'}
        </a>
      ))}
      {clients?.length === 0 && trunk.lastOnlineAt && (
        <time>Last {new Date(trunk.lastOnlineAt).toLocaleString()}</time>
      )}
    </div>
  )
}
