import { isPath } from './rtp-path'
import type { Profile } from '@/components/MediaRoute'
import { MediaRouteHelp, RouteCell, routeLabel } from '@/components/MediaRoute'

export function routeEvents(
  samples: ReadonlyArray<{ time: number; path?: unknown }>,
) {
  const last = new Map<string, string>()
  const rows: Array<{
    time: number
    source: string
    label: string
    alert: boolean
  }> = []
  for (const { time, path } of samples) {
    if (!isPath(path)) continue
    function check(k: string, value: string) {
      if (!value || value === 'unknown') return
      const old = last.get(k)
      if (old && old !== value)
        rows.push({
          time,
          source: 'media',
          label: k + ' changed · ' + old + ' → ' + value,
          alert: k === 'Route',
        })
      last.set(k, value)
    }
    check('Route', path.route)
    for (const [i, name] of ['Audio', 'Video'].entries()) {
      check(name + ' source', path.peer[i])
      check(name + ' destination', path.dest[i])
    }
  }
  return rows
}
export function RouteDiagnostics({
  media,
  path,
}: {
  media?: Profile
  path?: unknown
}) {
  const e = media?.evidence
  if (!media || !e) return null
  const live = isPath(path) ? path : undefined
  return (
    <section className="my-3 rounded-xl border p-4 text-sm">
      <div className="flex flex-wrap items-center gap-3">
        <h3 className="font-semibold">
          Media Route <MediaRouteHelp />
        </h3>
        <RouteCell media={media} />
        <span className="text-muted-foreground">
          Requested {media.Requested || '—'} · K2 {media.Actual || '—'} · Policy{' '}
          {media.Configured || '—'}
        </span>
      </div>
      {e.retained && (
        <p className="mt-2 text-xs text-muted-foreground">
          แสดงผลสรุปตอนสิ้นสุดสาย ข้อมูลต้นทางบางส่วนอาจหมดอายุแล้ว
        </p>
      )}
      <div className="mt-2 grid gap-2 lg:grid-cols-2">
        {(['audio', 'video'] as const).map((k, i) => {
          const track = e[k]
          const src = live ? live.peer[i] : track?.src
          const dst = live ? live.dest[i] : track?.dst
          if (!track && !src && !dst) return null
          const changed =
            live && (src !== (track?.src || '') || dst !== (track?.dst || ''))
          return (
            <div key={k} className="rounded-lg bg-muted/50 p-3">
              <strong>
                {i ? 'Video' : 'Audio'} ·{' '}
                {changed
                  ? 'Updating…'
                  : track &&
                    [routeLabel(track.route), track.name, track.confidence]
                      .filter(Boolean)
                      .join(' · ')}
              </strong>
              <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-xs">
                <dt>Remote SDP</dt>
                <dd className="break-all font-mono">{track?.sdp || '—'}</dd>
                <dt>RTP source {live && '· live'}</dt>
                <dd className="break-all font-mono">{src || '—'}</dd>
                <dt>RTP destination {live && '· live'}</dt>
                <dd className="break-all font-mono">{dst || '—'}</dd>
              </dl>
            </div>
          )
        })}
      </div>
      <p className="mt-2 text-xs text-muted-foreground">
        {e.asterisk && 'SDP ระบุ Asterisk · '}Verified เมื่อรายงานหรือการตั้งค่า
        ตรงกับทะเบียน SDP และ RTP ทั้งสองทิศทาง · Observed พบปลายทางจริง ·
        Inferred ประเมินจาก SDP · IP หรือพอร์ตที่เปลี่ยนอาจเกิดจาก NAT การตรงกับ
        SDP เพียงอย่างเดียวยังยืนยันการข้าม Relay ไม่ได้
      </p>
    </section>
  )
}
