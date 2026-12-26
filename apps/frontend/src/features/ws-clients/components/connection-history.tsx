import { useEffect, useState } from 'react'
import { ClientBadge, type ClientInfo } from '@/components/ClientBadge'
import { fetchJson, resolveGatewayApiBaseUrl } from '@/lib/http-client'
type RecordItem = ClientInfo & {
  clientId: string
  trunkId?: number
  event: string
  at: string
  sessionIds?: string[]
}
export function ConnectionHistory({ query }: { query: string }) {
  const [open, setOpen] = useState(false),
    [items, set] = useState<RecordItem[]>(),
    [error, fail] = useState(false)
  useEffect(() => {
    if (!open) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout>
    async function run() {
      try {
        const rows = await fetchJson<RecordItem[]>(
          resolveGatewayApiBaseUrl() + '/ws-clients/history',
        )
        if (!stopped) {
          set(rows.reverse())
          fail(false)
        }
      } catch {
        if (!stopped) fail(true)
      }
      if (!stopped) timer = setTimeout(run, 10000)
    }
    void run()
    return () => {
      stopped = true
      clearTimeout(timer)
    }
  }, [open])
  const filtered = items?.filter((i) =>
    [i.clientId, i.clientPlatform, i.trunkId, i.event, ...(i.sessionIds ?? [])]
      .join(' ')
      .toLowerCase()
      .includes(query.trim().toLowerCase()),
  )
  return (
    <details
      onToggle={(e) => setOpen(e.currentTarget.open)}
      className="mb-3 rounded-lg border p-3 text-xs"
    >
      <summary className="cursor-pointer font-medium">
        Connection history · latest 300 events on this gateway since restart
      </summary>
      <div className="mt-2 max-h-56 overflow-auto">
        {error
          ? 'History unavailable'
          : !filtered
            ? 'Loading…'
            : !filtered.length
              ? 'No matching events'
              : filtered.map((i) => (
                  <div
                    key={i.at + i.clientId + i.event}
                    className="flex flex-wrap items-center gap-3 border-t py-1"
                  >
                    <time>{new Date(i.at).toLocaleString()}</time>
                    <strong>{i.event}</strong>
                    <ClientBadge client={i} />
                    <code>{i.clientId}</code>
                    {i.trunkId ? 'Trunk #' + i.trunkId : ''}{' '}
                    {i.sessionIds?.join(', ')}
                  </div>
                ))}
      </div>
    </details>
  )
}
