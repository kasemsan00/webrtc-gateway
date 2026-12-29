import { Link } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { routeReason } from './media-route-reason'
import { issues } from '@/features/incidents/model'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { fetchActiveSessions } from '@/features/active-sessions/services/active-sessions-api'

type Track = {
  route: Route
  confidence: string
  name?: string
  sdp?: string
  src?: string
  dst?: string
  same?: boolean
}
export type Profile = {
  evidence?: {
    route: Route
    confidence?: string
    code?: string
    audio?: Track
    video?: Track
    asterisk?: boolean
    retained?: boolean
  }
  Configured: string
  Audio: string
  Video: string
  Requested: string
  Actual: string
  Reason: string
}
const routes = {
  direct: [
    'Direct RTP',
    'bg-emerald-500/10 text-emerald-700 dark:text-emerald-400',
  ],
  relay: ['RTPengine', 'bg-amber-500/10 text-amber-800 dark:text-amber-400'],
  pbx: ['Direct PBX', 'bg-blue-500/10 text-blue-700 dark:text-blue-400'],
  failed: ['SDP failed', 'bg-rose-500/10 text-foreground'],
  nomedia: ['No media evidence', 'bg-sky-500/10 text-foreground'],
  detecting: ['Detecting', 'bg-sky-500/10 text-foreground'],
  matched: ['RTP matches SDP', 'bg-sky-500/10 text-foreground'],
  peer: ['RTP endpoint', 'bg-sky-500/10 text-foreground'],
  pbxsdp: ['Asterisk SDP', 'bg-sky-500/10 text-foreground'],
  sdp: ['SDP only', 'bg-sky-500/10 text-foreground'],
  pbxpeer: ['PBX endpoint', 'bg-sky-500/10 text-foreground'],
  proxy: ['Other relay', 'bg-sky-500/10 text-foreground'],
  mixed: ['Mixed routes', 'bg-sky-500/10 text-foreground'],
  partial: ['Partial evidence', 'bg-sky-500/10 text-foreground'],
  conflict: ['Conflict', 'bg-rose-500/10 text-foreground'],
  unknown: ['Unknown', 'bg-muted text-muted-foreground'],
} as const
type Route = keyof typeof routes
const keys = Object.keys(routes) as Array<Route>
const meanings: Record<Route, string> = {
  direct:
    'SIP ผ่าน Kamailio แต่สื่อวิ่งตรงระหว่าง Gateway กับ Asterisk จึงไม่ผ่าน RTPengine',
  pbx: 'ตั้งค่า Gateway ให้เชื่อม Asterisk โดยตรง ตรวจสอบระดับความมั่นใจก่อนสรุปเส้นทางจริง',
  relay: 'พบรายงาน RTPengine หรือปลายทางตรงกับทะเบียน RTPengine',
  failed: 'เจรจา SDP ล้มเหลว ดูรหัส SIP และเหตุผลจบสาย',
  nomedia: 'สายจบด้วยข้อผิดพลาดและไม่มีหลักฐานสื่อที่เก็บไว้',
  detecting: 'สายยังทำงานอยู่ รอข้อมูล SDP หรือ RTP',
  matched:
    'พบ IP และพอร์ต RTP ตรงกับ SDP อย่างน้อยหนึ่งทิศทาง ถ้า SDP ระบุ Asterisk และตรงทั้งขารับและส่งของทุกสื่อที่ตรวจพบ จะแสดง RTP ↔ Asterisk SDP การตรงกันยังยืนยันการข้าม Relay ไม่ได้',
  peer: 'พบปลายทาง RTP แต่ยังระบุบทบาทไม่ได้',
  pbxsdp: 'SDP ระบุชื่อ Asterisk แต่ไม่มีข้อมูล RTP ยืนยัน',
  sdp: 'พบเฉพาะปลายทางใน SDP',
  pbxpeer: 'ตรงกับ IP และช่วงพอร์ต PBX ในทะเบียน',
  proxy: 'ตรงกับช่วงพอร์ตตัวกลางอื่นในทะเบียน',
  mixed: 'เสียงและภาพมีบทบาทปลายทางต่างกัน',
  partial: 'หลักฐานเสียงและภาพต่างกัน ดูแยกในรายละเอียด',
  conflict: 'รายงานเส้นทางหรือบทบาทของปลายทางขัดกัน ตรวจสอบทะเบียนและ NAT',
  unknown: 'ข้อมูลไม่เพียงพอที่จะระบุว่าสื่อผ่าน RTPengine หรือไม่',
}
export function routeLabel(k: Route) {
  return routes[k][0]
}
export function MediaRouteHelp() {
  return (
    <Popover>
      <PopoverTrigger
        type="button"
        aria-label="อธิบาย Media Route"
        title="อธิบาย Media Route"
        className="inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <span
          aria-hidden="true"
          className="inline-flex size-4 items-center justify-center rounded-full border border-current text-xs font-semibold leading-none"
        >
          ?
        </span>
      </PopoverTrigger>
      <PopoverContent
        aria-label="ความหมายของ Media Route"
        collisionPadding={12}
        sideOffset={6}
        className="w-[390px] max-w-[calc(100vw-24px)] max-h-[var(--radix-popover-content-available-height)] overflow-y-auto gap-2 rounded-xl shadow-lg"
      >
        <h3 className="font-semibold">Media Route · เส้นทางเสียงและวิดีโอ</h3>
        <dl lang="th" className="divide-y">
          {keys.map((k) => (
            <div
              key={k}
              className="grid grid-cols-[6.25rem_1fr] items-start gap-2 py-2 last:pb-0"
            >
              <dt
                className={
                  'w-fit rounded-md px-2 py-1 text-xs font-semibold ' +
                  routes[k][1]
                }
              >
                {routes[k][0]}
              </dt>
              <dd className="text-sm leading-6 text-popover-foreground">
                {meanings[k]}
              </dd>
            </div>
          ))}
        </dl>
        <p lang="th" className="text-sm text-muted-foreground">
          ใต้ชื่อเส้นทางจะแสดงโปรไฟล์ที่ตั้งไว้และเหตุผลที่เลือกเส้นทาง
          วางเมาส์ที่ช่องเพื่อดูโปรไฟล์เสียงและวิดีโอของสายนี้
        </p>
      </PopoverContent>
    </Popover>
  )
}
export function routeKey(m?: Profile): Route {
  if (m?.evidence && keys.includes(m.evidence.route)) return m.evidence.route
  if (m?.Actual === 'direct' || m?.Actual === 'relay') return m.Actual
  return m?.Requested === 'direct PBX' ? 'pbx' : 'unknown'
}
export function RouteCell({ media: m }: { media?: Profile }) {
  const key = routeKey(m)
  const [label, style] = routes[key]
  const e = m?.evidence
  const matchedAsterisk =
    key === 'matched' &&
    e?.asterisk === true &&
    !!(e.audio || e.video) &&
    [e.audio, e.video].every(
      (track) => !track || (track.route === 'matched' && track.same === true),
    )
  const reason = routeReason(m?.Reason)
  return (
    <div
      className="min-w-28 leading-5"
      title={
        m
          ? 'Requested ' +
            (m.Requested || '—') +
            ' · Policy ' +
            (m.Configured || '—') +
            ' · Audio ' +
            (m.Audio || '—') +
            ' · Video ' +
            (m.Video || '—') +
            (reason ? ' · ' + reason[1] : '')
          : 'No route report'
      }
    >
      <span
        className={'inline-flex rounded-md px-2 text-xs font-semibold ' + style}
      >
        {matchedAsterisk ? 'RTP ↔ Asterisk SDP' : label}
      </span>
      <div className="text-[11px] text-muted-foreground">
        {m?.Configured && m.Configured + ' · '}
        {m?.evidence?.code && 'SIP ' + m.evidence.code + ' · '}
        {m?.evidence?.confidence
          ? [m.evidence.confidence, reason?.[0]].filter(Boolean).join(' · ')
          : key === 'pbx'
            ? 'Configured'
            : (reason?.[0] ?? (key === 'unknown' ? 'No report' : ''))}
      </div>
    </div>
  )
}
export function RouteFilter({
  value,
  onChange,
}: {
  value: string
  onChange: (v: string) => void
}) {
  return (
    <div className="inline-flex items-center gap-1">
      <select
        aria-label="Media route"
        className="h-7 rounded-md border bg-background px-2 text-xs"
        value={value}
        onChange={(e) => onChange(e.target.value)}
      >
        <option value="">All media routes</option>
        {keys.map((k) => (
          <option key={k} value={k}>
            {routes[k][0]}
          </option>
        ))}
      </select>
      <MediaRouteHelp />
    </div>
  )
}
export function LiveRoutes() {
  const [alerts, setAlerts] = useState<Array<{ id: string; label: string }>>([])
  const [at, setAt] = useState('')
  const [counts, set] = useState<Record<Route, number>>()
  const [failed, fail] = useState(false)
  useEffect(() => {
    let done = false
    let timer: ReturnType<typeof setTimeout>
    async function load() {
      try {
        if (document.hidden) return
        const sessions = await fetchActiveSessions()
        const totals = Object.fromEntries(keys.map((k) => [k, 0])) as Record<
          Route,
          number
        >
        for (const s of sessions) totals[routeKey(s.media)]++
        if (!done) {
          set(totals)
          setAt(new Date().toLocaleTimeString())
          setAlerts(
            sessions
              .filter((s) => issues(s.pulse))
              .map((s) => ({ id: s.id, label: issues(s.pulse) })),
          )
          fail(false)
        }
      } catch {
        if (!done) fail(true)
      } finally {
        if (!done) timer = setTimeout(load, 15000)
      }
    }
    void load()
    return () => {
      done = true
      clearTimeout(timer)
    }
  }, [])
  return (
    <section className="mb-4 rounded-lg border bg-card p-3">
      <div className="mb-2 flex items-center justify-between text-xs font-semibold">
        <div className="inline-flex items-center gap-1">
          Media routes · live on this gateway
          <MediaRouteHelp />
        </div>
        <span className="font-normal text-muted-foreground">
          {failed
            ? 'Update unavailable · last sample ' + at
            : 'Every 15s · ' + at}
        </span>
      </div>
      <div className="grid grid-cols-2 gap-2 lg:grid-cols-4">
        {keys
          .filter(
            (k) =>
              ['direct', 'pbx', 'relay', 'unknown'].includes(k) || counts?.[k],
          )
          .map((k) => (
            <div
              key={k}
              className={
                'flex items-center justify-between rounded-md px-3 py-2 text-xs font-medium ' +
                routes[k][1]
              }
            >
              {routes[k][0]}
              <strong className="text-lg tabular-nums">
                {counts?.[k] ?? '—'}
              </strong>
            </div>
          ))}
      </div>
      {counts && (
        <div className="mt-3 flex max-h-36 flex-wrap items-center gap-3 overflow-auto text-xs">
          <b>{alerts.length} calls with sampled signals</b>
          {alerts.map((a) => (
            <Link
              key={a.id}
              className="text-amber-700 underline dark:text-amber-300"
              to="/sessions/$sessionId"
              params={{ sessionId: a.id }}
              search={{ tab: 'stats' }}
            >
              {a.id} · {a.label}
            </Link>
          ))}
          <Link to="/active-sessions" className="ml-auto underline">
            Monitor live calls
          </Link>
        </div>
      )}
    </section>
  )
}
