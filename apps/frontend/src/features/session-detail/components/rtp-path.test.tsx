import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { RTPPathPanel } from './rtp-path-panel'
import { pathSeries, signals } from './rtp-path'
import type { PathData } from './rtp-path'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
function make(i: number) {
  const path: PathData = {
    rx: [1, 2, 3, 4].map((k) => [1000 * k * i, i * 90, i * 10, 0, 0, 0, 0]),
    tx: [i * 10, i * 20],
    j: [1, 2, 3, 4],
    rr: [null, [0, 6], [7, 8], [9, 10]],
    peer: ['audio:1', 'video:2'],
    dest: ['pbx:1', 'pbx:2'],
    udp: [null, i],
    q: [2, 5, 7, i],
    errors: [0, 0],
    step: 1000,
    route: 'direct PBX',
  }
  return { time: i * 1000, path, p: { bytes: [800 * i, 0, 1200 * i, 0] } }
}
it('matches both directions and media kinds to the correct sender and receiver', () => {
  const s = [make(1), make(2)]
  const down = pathSeries(s, true, true)
  expect(down[0].inRate).toBeNull()
  expect(down[1]).toMatchObject({
    inRate: 16,
    outRate: 9.6,
    inJitter: 2,
    outJitter: 10,
    inLoss: 10,
    outLoss: 9,
    drops: 1,
    udp: 1,
  })
  expect(signals(down[1])).toContain('UDP socket overflow')
  expect(pathSeries(s, false, true)[1]).toMatchObject({
    inRate: 8,
    outRate: 6.4,
    outLoss: 7,
    udp: null,
  })
  expect(pathSeries(s, true, false)[1]).toMatchObject({
    inRate: 32,
    outRate: 0.16,
    outLoss: 0,
    outJitter: 6,
    drops: null,
  })
  expect(pathSeries(s, false, false)[1]).toMatchObject({
    inRate: 24,
    outRate: 0.08,
    outLoss: null,
    outJitter: null,
  })
})
it('ignores malformed, stale, reset and old records instead of inventing zero loss', () => {
  const a = make(1),
    b = make(2)
  b.path.rx[1][6] = 1
  expect(pathSeries([a, b], true, true)[1].inLoss).toBeNull()
  expect(pathSeries([a, make(9)], true, true)[1].inRate).toBeNull()
  expect(
    pathSeries(
      [
        { ...a, path: {} },
        { ...b, path: undefined },
      ],
      true,
      true,
    ),
  ).toEqual([])
})
it('navigates samples and focuses the existing call timeline', () => {
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
      unobserve() {}
    },
  )
  const go = vi.fn()
  render(<RTPPathPanel samples={[make(1), make(2)]} onFocus={go} />)
  screen.getByText('video:2')
  const help = screen.getByRole('button', { name: 'คำอธิบาย Loss' })
  fireEvent.click(help)
  screen.getByText(/เปอร์เซ็นต์แพ็กเก็ต/)
  fireEvent.keyDown(document, { key: 'Escape' })
  expect(screen.queryByText(/เปอร์เซ็นต์แพ็กเก็ต/)).toBeNull()
  fireEvent.click(screen.getByText('Audio'))
  fireEvent.change(screen.getByLabelText('Media path direction'), {
    target: { value: 'up' },
  })
  screen.getByText('pbx:1')
  fireEvent.change(screen.getByLabelText('RTP sample'), {
    target: { value: '0' },
  })
  fireEvent.click(screen.getByText('Focus timeline'))
  expect(go).toHaveBeenCalledWith(1000)
})
