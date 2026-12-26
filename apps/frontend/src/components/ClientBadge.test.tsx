import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it } from 'vitest'
import { ClientBadge } from './ClientBadge'

it('distinguishes native clients, browsers, inferred and missing data', () => {
  for (const name of ['iOS', 'Android', 'Electron', 'Web', 'Rust']) {
    expect(
      renderToStaticMarkup(
        <ClientBadge client={{ clientPlatform: name.toLowerCase() }} />,
      ),
    ).toContain(name)
  }
  expect(renderToStaticMarkup(<ClientBadge client={{}} />)).toContain('Unknown')
  const html = renderToStaticMarkup(
    <ClientBadge
      detail
      client={{
        clientPlatform: 'rust',
        clientOS: 'windows',
        clientInferred: true,
      }}
    />,
  )
  expect(html).toContain('≈ Rust')
  expect(html).toContain('Windows · Inferred from connection')
})
