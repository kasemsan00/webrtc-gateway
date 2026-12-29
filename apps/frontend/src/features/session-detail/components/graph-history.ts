import { useEffect, useState } from 'react'
import { fetchJson, resolveGatewayApiBaseUrl } from '@/lib/http-client'

type GraphPoint = {
  time: number
  step: number
  bytes: Array<number>
  rtt?: number
  min?: number
  max?: number
  gaps: number
  samples: number
  path?: unknown
}
type GraphPage = { items: Array<GraphPoint>; more: boolean }

// Fetch graph counters independently of the diagnostic evidence page limit.
// Keep each render bounded, even for sessions lasting many hours.
export async function graphWindow(
  id: string,
  signal: AbortSignal,
  before?: number,
) {
  const base =
    resolveGatewayApiBaseUrl() +
    '/sessions/' +
    encodeURIComponent(id) +
    '/graph'
  const points: Array<GraphPoint> = []
  let more = false
  for (let page = 0; page < 4; page++) {
    const data: GraphPage = await fetchJson<GraphPage>(
      base + (before ? '?before=' + before : ''),
      { signal },
    )
    for (const point of data.items) {
      if (
        !Number.isSafeInteger(point.time) ||
        (before !== undefined && point.time >= before) ||
        !Number.isInteger(point.step) ||
        point.step < 1 ||
        point.step > 60 ||
        !Array.isArray(point.bytes) ||
        point.bytes.length !== 4 ||
        !point.bytes.every(Number.isFinite)
      )
        throw Error('Invalid graph sample')
      before = point.time
      points.push(point)
    }
    more = data.more
    if (!more || !data.items.length) break
  }
  const samples = points
    .reverse()
    .map(({ bytes, rtt, ...point }) => ({ ...point, p: { bytes, rtt } }))
  return { samples, more }
}

export function useGraphHistory(
  id: string,
  endedAt: string | undefined,
  reload: number,
) {
  const [history, setHistory] =
    useState<Awaited<ReturnType<typeof graphWindow>>>()
  const [failed, setFailed] = useState(false)
  const [pages, setPages] = useState<Array<number>>([])
  useEffect(() => {
    setPages([])
  }, [id, endedAt, reload])
  const before = pages.at(-1)
  useEffect(() => {
    setHistory(undefined)
    setFailed(false)
    if (!endedAt) return
    const ac = new AbortController()
    void graphWindow(id, ac.signal, before)
      .then((data) => {
        if (!ac.signal.aborted) setHistory(data)
      })
      .catch(() => {
        if (!ac.signal.aborted) setFailed(true)
      })
    return () => ac.abort()
  }, [id, endedAt, reload, before])
  const first = history?.samples[0]
  return {
    history,
    failed,
    older:
      history?.more && first
        ? () => setPages([...pages, first.time])
        : undefined,
    newer: pages.length ? () => setPages(pages.slice(0, -1)) : undefined,
  }
}
