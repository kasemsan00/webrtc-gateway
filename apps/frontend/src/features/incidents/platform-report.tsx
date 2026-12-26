import { Link } from '@tanstack/react-router'
import type { DashboardSummaryResponse } from '@/features/dashboard/types'
import type { SessionsSearch } from '@/lib/search-params'

export function PlatformReport({
  summary,
  range,
}: {
  summary: DashboardSummaryResponse
  range: SessionsSearch
}) {
  const groups = new Map<string, Record<string, number>>()
  for (const row of summary.clients ?? []) {
    const group = groups.get(row.platform) ?? { total: 0, issues: 0 }
    group.total += row.count
    group.issues += row.issues
    group[row.outcome] = (group[row.outcome] ?? 0) + row.count
    groups.set(row.platform, group)
  }
  return (
    <section className="rounded-lg border bg-card p-4 text-sm">
      <div className="flex flex-wrap justify-between gap-2">
        <b>Client results · selected period</b>
        <div className="flex flex-wrap gap-3 text-xs">
          Recent calls
          {[15, 30, 60, 360, 1440].map((m) => (
            <Link
              className="underline"
              key={m}
              to="/sessions"
              search={{ after: new Date(Date.now() - m * 60000).toISOString() }}
            >
              {m < 60 ? m + 'm' : m / 60 + 'h'}
            </Link>
          ))}
        </div>
      </div>
      {groups.size ? (
        <div className="overflow-x-auto">
          <table className="my-2 w-full whitespace-nowrap text-right text-xs tabular-nums">
            <thead>
              <tr>
                {[
                  'Client',
                  'Total',
                  'Answered',
                  'Busy / declined',
                  'No answer',
                  'Cancelled',
                  'Setup failed',
                  'Unknown',
                  'Open / unverified',
                  'Media signals',
                ].map((label, i) => (
                  <th key={label} className={'p-2 ' + (!i ? 'text-left' : '')}>
                    {label}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {Array.from(groups, ([platform, g]) => (
                <tr className="border-t" key={platform}>
                  <th className="p-2 text-left">{platform}</th>
                  {[
                    'total',
                    'answered',
                    'busy',
                    'no_answer',
                    'cancelled',
                    'failed',
                    'unknown',
                    'unverified',
                    'issues',
                  ].map((k) => (
                    <td key={k} className="px-2 py-1.5">
                      {g[k] ? (
                        <Link
                          className="text-cyan-700 underline dark:text-cyan-300"
                          to="/sessions"
                          search={{
                            ...range,
                            platform,
                            ...(k === 'issues'
                              ? { issue: 'any' }
                              : k === 'total'
                                ? {}
                                : { outcome: k }),
                          }}
                        >
                          {g[k]}
                        </Link>
                      ) : (
                        '0'
                      )}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <p className="py-2">No platform results in this period.</p>
      )}
      <p className="text-xs text-muted-foreground">
        Includes inferred platforms. Media signals overlap call results and
        require sampling. Open records need live verification.
      </p>
    </section>
  )
}
