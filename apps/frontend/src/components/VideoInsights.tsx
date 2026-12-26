import { useState } from 'react'

type Metrics = {
  Client?: { At: number; Video: Record<string, number | string | null> }
  Feedback: Record<
    string,
    { Sent: number; Responses: number; LastMs: number; TotalMs: number }
  >
  Timeline: Record<string, number>
  UpUs: Array<number>
  DownUs: Array<number>
  IDRs: number
  Held: number
  GateMs: number
  Injected: number
  Repacked: number
  Queue: number
  OldDrops: number
  Timeouts: number
}
function delay(h: Array<number>) {
  return h[0]
    ? h
        .slice(1)
        .map((v) => v / 1000)
        .join(' / ') + ' ms'
    : '—'
}
export function VideoInsights({
  samples,
}: {
  samples: Array<{ time: number; quality: unknown }>
}) {
  const [selected, select] = useState(0)
  const list = samples.flatMap(({ time, quality }) => {
    const m = (quality as { insights?: Partial<Metrics> } | undefined)?.insights
    return m?.Timeline &&
      m.Feedback &&
      Array.isArray(m.UpUs) &&
      Array.isArray(m.DownUs)
      ? [{ m: m as Metrics, time }]
      : []
  })
  if (!list.length) return null
  const { m, time } = list.find((x) => x.time === selected) ?? list[0]
  const v = m.Client?.Video
  const value = (key: string) => v?.[key] ?? '—'
  return (
    <section
      aria-label="Video diagnostics"
      className="mb-4 space-y-3 rounded-lg border p-3 tabular-nums"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <strong className="text-sm">Video diagnostics</strong>
        {list.length > 1 && (
          <select
            aria-label="Diagnostic sample"
            className="rounded border bg-background p-1"
            value={time}
            onChange={(e) => select(Number(e.target.value))}
          >
            {list.map((x) => (
              <option key={x.time} value={x.time}>
                {new Date(x.time).toLocaleTimeString()} ·{' '}
                {x.m.Client?.Video.Width ?? '—'} ×{' '}
                {x.m.Client?.Video.Height ?? '—'}
              </option>
            ))}
          </select>
        )}
      </div>
      <div className="grid gap-3 lg:grid-cols-2">
        <div className="space-y-1 rounded bg-muted p-3">
          <strong>
            {v?.platform === 'android' ? 'Android' : v ? 'Electron' : 'Client'}{' '}
            · {value('policy')}
          </strong>
          {v && m.Client ? (
            <>
              <p>
                Reported {new Date(m.Client.At).toLocaleTimeString()} · Age{' '}
                {Math.max(0, time - m.Client.At)} ms
              </p>
              <p>
                Send {value('TxWidth')} × {value('TxHeight')} · Receive{' '}
                {value('Width')} × {value('Height')}
              </p>
              <p>
                FPS · Capture {value('Capture')} · Encode {value('EncodeFPS')} ·
                Decode {value('DecodeFPS')} · Render {value('RenderFPS')}
              </p>
              <p>
                Frames · Encoded {value('Encoded')} · Decoded {value('Decoded')}{' '}
                · Presented {value('Rendered')} · Dropped {value('Dropped')}
              </p>
              <p>
                Keyframes · Encoded {value('TxKeys')} · Decoded {value('Keys')}
              </p>
              <p>
                Freezes {value('Freezes')} · Frozen {value('FrozenMs')} ms · Max
                display gap {value('FrameGap')} ms
              </p>
              <p>
                Jitter buffer mean {value('BufferMs')} ms · Lost {value('Lost')}{' '}
                · NACK {value('Nack')} · PLI {value('PLI')}
              </p>
              <p>
                Available {value('Available')} bps · Target {value('Target')}{' '}
                bps · Limit {value('limit')}
              </p>
              <p>
                Encoder {value('encoder')} · Decoder {value('decoder')}
              </p>
              <p>
                Client startup (ms) · Decode observed {value('FirstDecoded')} ·
                Display {value('FirstRendered')} · HD {value('FirstHD')}
              </p>
            </>
          ) : (
            <p>Waiting for a compatible video client</p>
          )}
        </div>
        <div className="space-y-1 rounded bg-muted p-3">
          <strong>Gateway · P50 / P95 / P99 upper bounds</strong>
          <p>WebRTC read to SIP write · {delay(m.UpUs)}</p>
          <p>SIP reorder through release callback · {delay(m.DownUs)}</p>
          <p>
            Queue {m.Queue} · Late drops {m.OldDrops} · Timeouts {m.Timeouts}
          </p>
          <p>
            IDRs {m.IDRs} · Gate {m.GateMs} ms · Held packets {m.Held}
          </p>
          <p>
            Parameter sets injected {m.Injected} · STAP-A units split{' '}
            {m.Repacked}
          </p>
          <strong>Browser feedback · sent / next IDR / mean / last</strong>
          {Object.entries(m.Feedback).map(([k, r]) => (
            <p key={k}>
              {k} · {r.Sent} / {r.Responses} /{' '}
              {r.Responses ? Math.round(r.TotalMs / r.Responses) : '—'} /{' '}
              {r.Responses ? r.LastMs : '—'} ms
            </p>
          ))}
        </div>
      </div>
      <div>
        <strong>Gateway startup · ms from session creation</strong>
        <div className="mt-1 flex flex-wrap gap-2">
          {Object.entries(m.Timeline)
            .sort((a, b) => a[1] - b[1])
            .map(([k, t]) => (
              <span key={k} className="rounded border px-2 py-1">
                {k} {t}
              </span>
            ))}
        </div>
      </div>
      <p className="text-muted-foreground">
        Client times start at session discovery. Only the latest pending
        feedback is paired with the next uplink IDR. Missing measurements appear
        as —.
      </p>
    </section>
  )
}
