import { useState } from 'react'
import { fetchJson, resolveGatewayApiBaseUrl } from '@/lib/http-client'

type NodeRange = {
  name: string
  ip: string
  role: string
  start: number
  end: number
}
type Inventory = { revision: number; entries: Array<NodeRange> }
export function MediaInventory() {
  const [data, set] = useState<Inventory>()
  const [busy, lock] = useState(false)
  const [status, report] = useState('')
  async function sync(save = false) {
    if (busy) return
    lock(true)
    try {
      set(
        await fetchJson<Inventory>(
          resolveGatewayApiBaseUrl() + '/media-inventory',
          save
            ? {
                method: 'PUT',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify(data),
              }
            : undefined,
        ),
      )
      report(save ? 'Saved' : '')
    } catch (e) {
      report(String(e))
    } finally {
      lock(false)
    }
  }
  function replace(i: number, n?: NodeRange) {
    if (!data) return
    const entries = data.entries.slice()
    if (n) entries[i] = n
    else entries.splice(i, 1)
    set({ ...data, entries })
    report('Unsaved changes')
  }
  return (
    <details
      className="my-4 rounded-lg border p-3"
      onToggle={(e) => {
        if (e.currentTarget.open && !data) void sync()
      }}
    >
      <summary className="cursor-pointer font-semibold">
        Media Route · Server inventory
      </summary>
      <p className="my-2 text-sm text-muted-foreground">
        ใช้วิเคราะห์สายปัจจุบันและย้อนหลังเท่านั้น ไม่มีผลต่อการส่ง RTP ระบุ IP
        ที่ Gateway เห็นและช่วงพอร์ต RTP ที่ยืนยันแล้ว ห้ามช่วงซ้อนกันใน IP
        เดียวกัน
      </p>
      <fieldset disabled={busy} className="space-y-2 text-sm">
        {data?.entries.map((n, i) => (
          <div key={i} className="flex flex-wrap gap-2 items-end">
            {(['name', 'ip', 'start', 'end'] as const).map((k) => (
              <label key={k}>
                {
                  {
                    name: 'Name',
                    ip: 'IP',
                    start: 'First port',
                    end: 'Last port',
                  }[k]
                }
                <input
                  className="block w-36 rounded border bg-background p-1"
                  type={typeof n[k] === 'string' ? 'text' : 'number'}
                  value={n[k]}
                  onChange={(e) =>
                    replace(i, {
                      ...n,
                      [k]:
                        typeof n[k] === 'string'
                          ? e.target.value
                          : Number(e.target.value),
                    })
                  }
                />
              </label>
            ))}
            <select
              aria-label="Role"
              className="rounded border bg-background p-1"
              value={n.role}
              onChange={(e) => replace(i, { ...n, role: e.target.value })}
            >
              <option value="pbx">PBX</option>
              <option value="relay">RTPengine</option>
              <option value="proxy">Other relay</option>
            </select>
            <button
              type="button"
              className="p-1 text-destructive"
              onClick={() => replace(i)}
            >
              Remove
            </button>
          </div>
        ))}
        <div className="flex items-center gap-3">
          {data && (
            <>
              <button
                type="button"
                disabled={data.entries.length >= 128}
                className="rounded border p-2"
                onClick={() =>
                  replace(data.entries.length, {
                    name: '',
                    ip: '',
                    role: 'pbx',
                    start: 0,
                    end: 0,
                  })
                }
              >
                Add range
              </button>
              <button
                type="button"
                className="rounded bg-primary p-2 text-primary-foreground"
                onClick={() => void sync(true)}
              >
                Save inventory
              </button>
            </>
          )}
          <button type="button" onClick={() => void sync()}>
            Reload
          </button>
          <span role="status">{busy ? 'Loading…' : status}</span>
        </div>
      </fieldset>
    </details>
  )
}
