import { useEffect, useState } from 'react'
import { fetchSessionLiveDiagnostics } from '../services/active-sessions-api'
import type { ActiveSession, SessionLiveDiagnostics } from '../types'
import { VideoPaths } from '@/components/VideoPaths'
import { RouteCell, routeKey } from '@/components/MediaRoute'

const streams = ['audioIn', 'audioOut', 'videoIn', 'videoOut'] as const

function valid(sample: Partial<SessionLiveDiagnostics>) {
  return (
    !!sample.transport &&
    Number.isFinite(sample.sampledAtMs) &&
    streams.every((k) => {
      const v = sample[k]
      return (
        v && [v.packets, v.bytes, v.lost, v.jitterMs].every(Number.isFinite)
      )
    })
  )
}

function rate(
  now: number | undefined,
  then: number | undefined,
  elapsed: number,
  multiplier: number,
) {
  if (
    now === undefined ||
    then === undefined ||
    elapsed <= 0 ||
    elapsed > 10000 ||
    now < then
  )
    return '—'
  return (((now - then) * multiplier) / elapsed).toFixed(1)
}

export function MediaQuality({
  sessions,
  selected,
  onSelect,
}: {
  sessions: Array<ActiveSession>
  selected?: string
  onSelect?: (id: string) => void
}) {
  const [localId, setLocal] = useState('')
  const id = selected ?? localId
  const select = onSelect ?? setLocal
  const current = sessions.find((s) => s.id === id)
  const [[stats, previous], setStats] = useState<
    [SessionLiveDiagnostics?, SessionLiveDiagnostics?]
  >([])
  const [failed, setFailed] = useState(false)
  const key = current?.id
  useEffect(() => {
    setStats([])
    setFailed(false)
    if (!key) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout>
    async function sample(sessionId: string) {
      if (!document.hidden) {
        try {
          const next = await fetchSessionLiveDiagnostics(sessionId)
          if (next.sessionId !== sessionId || !valid(next))
            throw Error('Missing diagnostics')
          if (!stopped) {
            setStats(([last]) => [next, last])
            setFailed(false)
          }
        } catch {
          if (!stopped) setFailed(true)
        }
      }
      if (!stopped) timer = setTimeout(() => void sample(sessionId), 3000)
    }
    void sample(key)
    return () => {
      stopped = true
      clearTimeout(timer)
    }
  }, [key])
  const data = stats?.sessionId === key ? stats : undefined
  const ms = (n?: number) =>
    typeof n === 'number' && Number.isFinite(n) ? n.toFixed(1) + ' ms' : '—'
  return (
    <section
      id="monitor"
      aria-label="Media Quality"
      className="mb-4 rounded-lg border p-3 text-sm"
    >
      <div className="flex flex-wrap items-center gap-3">
        <strong>Media Quality</strong>
        <span>
          Direct RTP{' '}
          {sessions.filter((s) => routeKey(s.media) === 'direct').length}
        </span>
        <span>
          RTPengine{' '}
          {sessions.filter((s) => routeKey(s.media) === 'relay').length}
        </span>
        <select
          aria-label="Monitor session"
          className="max-w-full rounded border bg-background p-1"
          value={key ?? ''}
          onChange={(e) => select(e.target.value)}
        >
          <option value="">Select a call to monitor</option>
          {sessions.map((s) => (
            <option key={s.id} value={s.id}>
              {s.from} → {s.to} · {s.id}
            </option>
          ))}
        </select>
        {current && <RouteCell media={current.media} />}
      </div>
      <p className="my-2 text-xs text-muted-foreground">
        Filtered calls · ↓ SIP to app · ↑ App to SIP · — no sample. Gap =
        previously seen RTP silent for 8s, excluding known hold. Check mute,
        silence suppression and camera state.
      </p>
      {current &&
        (failed ? (
          <p role="status">Diagnostics unavailable. Retrying…</p>
        ) : !data ? (
          <p>Loading diagnostics…</p>
        ) : (
          <>
            <p className="my-2 text-xs text-muted-foreground">
              WebRTC RTT {ms(data.transport.rttMs)} · {data.audioCodec || '—'} /{' '}
              {data.videoCodec || '—'} · ICE{' '}
              {data.transport.iceConnectionState || '—'} · WebRTC{' '}
              {data.transport.route === 'relay'
                ? 'TURN'
                : data.transport.route || 'unknown'}{' '}
              {data.transport.localProtocol} ·{' '}
              {data.held
                ? 'Local hold'
                : data.remoteHeld
                  ? 'Remote hold'
                  : 'No reported hold'}{' '}
              ·{' '}
              {current.screenShareActive ? 'Sharing screen' : 'No screen share'}{' '}
              · Updated {new Date(data.sampledAt).toLocaleTimeString()}
            </p>
            {data.videoQuality && (
              <p className="mb-2 text-xs text-muted-foreground">
                Primary SIP video · Invalid RTP {data.videoQuality.badRtp} ·
                Invalid RTCP {data.videoQuality.badRtcp} · Unexpected PT{' '}
                {data.videoQuality.unexpectedPt}
              </p>
            )}
            <VideoPaths
              samples={[{ time: data.sampledAtMs, quality: data.videoQuality }]}
            />
            <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
              {streams.map((name, i) => {
                const stream = data[name]
                const prior = previous?.[name]
                const elapsed =
                  data.sampledAtMs - (previous?.sampledAtMs ?? data.sampledAtMs)

                return (
                  <div key={name} className="rounded bg-muted p-2 tabular-nums">
                    <strong>
                      {['Audio in', 'Audio out', 'Video in', 'Video out'][i]}
                    </strong>
                    <div>
                      {stream.packets} packets ·{' '}
                      {name.startsWith('audio') ? 'N/A' : stream.lost} lost
                    </div>
                    <div>
                      {rate(stream.bytes, prior?.bytes, elapsed, 8)} kbps{' '}
                      {name.startsWith('video') && (
                        <>
                          {' '}
                          · {rate(
                            stream.frames,
                            prior?.frames,
                            elapsed,
                            1000,
                          )}{' '}
                          FPS
                        </>
                      )}
                    </div>
                    <div>
                      Jitter{' '}
                      {name.startsWith('audio') ? 'N/A' : ms(stream.jitterMs)}
                    </div>
                    <div>
                      Last RTP{' '}
                      {stream.lastPacketAt
                        ? new Date(stream.lastPacketAt).toLocaleTimeString()
                        : '—'}
                    </div>
                    {stream.width && stream.height ? (
                      <div>
                        {stream.width} × {stream.height}
                      </div>
                    ) : null}
                  </div>
                )
              })}
            </div>
          </>
        ))}
    </section>
  )
}
