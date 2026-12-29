import { useEffect, useState } from 'react'
import { MetricHelp } from './metric-help'
import { isSummary, milliseconds } from './playout-data'
import type { FlowSummary } from './playout-data'
import { fetchJson, resolveGatewayApiBaseUrl } from '@/lib/http-client'

function CompletedCalls({ direct }: { direct: boolean }) {
  const [data, setData] = useState<FlowSummary | null>()
  useEffect(() => {
    const ctrl = new AbortController()
    fetchJson<unknown>(resolveGatewayApiBaseUrl() + '/sessions/flow-summary', {
      signal: ctrl.signal,
    })
      .then((raw) => {
        if (!ctrl.signal.aborted) setData(isSummary(raw) ? raw : null)
      })
      .catch(() => {
        if (!ctrl.signal.aborted) setData(null)
      })
    return () => ctrl.abort()
  }, [])
  if (!data)
    return (
      <p className="text-muted-foreground" role="status">
        {data === null
          ? 'Call summary unavailable. Reopen to retry.'
          : 'Loading completed calls…'}
      </p>
    )
  const group = direct ? data.direct : data.queue
  const metrics = new Map(Object.entries(group.metrics))
  const rows = [
    ...(!direct
      ? [
          ['sipSilence', 'Prompt RTP gap'],
          ['afterAnswerRtp', 'Answer → First video RTP'],
          ['frameGap', 'Frame gap at handoff'],
          ['beforeAnswer', 'Gap before answer'],
          ['afterAnswer', 'Gap after answer'],
          ['beforeAction', 'Gap before action'],
        ]
      : []),
    ['offerTotal', 'Recipient offer → Answer'],
    ['offerGather', 'Recipient ICE wait'],
    ['maxCameraSpan', 'Camera → Gateway · Max IDR span'],
    ['maxCameraGap', 'Camera → Gateway · Max gap'],
    ['sourceIdr', 'First live RTP → IDR'],
    ['idrWrite', 'IDR → First write'],
    ['writeRender', 'Matched write → Render'],
    ['answerIdr', 'Answer → IDR'],
    ['answerWrite', 'Answer → Write'],
    ['answerRender', 'Answer → Render'],
    ['actionFrame', 'Action → Render'],
    ['answerSource', 'Answer → Sender audio'],
    ['sourceToMatch', 'First send → Matched send'],
    ['opusTransit', 'Matched SIP transit'],
    ['audioRelay', 'First audio RTP → Write'],
    ['answerAudioWrite', 'Answer → Audio write'],
    ['actionAudioWrite', 'Action → Audio write'],
    ['maxVideoIn', 'Max video ingress gap'],
    ['maxVideoOut', 'Max video write gap'],
    ['maxIdrSpan', 'Max IDR packet span'],
    ['maxVideoLocal', 'Max last packet → Write'],
    ['liveMaxGap', 'Live video · Max gap'],
    ['liveFrameP95', 'Live video · Per-call P95'],
    ['callerSpacing', 'Caller Opus deviation'],
    ['recipientSpacing', 'Recipient Opus deviation'],
    ['callerJitter', 'Caller audio jitter'],
    ['recipientJitter', 'Recipient audio jitter'],
    ['callerPLC', 'Caller concealment'],
    ['recipientPLC', 'Recipient concealment'],
  ]
  return (
    <div className="space-y-2">
      <p className="leading-5 text-muted-foreground">
        {group.calls} completed {direct ? 'direct' : 'queue'} calls on this
        Gateway · Last {data.limit}{' '}
        {data.retained ? 'on this release' : 'since restart'} · P95 from{' '}
        {data.minimumP95} samples
      </p>
      {group.calls > 0 && (
        <table className="w-full text-right [&_th]:font-medium [&_td]:py-1.5 [&_td]:pl-1">
          <caption className="sr-only">Completed calls by metric</caption>
          <thead>
            <tr className="text-muted-foreground">
              <th className="text-left">Metric</th>
              <th>n</th>
              <th>Mean</th>
              <th>P95</th>
            </tr>
          </thead>
          <tbody>
            {rows.map(([key, label]) => {
              const m = metrics.get(key)
              return (
                <tr key={key} className="border-t">
                  <th scope="row" className="text-left">
                    {label}
                  </th>
                  <td>{m?.n ?? 0}</td>
                  <td>{milliseconds(m?.meanMs)}</td>
                  <td>
                    {m && m.n > 0 && m.n < data.minimumP95 ? (
                      <span className="text-muted-foreground">
                        {data.minimumP95 - m.n} more
                      </span>
                    ) : (
                      milliseconds(m?.p95Ms)
                    )}
                  </td>
                </tr>
              )
            })}
          </tbody>
        </table>
      )}
      <p className="leading-5 text-muted-foreground">
        {direct
          ? 'Answer starts at the recipient’s SIP 200 OK.'
          : 'Answer starts at Gateway confirmation of the agent’s accept.'}{' '}
        Action starts when the receiving app answers. Each metric counts only
        measured calls. Audio write ends at the Gateway. Live video gaps use
        receiver callbacks. Reopen for the latest results.
      </p>
    </div>
  )
}

export function FlowHistory({ direct }: { direct: boolean }) {
  const [open, setOpen] = useState(false)
  return (
    <div className="rounded-md border px-3 py-2">
      <div className="flex items-center gap-1">
        <button
          type="button"
          aria-expanded={open}
          className="cursor-pointer font-medium hover:underline"
          onClick={() => setOpen(!open)}
        >
          {direct ? 'Direct' : 'Queue'} call averages and P95
        </button>
        <MetricHelp name="Completed calls" />
        <span className="ml-auto text-muted-foreground" aria-hidden="true">
          {open ? '−' : '+'}
        </span>
      </div>
      {open && (
        <div className="mt-2">
          <CompletedCalls direct={direct} />
        </div>
      )}
    </div>
  )
}
