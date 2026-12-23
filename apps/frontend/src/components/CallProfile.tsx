import { useEffect, useState } from 'react'
import { routeReason } from './media-route-reason'
import { fetchJson, resolveGatewayApiBaseUrl } from '@/lib/http-client'

type Detail = {
  Requested: string
  Actual: string
  Reason: string
  ID: string
  Configured: string
  Audio: string
  Video: string
}
export function CallProfile({ id }: { id: string }) {
  const [data, set] = useState<Detail>()
  useEffect(() => {
    if (!id) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function load(attempt: number) {
      try {
        const d = await fetchJson<Detail>(
          resolveGatewayApiBaseUrl() +
            '/sip-call-profile?sessionId=' +
            encodeURIComponent(id),
          { signal: controller.signal },
        )
        if (controller.signal.aborted) return
        if (d.Configured) set(d)
        else if (attempt < 3) timer = setTimeout(() => load(attempt + 1), 5000)
      } catch {
        /* Optional on older gateway versions. */
      }
    }
    void load(0)
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [id])
  if (!data || data.ID !== id) return null
  const reason = routeReason(data.Reason)
  return (
    <small className="block text-muted-foreground ml-1">
      Policy {data.Configured} · Audio {data.Audio || '—'} · Video{' '}
      {data.Video || '—'}
      {data.Requested && (
        <span className="block">
          Requested {data.Requested} · Actual {data.Actual || 'unreported'}{' '}
          {reason && <span title={reason[1]}>({reason[0]})</span>}
        </span>
      )}
    </small>
  )
}
