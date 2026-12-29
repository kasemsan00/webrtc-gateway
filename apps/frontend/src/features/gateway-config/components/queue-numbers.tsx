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
const detectionModes = ['automatic', 'manual', 'disabled'] as const
const flags = [
  [
    'videoTiming',
    'Correct video timing',
    'Space out prompt frames that arrive in a burst.',
  ],
  [
    'adaptiveAudio',
    'Pace Opus audio',
    'Smooth waiting audio and queue pickup. Automatic mode also spaces live Opus in both directions for paired Direct and Queue calls. Early packets can wait up to 12 ms.',
  ],
  [
    'agentKeyframe',
    'Request an agent keyframe',
    'Align the first complete queue keyframe with pickup and request a refresh if needed.',
  ],
  [
    'monitor',
    'Show call flow',
    'Include transition times in Call Session RTP samples.',
  ],
] as const
type Controls = { detection: (typeof detectionModes)[number] } & Record<
  (typeof flags)[number][0],
  boolean
>
type Settings = { revision: number; rules: Array<Rule>; controls: Controls }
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
    !!x.controls &&
    detectionModes.includes(x.controls.detection) &&
    flags.every(([key]) => typeof x.controls?.[key] === 'boolean') &&
    Array.isArray(x.rules) &&
    !validate(x.rules)
  )
}

export function QueueNumbers() {
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [settings, setSettings] = useState<Settings>()
  const [controls, setControls] = useState<Controls>()
  const [text, setText] = useState({ continuous: '', single: '' })
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(false)
  const manual = controls?.detection === 'manual'
  const rules = !manual
    ? (settings?.rules ?? [])
    : modes.flatMap((mode) =>
        text[mode]
          .split(/[,\r\n]+/)
          .map((x) => x.trim())
          .filter(Boolean)
          .map((number) => ({ number, mode })),
      )
  const invalid = validate(rules)
  const changed =
    settings &&
    controls &&
    (JSON.stringify(settings.rules) !== JSON.stringify(rules) ||
      settings.controls.detection !== controls.detection ||
      flags.some(([key]) => settings.controls[key] !== controls[key]))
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
      setControls(data.controls)
      setText({ continuous: field('continuous'), single: field('single') })
      setSaved(!!next)
    } catch (e) {
      setError(
        e instanceof HttpError && e.status === 409
          ? 'Another admin changed these settings. Reload before saving.'
          : 'Could not access queue video settings. Check admin access and database availability.',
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
          Queue video
        </Button>
      </DialogTrigger>
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl">
        <DialogTitle>Queue video</DialogTitle>
        <DialogDescription>
          For new calls only. The PBX controls dialing, queue playback and
          bridging. Automatic mode also supports live Direct and Queue audio
          pacing.
        </DialogDescription>
        {busy && !settings && <p role="status">Loading queue settings…</p>}
        {settings && controls && (
          <>
            <fieldset className="grid gap-2" disabled={busy}>
              <legend className="mb-2 text-sm font-medium">Detection</legend>
              <div className="grid grid-cols-3 gap-1 rounded-lg bg-muted p-1">
                {detectionModes.map((mode) => (
                  <label
                    key={mode}
                    className="cursor-pointer rounded-md px-1 py-2 text-center text-sm capitalize has-checked:bg-background has-checked:font-medium has-checked:shadow-sm has-focus-visible:ring-2 has-focus-visible:ring-ring"
                  >
                    <input
                      type="radio"
                      name="queue-detection"
                      className="sr-only"
                      checked={controls.detection === mode}
                      value={mode}
                      onChange={() => {
                        setControls({ ...controls, detection: mode })
                        setSaved(false)
                      }}
                    />
                    {mode}
                  </label>
                ))}
              </div>
              <p className="text-xs leading-relaxed text-muted-foreground">
                {manual
                  ? 'Use only the exact numbers below. Separate them with commas or new lines.'
                  : controls.detection === 'automatic'
                    ? 'Applies to every number. The Gateway looks for queue signals, clip timing and an answered agent. Saved number lists are ignored.'
                    : 'Queue detection and timing adjustments are off. Normal keyframe protection stays on.'}
              </p>
            </fieldset>
            {controls.detection !== 'disabled' && (
              <fieldset
                className="divide-y rounded-lg border px-3"
                disabled={busy}
              >
                <legend className="sr-only">Queue media options</legend>
                {flags.map(([key, name, detail]) => (
                  <label
                    key={key}
                    className="flex cursor-pointer items-center justify-between gap-3 py-2"
                  >
                    <span className="grid gap-0.5 text-sm font-medium">
                      {name}
                      <span className="text-xs font-normal text-muted-foreground">
                        {detail}
                      </span>
                    </span>
                    <input
                      type="checkbox"
                      className="size-4 shrink-0"
                      checked={controls[key]}
                      onChange={(e) => {
                        setControls({ ...controls, [key]: e.target.checked })
                        setSaved(false)
                      }}
                    />
                  </label>
                ))}
              </fieldset>
            )}
            {manual &&
              modes.map((mode) => (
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
                      ? 'Use for video that continues until an agent answers.'
                      : 'Use only for a one-second prompt followed by audio.'}
                  </p>
                  <Textarea
                    id={'queue-' + mode}
                    disabled={busy}
                    className="font-mono min-h-16"
                    maxLength={10000}
                    placeholder="Optional"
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
                {!manual
                  ? controls.detection === 'automatic'
                    ? 'All numbers · No list required'
                    : 'Queue video off'
                  : rules.length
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
              if (settings && controls)
                void sync({ revision: settings.revision, rules, controls })
            }}
          >
            {busy && settings ? 'Saving…' : 'Save changes'}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  )
}
