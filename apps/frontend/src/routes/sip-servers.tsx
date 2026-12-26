import { createFileRoute } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import { MediaRouteHelp } from '@/components/MediaRoute'
import Header from '@/components/Header'
import { routeHead } from '@/lib/navigation'
import { MediaInventory } from '@/components/MediaInventory'
import { fetchJson, resolveGatewayApiBaseUrl } from '@/lib/http-client'

export const Route = createFileRoute('/sip-servers')({
  head: routeHead('SIP Servers'),
  component: Servers,
})
const routes: Record<string, string> = {
  standard: 'Standard SIP',
  pbx: 'Direct Asterisk',
  'k2-inherit': 'K2 · Inherit',
  'k2-relay': 'K2 · Always relay',
  'k2-auto': 'K2 · Auto direct',
}
type Endpoint = {
  Routing: string
  Domain: string
  Port: number
  Transport: string
  Profile: string
  Affected: number
}
type Server = Endpoint & {
  Version: number
  Enabled: number
  Registered: number
  Active: number
  Counts: Record<string, number>
}
type State = {
  servers: Array<Server>
  history?: Array<
    Endpoint & {
      Revision: number
      PreviousRoute: string
      Previous: string
      Actor: string
      Changed: string
    }
  >
  nodes?: Array<{ Node: string; Revision: number; Seen: string }>
  forced: boolean
  revision: number
}
const key = (s: Endpoint) =>
  s.Domain + ':' + s.Port + ' / ' + s.Transport.toUpperCase()
const action =
  'rounded-md border px-3 py-1.5 font-medium hover:bg-muted disabled:opacity-40 cursor-pointer'
