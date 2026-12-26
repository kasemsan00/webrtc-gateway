import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it } from 'vitest'
import { VideoPaths, videoPaths } from './VideoPaths'

const point = { packets: 50, frames: 10, gaps: 0, lastMarkerMs: 1000 }
const path = {
  read: point,
  written: { ...point, packets: 49, lastMarkerMs: 0 },
  writeErrors: 1,
}
it('separates RTP reads from writes and handles missing markers', () => {
  const html = renderToStaticMarkup(
    <VideoPaths
      samples={[{ time: 1234, quality: { uplink: path, downlink: path } }]}
    />,
  )
  expect(html).toContain('50 → 49')
  expect(html).toContain('234 → —')
  expect(html).toContain('SIP → WebRTC')
  expect(html).toContain('WebRTC → SIP')
})
it('skips legacy snapshots and invalid counters', () => {
  expect(videoPaths({ in: point })).toEqual([])
  expect(videoPaths({ downlink: { ...path, writeErrors: -1 } })).toEqual([])
  expect(videoPaths({ uplink: { ...path, read: null } })).toEqual([])
})
