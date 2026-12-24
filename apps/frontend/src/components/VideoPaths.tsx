import { VideoInsights } from './VideoInsights'

type Point = {
  packets: number
  frames: number
  gaps: number
  lastMarkerMs: number
}
type Path = { read: Point; written: Point; writeErrors: number }
function count(v: unknown) {
  return typeof v === 'number' && Number.isSafeInteger(v) && v >= 0
}
function valid(p: Point | undefined) {
  return p && [p.frames, p.packets, p.gaps, p.lastMarkerMs].every(count)
}
export function videoPaths(q: unknown) {
  const paths = q as Partial<Record<'downlink' | 'uplink', Path>> | undefined
  return (['downlink', 'uplink'] as const).flatMap((key) => {
    const p = paths?.[key]
    if (!p || !valid(p.read) || !valid(p.written) || !count(p.writeErrors))
      return []
    return [
      {
        key,
        label: key === 'downlink' ? 'SIP → WebRTC' : 'WebRTC → SIP',
        ...p,
      },
    ]
  })
}
export function VideoPaths({
  samples,
}: {
  samples: Array<{ time: number; quality: unknown }>
}) {
  const rows = samples.flatMap(({ time, quality }) =>
    videoPaths(quality).map((path) => ({ ...path, time })),
  )
  if (!rows.length) return null
  return (
    <div className="my-3 overflow-auto text-xs">
      <VideoInsights samples={samples} />
      <table className="w-full whitespace-nowrap text-left tabular-nums">
        <thead>
          <tr>
            {[
              'Sample',
              'Direction',
              'Packets',
              'Markers',
              'Gaps >250 ms',
              'Last marker age (ms)',
              'Write errors',
            ].map((title) => (
              <th className="p-1" key={title}>
                {title}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map(
            ({ time, key, label, read, written, writeErrors }, index) => {
              const age = (v: Point) =>
                v.lastMarkerMs > 0 && time >= v.lastMarkerMs
                  ? time - v.lastMarkerMs
                  : '—'
              return (
                <tr key={key + index} className="border-t">
                  <td className="p-1">{new Date(time).toLocaleTimeString()}</td>
                  <td>{label}</td>
                  {(['packets', 'frames', 'gaps'] as const).map((k) => (
                    <td key={k}>
                      {read[k]} → {written[k]}
                    </td>
                  ))}
                  <td>
                    {age(read)} → {age(written)}
                  </td>
                  <td className={writeErrors ? 'text-destructive' : ''}>
                    {writeErrors}
                  </td>
                </tr>
              )
            },
          )}
        </tbody>
      </table>
      <p className="mt-1 text-muted-foreground">
        Gateway read → write totals for primary video. Repacketization,
        injection and pauses can change counts. Writes do not confirm playback.
      </p>
    </div>
  )
}
