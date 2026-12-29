import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import {
  HttpError,
  fetchJson,
  resolveGatewayApiBaseUrl,
} from '@/lib/http-client'

const fields = [
  ['minKbps', 'Minimum video · kbps', 96, 2000],
  ['maxKbps', 'Maximum video · kbps', 96, 10000],
  ['audioKbps', 'Audio reserve · kbps', 32, 256],
  ['lossPercent', 'Loss threshold · %', 2, 20],
  ['severePercent', 'Severe loss · %', 3, 60],
  ['cleanReports', 'Clean reports', 2, 10],
  ['growthPercent', 'Recovery step · %', 5, 50],
  ['timeoutSeconds', 'Feedback timeout · s', 4, 30],
  ['repairPercent', 'RTX budget · %', 1, 30],
  ['repairKbps', 'RTX limit · kbps', 32, 1500],
  ['retryMs', 'Retry interval · ms', 30, 300],
  ['ageMs', 'Packet age · ms', 30, 1500],
  ['retries', 'Max retries', 1, 4],
  ['burst', 'RTX burst · bytes', 1500, 12000],
  ['pathEvery', 'Sample every N ticks', 0, 60],
  ['pathRetentionDays', 'Detail retention · days', 0, 730],
  ['liveSeconds', 'Minimum update interval · s', 0, 10],
  ['liveLimit', 'Maximum live viewers', 1, 500],
  ['graphSeconds', 'Graph interval · s', 0, 10],
  ['graphFineDays', 'Full resolution · days', 1, 730],
  ['graphRollupSeconds', 'Older points · s', 1, 60],
  ['graphDays', 'Total graph retention · days', 1, 730],
  ['diagnosticsDays', 'Full diagnostics · days', 1, 730],
] as const
const switches = [
  ['abr', 'Adapt agent bitrate'],
  ['agentMotion', 'Agent prioritizes frame rate'],
  ['pacing', 'Pace video packets'],
  ['adaptiveRtx', 'Reserve RTX for keyframes'],
  ['recoverIdr', 'Request recovery keyframes'],
  ['fastRecovery', 'Accelerate recovery'],
] as const
type Policy = Record<
  (typeof fields)[number][0] | 'revision' | 'agentHeight' | 'agentFps',
  number
> &
  Record<(typeof switches)[number][0], boolean>
