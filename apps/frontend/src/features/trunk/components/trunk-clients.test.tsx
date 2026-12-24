import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it } from 'vitest'
import { groupClientsByTrunk } from '../live-board'
import { normalizeWSClients } from '../live-normalize'
import { TrunkClients } from './trunk-clients'

it('groups live clients by resolved trunk and keeps inferred platforms distinct', () => {
  const base = { trunkResolved: true, resolvedTrunkId: 2 }
  const clients = normalizeWSClients([
    { ...base, clientPlatform: 'rust', clientInferred: true },
    { ...base, devicePlatform: 'android' },
    { ...base, devicePlatform: 'android' },
    { ...base, clientPlatform: 'web', resolvedTrunkId: 9 },
    { ...base, clientPlatform: 'electron', trunkResolved: false },
  ])
  const html = renderToStaticMarkup(
    <TrunkClients
      clients={groupClientsByTrunk(clients).get(2) ?? []}
      lastPlatform="ios"
    />,
  )
  expect(html).toContain('≈ Rust')
  expect(html).toContain('Android')
  expect(html).toContain('×2')
  expect(html).not.toMatch(/iOS|Web|Electron|Last/)
})

it('labels historical data and distinguishes a failed lookup', () => {
  const last = renderToStaticMarkup(
    <TrunkClients clients={[]} lastPlatform="ios" />,
  )
  expect(last).toContain('Last')
  expect(last).toContain('iOS')
  expect(
    renderToStaticMarkup(<TrunkClients clients={null} lastPlatform="ios" />),
  ).toContain('Unavailable')
  expect(renderToStaticMarkup(<TrunkClients clients={[]} />)).toContain('—')
})
