export interface ClientInfo {
  clientPlatform?: string
  clientOS?: string
  clientVersion?: string
  clientInferred?: boolean
}

const platforms = new Map([
  ['ios', 'iOS'],
  ['android', 'Android'],
  ['electron', 'Electron'],
  ['web', 'Web'],
  ['rust', 'Rust'],
])
const systems = new Map([
  ['windows', 'Windows'],
  ['linux', 'Linux'],
  ['macos', 'macOS'],
  ['android', 'Android'],
  ['ios', 'iOS'],
])

export function ClientBadge({
  client,
  detail = false,
}: {
  client: ClientInfo
  detail?: boolean
}) {
  const name = platforms.get(client.clientPlatform ?? '')
  const os = systems.get(client.clientOS ?? '')
  const description = [
    os !== name && os,
    client.clientVersion && 'v' + client.clientVersion,
    client.clientInferred && 'Inferred from connection',
  ]
    .filter(Boolean)
    .join(' · ')
  return (
    <span
      className="inline-flex flex-wrap items-center gap-1.5"
      title={description || undefined}
    >
      <span
        className={
          'inline-flex items-center rounded-md border px-1.5 py-0.5 text-xs font-medium ' +
          (name
            ? 'border-cyan-500/30 bg-cyan-500/10 text-cyan-800 dark:text-cyan-300'
            : 'text-muted-foreground')
        }
      >
        {name && client.clientInferred ? '≈ ' : ''}
        {name ?? 'Unknown'}
      </span>
      {detail && description && (
        <span className="text-xs text-muted-foreground">{description}</span>
      )}
    </span>
  )
}
