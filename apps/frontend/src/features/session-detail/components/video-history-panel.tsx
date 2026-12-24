import {
  CartesianGrid,
  Line,
  LineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
} from 'recharts'
import { videoHistory } from '../video-history'
import type { SessionStats } from '../types'
import { VideoPaths, videoPaths } from '@/components/VideoPaths'

const metrics = [
  ['fps', 'Frame rate (FPS)'],
  ['bitrate', 'RTP bitrate (kbps)'],
  ['loss', 'Estimated packet loss (%)'],
  ['gaps', 'Frame gaps >250 ms (count)'],
] as const
function clock(value: number) {
  return new Date(value).toLocaleTimeString()
}
export function VideoHistoryPanel({
  samples,
}: {
  samples: Array<SessionStats>
}) {
  const points = videoHistory(samples)
  const paths = samples
    .map((s) => ({
      time: Date.parse(s.timestamp),
      quality: s.data?.videoQuality,
    }))
    .filter((s) => Number.isFinite(s.time) && videoPaths(s.quality).length > 0)
    .sort((a, b) => b.time - a.time)
  if (!points.length && !paths.length) return null
  return (
    <section
      className="my-4 space-y-3 rounded-lg border p-4"
      aria-label="Video history"
    >
      <div className="flex flex-wrap items-center gap-4 text-sm">
        <h3 className="font-semibold">Video history</h3>
        <span className="text-sky-600 dark:text-sky-400">● SIP → WebRTC</span>
        <span className="text-amber-700 dark:text-amber-400">
          ● WebRTC → SIP
        </span>
      </div>
      {paths.length > 0 && (
        <details>
          <summary className="cursor-pointer text-sm">
            Gateway read and write counters ({paths.length} samples)
          </summary>
          <VideoPaths samples={paths} />
        </details>
      )}
      {points.length > 0 && (
        <div className="grid gap-4 md:grid-cols-2">
          {metrics.map(([key, title]) => (
            <div key={key} className="min-w-0">
              <h4 className="mb-2 text-xs font-medium">{title}</h4>
              <ResponsiveContainer width="100%" height={156}>
                <LineChart data={points}>
                  <CartesianGrid vertical={false} strokeOpacity={0.2} />
                  <XAxis
                    dataKey="time"
                    type="number"
                    domain={['dataMin', 'dataMax']}
                    tickFormatter={clock}
                    minTickGap={24}
                    fontSize={11}
                  />
                  <YAxis
                    width={44}
                    fontSize={11}
                    allowDecimals={key !== 'gaps'}
                  />
                  <Tooltip
                    labelFormatter={(t) => clock(Number(t))}
                    contentStyle={{
                      backgroundColor: 'var(--background)',
                      borderRadius: 8,
                      fontSize: 12,
                    }}
                  />
                  <Line
                    dataKey={'rx.' + key}
                    name="SIP → WebRTC"
                    stroke="#0284c7"
                    strokeWidth={2}
                    dot={{ r: 2 }}
                    isAnimationActive={false}
                  />
                  <Line
                    dataKey={'tx.' + key}
                    name="WebRTC → SIP"
                    stroke="#d97706"
                    strokeWidth={2}
                    dot={{ r: 2 }}
                    isAnimationActive={false}
                  />
                </LineChart>
              </ResponsiveContainer>
            </div>
          ))}
        </div>
      )}
      <p className="text-muted-foreground text-xs">
        Primary video on this page. Each point covers the preceding sample
        interval. RTP marker gaps are counted when frames resume and can include
        pauses. They do not confirm a decoder freeze.
      </p>
    </section>
  )
}
