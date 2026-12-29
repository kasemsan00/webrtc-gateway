import { describe, expect, it } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { RouteCell, routeKey } from './MediaRoute'
import { routeReason } from './media-route-reason'

const media = {
  Configured: 'AVP',
  Requested: 'auto',
  Actual: 'relay',
  Audio: 'RTP/AVP',
  Video: 'RTP/AVPF',
  Reason: 'profile_mismatch',
}
describe('K2 route reports', () => {
  it('requires a symmetric match for each reported Asterisk track', () => {
    const matched = {
      route: 'matched',
      confidence: 'Observed',
      same: true,
    } as const
    const renderCell = (videoSame: boolean, asterisk = true) =>
      renderToStaticMarkup(
        <RouteCell
          media={{
            ...media,
            Actual: '',
            Reason: '',
            evidence: {
              route: 'matched',
              asterisk,
              audio: matched,
              video: { ...matched, same: videoSame },
            },
          }}
        />,
      )
    expect(renderCell(true)).toContain('RTP ↔ Asterisk SDP')
    expect(renderCell(true)).not.toContain('Direct RTP')
    expect(renderCell(false)).toContain('RTP matches SDP')
    expect(renderCell(true, false)).not.toContain('RTP ↔ Asterisk SDP')
  })
  it('distinguishes the configured profile from the actual result', () => {
    const html = renderToStaticMarkup(<RouteCell media={media} />)
    for (const value of [
      'RTPengine',
      'Profile mismatch',
      'Policy AVP',
      'Audio RTP/AVP',
      'Video RTP/AVPF',
    ]) {
      expect(html).toContain(value)
    }
  })
  it('shows a corrected PBX IP only as a reason on the reported route', () => {
    const html = renderToStaticMarkup(
      <RouteCell
        media={{ ...media, Actual: 'direct', Reason: 'loopback_rewritten' }}
      />,
    )
    expect(html).toContain('PBX IP corrected')
    expect(html).toContain('Direct RTP')
  })
  it('does not infer a media path from a policy, profile or unknown reason', () => {
    expect(routeKey({ ...media, Actual: '' })).toBe('unknown')
    expect(routeKey({ ...media, Requested: 'direct PBX', Actual: '' })).toBe(
      'pbx',
    )
    expect(routeReason('constructor')).toBeUndefined()
    expect(routeReason('sdp')?.[0]).toBe('SDP incompatible')
  })
})
it('prioritizes evidence over legacy hints', () => {
  expect(routeKey({ ...media, evidence: { route: 'conflict' } })).toBe(
    'conflict',
  )
  expect(
    renderToStaticMarkup(
      <RouteCell
        media={{ ...media, evidence: { route: 'failed', code: '488' } }}
      />,
    ),
  ).toContain('SIP 488')
})