type Config = {
  policy: Policy
  defaults: Policy
  available: boolean
  statsIntervalMs?: number
}
type Row = {
  id: string
  agent: string
  phase: string
  targetKbps: number
  videoKbps: number
  paceKbps: number
  lossPercent: number
  repairs: number
  limited: number
  paced: number
  audioJitterMs?: number | null
  audioLossPct?: number | null
  deliveredKbps?: number | null
  transportLossPct?: number | null
  droppedFrames?: number
  idrRequests: number
}
const url = () => resolveGatewayApiBaseUrl() + '/config/bandwidth'
export function validPolicy(p: Policy | null | undefined) {
  return (
    !!p &&
    Number.isInteger(p.revision) &&
    [360, 540, 720, 1080].includes(p.agentHeight) &&
    [15, 20, 24, 30].includes(p.agentFps) &&
    switches.every(([k]) => typeof p[k] === 'boolean') &&
    fields.every(
      ([k, , lo, hi]) => Number.isInteger(p[k]) && p[k] >= lo && p[k] <= hi,
    ) &&
    p.graphFineDays <= p.graphDays &&
    p.graphSeconds <= p.graphRollupSeconds &&
    p.minKbps <= p.maxKbps &&
    p.lossPercent < p.severePercent &&
    p.retryMs <= p.ageMs
  )
}
function LiveBandwidth() {
  const [rows, setRows] = useState<Array<Row>>([])
  const [offline, setOffline] = useState(false)
  useEffect(() => {
    const ac = new AbortController()
    let timer: ReturnType<typeof setTimeout>
    async function tick() {
      try {
        const data = await fetchJson<Array<Row>>(url() + '/live', {
          signal: ac.signal,
        })
        if (
          !Array.isArray(data) ||
          !data.every(
            (r: Row) =>
              typeof r.id === 'string' &&
              typeof r.agent === 'string' &&
              typeof r.phase === 'string' &&
              [
                r.audioJitterMs,
                r.audioLossPct,
                r.deliveredKbps,
                r.transportLossPct,
                r.droppedFrames,
              ].every((v) => v == null || (Number.isFinite(v) && v >= 0)) &&
              [
                r.targetKbps,
                r.videoKbps,
                r.paceKbps,
                r.lossPercent,
                r.repairs,
                r.limited,
                r.paced,
                r.idrRequests,
              ].every(Number.isFinite),
          )
        )
          throw Error()
        setRows(data)
        setOffline(false)
      } catch {
        setOffline(true)
      }
      if (!ac.signal.aborted) timer = setTimeout(() => void tick(), 2000)
    }
    void tick()
    return () => {
      ac.abort()
      clearTimeout(timer)
    }
  }, [])
  return (
    <section className="min-w-0 rounded-lg border p-3">
      <h3 className="font-semibold">Live calls · 2 s refresh</h3>
      <p className="text-xs text-muted-foreground">
        Audio uses receiver reports. TWCC shows recent delivered throughput
        across tracks. A dash means no fresh measurement. Queue drops count
        evicted video groups.
      </p>
      {offline ? (
        <p role="alert">Live data unavailable</p>
      ) : !rows.length ? (
        <p className="text-muted-foreground">
          Waiting for paired client and agent video reports.
        </p>
      ) : (
        <div className="overflow-auto max-h-40">
          <table className="text-xs tabular-nums text-left whitespace-nowrap w-full">
            <thead>
              <tr>
                {[
                  'Client → Agent',
                  'Phase',
                  'Video',
                  'REMB',
                  'Pacer',
                  'Video loss¹',
                  'Audio jitter',
                  'Audio loss',
                  'TWCC received',
                  'TWCC loss',
                  'Queue drops',
                  'RTX sent / limited',
                  'Paced',
                  'IDR',
                ].map((t) => (
                  <th className="pr-3 py-2" key={t}>
                    {t}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.id} className="border-t">
                  <td className="pr-3 py-2">
                    {r.id} → {r.agent}
                  </td>
                  <td className="pr-3">{r.phase}</td>
                  <td>{r.videoKbps}</td>
                  <td>{r.targetKbps || '—'}</td>
                  <td>{r.paceKbps || '—'}</td>
                  <td>{r.lossPercent}%</td>
                  <td>
                    {r.audioJitterMs == null
                      ? '—'
                      : r.audioJitterMs.toFixed(1) + ' ms'}
                  </td>
                  <td>
                    {r.audioLossPct == null
                      ? '—'
                      : r.audioLossPct.toFixed(2) + '%'}
                  </td>
                  <td>
                    {r.deliveredKbps == null ? '—' : r.deliveredKbps + ' kbps'}
                  </td>
                  <td>
                    {r.transportLossPct == null
                      ? '—'
                      : r.transportLossPct + '%'}
                  </td>
                  <td>{r.droppedFrames ?? '—'}</td>
                  <td>
                    {r.repairs} / {r.limited}
                  </td>
                  <td>{r.paced}</td>
                  <td>{r.idrRequests}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <p className="text-xs text-muted-foreground mt-2">
        Rates in kbps. ¹ Higher of reported loss and unique NACK byte share.
        Packet and IDR counts accumulate per call.
      </p>
    </section>
  )
}
export function BandwidthSettings() {
  const [open, setOpen] = useState(false)
  const [data, setData] = useState<Config>()
  const [draft, setDraft] = useState<Policy>()
  const [busy, setBusy] = useState(false)
  const [status, setStatus] = useState('')
  async function sync(next?: Policy) {
    setBusy(true)
    setStatus('')
    try {
      const value = await fetchJson<Config>(
        url(),
        next
          ? {
              method: 'PUT',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify(next),
            }
          : {},
      )
      if (
        !validPolicy(value.policy) ||
        !validPolicy(value.defaults) ||
        typeof value.available !== 'boolean'
      )
        throw Error()
      setData(value)
      setDraft(value.policy)
      setStatus(next ? 'Saved and applied' : '')
    } catch (e) {
      setStatus(
        e instanceof HttpError && e.status === 409
          ? 'Another admin changed this policy. Reload before saving.'
          : 'Policy unavailable. Check admin access and database migration.',
      )
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        setOpen(v)
        if (v) void sync()
      }}
    >
      <DialogTrigger asChild>
        <Button variant="outline" size="sm" disabled={busy}>
          Video bandwidth
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-4xl max-h-[92dvh] overflow-y-auto gap-4">
        <DialogTitle>Video bandwidth</DialogTitle>
        <DialogDescription>
          Gateway changes apply to active calls. Compatible agents read the
          camera profile on their next connection.
        </DialogDescription>
        {open && <LiveBandwidth />}
        {data && draft && (
          <fieldset disabled={busy} className="min-w-0 grid gap-4">
            {!data.available && (
              <p role="alert">
                ABR disabled by gateway environment. Enable TWCC and bridged ABR
                to activate it.
              </p>
            )}
            <div className="grid grid-cols-2 gap-3">
              {(['agentHeight', 'agentFps'] as const).map((k) => (
                <label key={k} className="grid gap-1 text-xs">
                  {k === 'agentHeight'
                    ? 'Agent resolution ceiling'
                    : 'Agent frame rate ceiling'}
                  <select
                    className="rounded-md border bg-background p-2"
                    value={draft[k]}
                    onChange={(e) => {
                      setStatus('')
                      setDraft({ ...draft, [k]: Number(e.target.value) })
                    }}
                  >
                    {(k === 'agentHeight'
                      ? [360, 540, 720, 1080]
                      : [15, 20, 24, 30]
                    ).map((n) => (
                      <option key={n} value={n}>
                        {n}
                        {k === 'agentHeight' ? 'p' : ' fps'}
                      </option>
                    ))}
                  </select>
                </label>
              ))}
            </div>
            <div className="flex gap-3 flex-wrap">
              {switches.map(([k, label]) => (
                <label className="flex gap-2 items-center text-xs" key={k}>
                  <input
                    type="checkbox"
                    checked={draft[k]}
                    onChange={(e) => {
                      setStatus('')
                      setDraft({ ...draft, [k]: e.target.checked })
                    }}
                  />
                  {label}
                </label>
              ))}
            </div>
            <p className="text-xs text-muted-foreground">
              Pace video packets also smooths early live H.264 frames in paired
              calls. The Gateway schedules up to 16 ms for early delta frames
              and sends keyframes without this extra wait.
            </p>
            {[
              'Adaptive bitrate and audio',
              'Video retransmission',
              'RTP path monitoring',
              'Live session monitoring',
              'Graph history',
            ].map((name, i) => (
              <section key={name}>
                <h3 className="mb-2 font-semibold">{name}</h3>
                {i === 3 && (
                  <p className="mb-2 text-xs text-muted-foreground">
                    Set interval to 0 to disable live charts. Up to five streams
                    per user. Limits apply per gateway. Stored sampling stays
                    unchanged.
                  </p>
                )}
                {i === 4 && (
                  <div className="mb-2 space-y-1 text-xs text-muted-foreground">
                    <p>
                      Applies to stored RTP and ICE charts. Set the interval to
                      0 to stop recording. Live updates and the full diagnostics
                      timer are independent.
                    </p>
                    {validPolicy(draft) && draft.graphSeconds > 0 && (
                      <p className="text-foreground">
                        Every {draft.graphSeconds} s for {draft.graphFineDays}{' '}
                        days
                        {draft.graphFineDays < draft.graphDays
                          ? `, then every ${draft.graphRollupSeconds} s until day ${draft.graphDays}`
                          : ' without downsampling'}
                        .
                      </p>
                    )}
                    <p>
                      Set both day limits equal to skip downsampling. Shortening
                      retention permanently removes older points and full
                      diagnostics recorded since this upgrade. Increasing it
                      cannot restore lost detail.
                    </p>
                  </div>
                )}
                {i === 2 && (
                  <p className="mb-2 text-xs text-muted-foreground">
                    {draft.pathEvery === 0
                      ? 'Sampling off.'
                      : data.statsIntervalMs &&
                          Number.isFinite(data.statsIntervalMs) &&
                          Number.isFinite(draft.pathEvery)
                        ? 'One sample every ' +
                          (draft.pathEvery * data.statsIntervalMs) / 1000 +
                          ' s.'
                        : 'Uses the call stats timer.'}{' '}
                    Set ticks to 0 to stop RTP path sampling in diagnostics and
                    graphs. Retention 0 follows each parent record. A positive
                    value removes only RTP path details older than this many
                    days, including existing history.
                  </p>
                )}
                <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
                  {fields
                    .slice([0, 8, 14, 16, 18][i], [8, 14, 16, 18, 23][i])
                    .map(([k, label, min, max]) => (
                      <label key={k} className="text-xs grid gap-1">
                        {label}
                        <Input
                          type="number"
                          min={min}
                          max={max}
                          title={min + ' – ' + max}
                          value={Number.isNaN(draft[k]) ? '' : draft[k]}
                          onChange={(e) => {
                            setStatus('')
                            setDraft({
                              ...draft,
                              [k]: e.target.valueAsNumber,
                            })
                          }}
                        />
                      </label>
                    ))}
                </div>
              </section>
            ))}
            {!validPolicy(draft) && (
              <p role="alert" className="text-destructive">
                Check the allowed ranges, maximum bitrate, loss thresholds and
                retry interval. Graph retention must cover the full-resolution
                period and older points cannot be more frequent than new points.
              </p>
            )}
          </fieldset>
        )}
        <footer className="flex gap-2 items-center flex-wrap">
          <span role="status" className="mr-auto text-xs">
            {busy ? 'Working…' : status}{' '}
            {data && ' · Revision ' + data.policy.revision}
          </span>
          <Button
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => void sync()}
          >
            Reload
          </Button>
          {data && draft && (
            <>
              <Button
                size="sm"
                disabled={busy}
                variant="outline"
                onClick={() => {
                  setDraft({ ...data.defaults, revision: data.policy.revision })
                  setStatus('Review defaults before saving')
                }}
              >
                Restore defaults
              </Button>
              <Button
                size="sm"
                disabled={
                  busy ||
                  !validPolicy(draft) ||
                  JSON.stringify(draft) === JSON.stringify(data.policy)
                }
                onClick={() => void sync(draft)}
              >
                Save & apply
              </Button>
            </>
          )}
        </footer>
      </DialogContent>
    </Dialog>
  )
}
