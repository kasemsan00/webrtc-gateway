import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Textarea } from '@/components/ui/textarea'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
import {
  HttpError,
  fetchJson,
  resolveGatewayApiBaseUrl,
} from '@/lib/http-client'

type Mode = 'continuous' | 'single'
type Rule = { number: string; mode: Mode }
type Settings = { revision: number; rules: Array<Rule> }
const modes = ['continuous', 'single'] as const

function validate(rows: Array<Rule | null>) {
  if (rows.length > 256) return 'Enter up to 256 queue numbers.'
  const seen = new Set<string>()
  for (const r of rows) {
    if (
      !r ||
      typeof r.number !== 'string' ||
      !/^[0-9]{1,32}$/.test(r.number) ||
      !modes.includes(r.mode)
    )
      return 'Use 1–32 digits per number. Separate numbers with commas or new lines.'
    if (seen.has(r.number))
      return (
        'Duplicate queue number ' + r.number + '. Enter each number only once.'
      )
    seen.add(r.number)
  }
  return ''
}
function isSettings(data: unknown): data is Settings {
  if (!data || typeof data !== 'object') return false
  const x = data as Partial<Settings>
  return (
    typeof x.revision === 'number' &&
    Number.isSafeInteger(x.revision) &&
    x.revision > 0 &&
    Array.isArray(x.rules) &&
    !validate(x.rules)
  )
}

export function QueueNumbers() {
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [settings, setSettings] = useState<Settings>()
  const [text, setText] = useState({ continuous: '', single: '' })
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const rules = modes.flatMap((mode) =>
    text[mode]
      .split(/[,\r\n]+/)
      .map((x) => x.trim())
      .filter(Boolean)
      .map((number) => ({ number, mode })),
  )
  const invalid = validate(rules)
  const changed =
    settings && JSON.stringify(settings.rules) !== JSON.stringify(rules)
  async function sync(next?: Settings) {
    setBusy(true)
    setError('')
    setSaved(false)
    try {
      const data = await fetchJson<unknown>(
        resolveGatewayApiBaseUrl() + '/config/queue-numbers',
        next
          ? {
              method: 'PUT',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify(next),
            }
          : {},
      )
      if (!isSettings(data)) throw Error()
      const field = (mode: Mode) =>
        data.rules
          .filter((r) => r.mode === mode)
          .map((r) => r.number)
          .join(', ')
      setSettings(data)
      setText({ continuous: field('continuous'), single: field('single') })
      setSaved(!!next)
    } catch (e) {
      setError(
        e instanceof HttpError && e.status === 409
          ? 'Another admin changed the list. Reload before saving.'
          : 'Could not access queue numbers. Check admin access and database availability.',
      )
    } finally {
      setBusy(false)
    }
  }
  return (
    <Dialog
      open={open}
      onOpenChange={(show) => {
        if (busy) return
        setOpen(show)
        if (show) {
          setSettings(undefined)
          void sync()
        }
      }}
    >
      <DialogTrigger asChild>
        <Button variant="outline" size="sm">
          Queue numbers
        </Button>
      </DialogTrigger>
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl">
        <DialogTitle>Queue numbers</DialogTitle>
        <DialogDescription>
          Adjust RTP timing for new outbound calls to exact numbers. The PBX
          controls playback. Separate numbers with commas or new lines.
        </DialogDescription>
        {busy && !settings && <p role="status">Loading queue numbers…</p>}
        {settings && (
          <>
            {modes.map((mode) => (
              <div key={mode} className="grid gap-1.5">
                <label
                  className="text-sm font-medium"
                  htmlFor={'queue-' + mode}
                >
                  {mode === 'continuous'
                    ? 'Continuous video'
                    : 'Single short clip'}
                </label>
                <p className="text-xs text-muted-foreground">
                  {mode === 'continuous'
                    ? 'Use for video that continues until an agent answers. Includes audio pacing.'
                    : 'Use only for a one-second prompt followed by audio. Stretches the initial video and paces audio.'}
                </p>
                <Textarea
                  id={'queue-' + mode}
                  disabled={busy}
                  className="font-mono min-h-16"
                  maxLength={10000}
                  placeholder={
                    mode === 'continuous' ? '14131, 14132, 001' : 'Optional'
                  }
                  value={text[mode]}
                  onChange={(e) => {
                    setText({ ...text, [mode]: e.target.value })
                    setSaved(false)
                  }}
                />
              </div>
            ))}
            {invalid ? (
              <p role="alert" className="text-sm text-destructive">
                {invalid}
              </p>
            ) : (
              <p role="status" className="text-sm text-muted-foreground">
                {saved ? 'Saved. ' : ''}
                {rules.length
                  ? rules.length + ' / 256 queue numbers'
                  : changed
                    ? 'Saving an empty list disables queue timing for all new calls.'
                    : 'Queue timing is off for all numbers.'}
              </p>
            )}
          </>
        )}
        {error && (
          <p className="text-sm text-destructive" role="alert">
            {error}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button variant="outline" disabled={busy} onClick={() => void sync()}>
            Reload
          </Button>
          <Button
            disabled={busy || !changed || !!invalid || !!error}
            onClick={() => {
              if (settings) void sync({ revision: settings.revision, rules })
            }}
          >
            {busy && settings ? 'Saving…' : 'Save changes'}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  )
}
