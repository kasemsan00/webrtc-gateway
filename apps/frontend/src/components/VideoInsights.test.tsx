import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it } from 'vitest'
import { VideoInsights } from './VideoInsights'

it('keeps legacy samples separate and shows missing statistics without zero filling', () => {
  const samples = [
    { time: 1000, quality: {} },
    {
      time: 2000,
      quality: {
        insights: {
          Timeline: { ice: 250 },
          Feedback: {
            'pli/client': { Sent: 2, Responses: 1, LastMs: 24, TotalMs: 24 },
          },
          UpUs: [80, 128, 256, 512],
          DownUs: [0, 0, 0, 0],
          Client: {
            At: 1750,
            Video: {
              policy: 'adaptive',
              Freezes: 0,
              platform: 'android',
              TxKeys: 7,
            },
          },
        },
      },
    },
  ]
  const output = renderToStaticMarkup(<VideoInsights samples={samples} />)
  expect(output).toContain('0.128 / 0.256 / 0.512 ms')
  expect(output).toContain('Android · adaptive')
  expect(output).toContain('Keyframes · Encoded 7')
  expect(output).toContain('pli/client')
  expect(output).toContain('Decoder —')
  expect(
    renderToStaticMarkup(<VideoInsights samples={samples.slice(0, 1)} />),
  ).toBe('')
})