function Servers() {
  const [data, set] = useState<State>()
  const [query, search] = useState('')
  const [review, show] = useState<{
    s: Server
    profile: string
    routing: string
    rollback: number
  }>()
  const [error, report] = useState('')
  const [message, notice] = useState('')
  const [busy, lock] = useState(false)
  const seq = useRef(0)
  const dialog = useRef<HTMLDialogElement>(null)
  async function load() {
    const n = ++seq.current
    try {
      const d = await fetchJson<State>(
        resolveGatewayApiBaseUrl() + '/sip-servers',
      )
      if (n === seq.current) {
        set(d)
        report('')
      }
    } catch (e) {
      if (n === seq.current) report(String(e))
    }
  }
  useEffect(() => {
    void load()
    const timer = setInterval(load, 15000)
    return () => clearInterval(timer)
  }, [])
  async function change(
    s: Server,
    profile: string,
    rollback = 0,
    apply = false,
    routing = s.Routing,
  ) {
    lock(true)
    notice('')
    report('')
    try {
      const options = {
        method: apply ? 'PUT' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          ...s,
          Routing: routing,
          Profile: profile,
          Rollback: rollback,
        }),
      }
      const url = resolveGatewayApiBaseUrl() + '/sip-servers'
      if (apply) {
        const r = await fetchJson<{ revision: number; synced: boolean }>(
          url,
          options,
        )
        notice(
          'Saved revision ' +
            r.revision +
            (r.synced ? ' · Applied locally' : ' · Waiting for sync'),
        )
        dialog.current?.close()
        show(undefined)
        await load()
      } else {
        const result = await fetchJson<Server>(url, options)
        show({ s: result, profile, routing, rollback })
        dialog.current?.showModal()
      }
    } catch (e) {
      dialog.current?.close()
      show(undefined)
      report(String(e))
    } finally {
      lock(false)
    }
  }
  const servers = data?.servers ?? []
  const revision = Math.max(
    data?.revision ?? 0,
    data?.history?.[0]?.Revision ?? 0,
  )
  return (
    <div className="flex h-screen flex-col bg-background text-foreground">
      <Header>
        <button className={action} onClick={() => load()}>
          Refresh
        </button>
      </Header>
      <main className="flex-1 overflow-auto p-5 text-sm space-y-5">
        {error && (
          <p role="alert" className="text-destructive">
            {error}
          </p>
        )}
        {message && (
          <p role="status" className="text-emerald-600">
            {message}
          </p>
        )}
        {data?.forced && (
          <p className="rounded border border-amber-500 p-3">
            SIP_FORCE_AVP is active. Saved policies take effect when the
            override is removed.
          </p>
        )}
        <section className="grid grid-cols-2 gap-3 lg:grid-cols-4">
          {[
            ['SIP servers', servers.length],
            ['Enabled trunks', servers.reduce((n, s) => n + s.Enabled, 0)],
            ['Active calls · local', servers.reduce((n, s) => n + s.Active, 0)],
            [
              'Synced nodes',
              (data?.nodes ?? []).filter(
                (n) =>
                  n.Revision === revision &&
                  Date.now() - Date.parse(n.Seen) < 30000,
              ).length +
                ' / ' +
                (data?.nodes?.length ?? 0),
            ],
          ].map(([label, value]) => (
            <div key={label} className="rounded-lg border p-4 bg-card">
              <div className="text-muted-foreground">{label}</div>
              <strong className="text-2xl tabular-nums">{value}</strong>
            </div>
          ))}
        </section>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-base font-semibold">RTP profiles</h2>
          <input
            className="w-72 rounded-md border bg-background px-3 py-2"
            type="search"
            placeholder="Search host, port or transport"
            aria-label="Search SIP servers"
            value={query}
            onChange={(e) => search(e.target.value)}
          />
        </div>
        <div className="overflow-auto rounded-lg border">
          <table className="w-full text-left whitespace-nowrap [&_td]:p-3 [&_th]:p-3">
            <thead className="bg-muted text-muted-foreground">
              <tr>
                {[
                  'Server',
                  'Registered / enabled',
                  'Active · local',
                  'Effective for new offers',
                  'RTP policy',
                  'Server / media routing',
                ].map((h) => (
                  <th key={h}>
                    {h}
                    {h === 'Server / media routing' && <MediaRouteHelp />}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {servers
                .filter((s) =>
                  key(s).toLowerCase().includes(query.toLowerCase()),
                )
                .map((s) => (
                  <tr key={key(s)} className="border-t">
                    <td className="font-mono">{key(s)}</td>
                    <td>
                      {s.Registered} / {s.Enabled}
                    </td>
                    <td>{s.Active}</td>
                    <td>
                      {Object.keys(s.Counts).length > 1 && (
                        <strong className="mr-2 text-amber-600">Mixed</strong>
                      )}
                      {Object.entries(s.Counts).map(([p, n]) => (
                        <span key={p} className="mr-2">
                          {p} × {n}
                        </span>
                      ))}
                    </td>
                    <td>
                      <div className="inline-flex rounded-md border p-1">
                        {['inherit', 'avp', 'avpf'].map((p) => (
                          <button
                            key={p}
                            aria-pressed={s.Profile === p}
                            disabled={busy || s.Profile === p}
                            className="rounded px-3 py-1 aria-pressed:bg-primary aria-pressed:text-primary-foreground enabled:hover:bg-muted"
                            onClick={() => change(s, p)}
                          >
                            {p === 'inherit' ? 'Inherit' : p.toUpperCase()}
                          </button>
                        ))}
                      </div>
                    </td>
                    <td className="p-2">
                      <select
                        className="rounded-md border bg-background p-2"
                        aria-label={'Media routing for ' + key(s)}
                        value={s.Routing}
                        disabled={busy}
                        onChange={(e) =>
                          change(s, s.Profile, 0, false, e.target.value)
                        }
                      >
                        {Object.entries(routes).map(([v, label]) => (
                          <option
                            key={v}
                            disabled={
                              v.startsWith('k2-') && s.Transport !== 'tcp'
                            }
                            value={v}
                          >
                            {label}
                          </option>
                        ))}
                      </select>
                    </td>
                  </tr>
                ))}
            </tbody>
          </table>
        </div>
        <p className="text-muted-foreground">
          Inherit keeps existing trunk and environment settings. AVPF enables
          RTCP feedback for compatible peers. Registration reflects the last
          database update. Incoming answers follow the remote offer.
        </p>
        <MediaInventory />
        <h2 className="font-semibold">Gateway sync · revision {revision}</h2>
        {(data?.nodes ?? []).map((n) => (
          <p key={n.Node} className="font-mono text-xs">
            {n.Node} · r{n.Revision} · {new Date(n.Seen).toLocaleTimeString()}{' '}
            {n.Revision !== revision || Date.now() - Date.parse(n.Seen) > 30000
              ? '· Pending'
              : ''}
          </p>
        ))}
        <h2 className="font-semibold">Change history</h2>
        {!data?.history?.length && (
          <p className="text-muted-foreground">
            {data ? 'No changes recorded.' : 'Loading…'}
          </p>
        )}
        {(data?.history ?? []).map((h) => {
          const s = servers.find(
            (v) => v.Version === h.Revision && key(v) === key(h),
          )
          return (
            <div
              key={h.Revision}
              className="flex flex-wrap items-center gap-4 border-t pt-3"
            >
              <span className="text-muted-foreground">
                #{h.Revision} · {new Date(h.Changed).toLocaleString()} ·{' '}
                {h.Actor}
              </span>
              <strong>{key(h)}</strong>
              <span>
                {h.Previous.toUpperCase()} → {h.Profile.toUpperCase()} ·{' '}
                {routes[h.PreviousRoute]} → {routes[h.Routing]} · {h.Affected}{' '}
                affected
              </span>
              {s && (
                <button
                  className={action + ' ml-auto'}
                  disabled={busy}
                  onClick={() =>
                    change(s, h.Previous, h.Revision, false, h.PreviousRoute)
                  }
                >
                  Roll back
                </button>
              )}
            </div>
          )
        })}
        <dialog
          ref={dialog}
          className="m-auto w-[440px] max-w-full rounded-xl border bg-background p-6 text-foreground backdrop:bg-black/50"
        >
          {review && (
            <div className="space-y-4">
              <h2 className="text-lg font-semibold">
                {review.rollback ? 'Roll back' : 'Review change'} ·{' '}
                {key(review.s)}
              </h2>
              <p className="font-mono">
                {review.s.Profile.toUpperCase()} →{' '}
                {review.profile.toUpperCase()}
                <br />
                {routes[review.s.Routing]} → {routes[review.routing]}
              </p>
              <p>
                {review.s.Affected} of {review.s.Enabled} enabled trunks will
                change. This rule also applies to future trunks on this
                endpoint.
              </p>
              <p>
                {review.s.Active} active calls on this node keep their current
                profile. Incoming policy updates on the next successful
                REGISTER. Only K2 servers receive routing headers. Auto direct
                falls back to relay when the initial offer is incompatible.
              </p>
              {review.profile === 'avpf' && (
                <p className="text-amber-600">
                  Confirm that this SIP server accepts RTP/AVPF before applying.
                </p>
              )}
              <div className="flex justify-end gap-2">
                <button
                  disabled={busy}
                  className={action}
                  onClick={() => dialog.current?.close()}
                >
                  Cancel
                </button>
                <button
                  disabled={busy}
                  className="rounded-md bg-primary text-primary-foreground px-4"
                  onClick={() =>
                    change(
                      review.s,
                      review.profile,
                      review.rollback,
                      true,
                      review.routing,
                    )
                  }
                >
                  Apply to new calls
                </button>
              </div>
            </div>
          )}
        </dialog>
      </main>
    </div>
  )
}
