import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { fetchJson, resolveGatewayApiBaseUrl } from '@/lib/http-client'

const presets = {
  fixed2: 'Fixed 2s (default)',
  fixed5: 'Fixed 5s',
  adaptive: 'Adaptive',
}
type Mode = keyof typeof presets
type Policy = { keyframeMode: Mode; revision: number }
const url = resolveGatewayApiBaseUrl() + '/config/keyframes'

export function KeyframeSettings() {
  const [saved, setSaved] = useState<Policy>()
  const [mode, setMode] = useState<Mode>('fixed2')
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')
  async function sync(next?: Policy) {
    setBusy(true)
    setError('')
    try {
      const data = await fetchJson<Policy>(
        url,
        next
          ? {
              method: 'PUT',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify(next),
            }
          : {},
      )
      setSaved(data)
      setMode(data.keyframeMode)
    } catch {
      setError(
        next
          ? 'Could not save. Reload the policy and review before retrying.'
          : 'Policy unavailable. Check admin access and storage.',
      )
    } finally {
      setBusy(false)
    }
  }
  useEffect(() => {
    void sync()
  }, [])
  return (
    <section
      aria-label="Keyframe policy"
      className="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-card px-4 py-3 text-sm"
    >
      <div>
        <h2 className="font-semibold">Video keyframe policy</h2>
        <p className="text-xs text-muted-foreground">
          Applies to outgoing video on supported clients after re-registration.
          Active calls keep their timers.
        </p>
        {mode === 'adaptive' && (
          <p className="text-xs text-muted-foreground">
            No periodic requests. Recovery depends on client and gateway events.
          </p>
        )}
        <p
          role="status"
          className={
            error ? 'text-xs text-destructive' : 'text-xs text-muted-foreground'
          }
        >
          {error ||
            (saved
              ? 'Saved policy · ' +
                presets[saved.keyframeMode] +
                ' · revision ' +
                saved.revision
              : 'Loading…')}
        </p>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <select
          aria-label="Keyframe mode"
          className="h-8 rounded-md border bg-background px-2 text-sm"
          disabled={busy || !saved || !!error}
          value={mode}
          onChange={(e) => setMode(e.target.value as Mode)}
        >
          {Object.entries(presets).map(([value, label]) => (
            <option key={value} value={value}>
              {label}
            </option>
          ))}
        </select>
        <Button
          size="sm"
          variant="outline"
          disabled={busy}
          onClick={() => void sync()}
        >
          Reload policy
        </Button>
        <Button
          size="sm"
          disabled={busy || !saved || !!error || saved.keyframeMode === mode}
          onClick={() => {
            if (saved) void sync({ ...saved, keyframeMode: mode })
          }}
        >
          Save policy
        </Button>
      </div>
    </section>
  )
}
