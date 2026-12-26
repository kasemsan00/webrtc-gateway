import type { recoveryWindows } from './route-recovery'

function stamp(t?: number) {
  if (t === undefined) return '—'
  return new Date(t).toLocaleTimeString('en-GB', {
    timeZone: 'Asia/Bangkok',
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    fractionalSecondDigits: 3,
  })
}
export function RouteRecoveryPanel({
  windows,
  focus,
}: {
  windows: ReturnType<typeof recoveryWindows>
  focus: (ms: number) => void
}) {
  if (!windows.length) return null
  return (
    <section className="my-3 min-w-0 rounded-xl border p-4 text-sm">
      <h3 className="font-semibold">
        Video recovery · {windows.length} transitions
      </h3>
      <p className="my-2 text-xs text-muted-foreground">
        เลือกเวลาที่พบการเปลี่ยนเพื่อดู Timeline ±15 วินาที
        ตารางเทียบตัวอย่างก่อนหน้ากับข้อมูลที่มีใน 5 วินาทีถัดไป แยกภาพค้างที่
        Client รายงานออกจากช่วงห่าง RTP marker เกิน 250 ms ที่ Gateway ส่งออก
      </p>
      <div className="max-h-72 overflow-auto">
        <table className="w-full text-left text-xs">
          <thead className="sticky top-0 bg-card">
            <tr>
              {[
                'Detected · Bangkok',
                'Route / Video endpoint',
                'Client freezes',
                'RTP gaps',
                'PLI / FIR',
                'Keyframe',
                'Request → frame',
              ].map((x) => (
                <th className="whitespace-nowrap p-2" key={x}>
                  {x}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {windows.map((w) => (
              <tr key={w.time} className="border-t align-top tabular-nums">
                <td className="p-2">
                  <button
                    type="button"
                    className="text-primary underline"
                    onClick={() => focus(w.time)}
                  >
                    {stamp(w.time)}
                  </button>
                  <div className="whitespace-nowrap text-muted-foreground">
                    {w.valid
                      ? stamp(w.start) + ' – ' + stamp(w.until)
                      : 'Sparse samples'}
                  </div>
                </td>
                <td className="min-w-48 break-all p-2">
                  {w.labels.map((label) => (
                    <div key={label}>{label}</div>
                  ))}
                </td>
                <td
                  className={
                    'whitespace-nowrap p-2 ' +
                    (w.freezes
                      ? 'font-semibold text-rose-600 dark:text-rose-400'
                      : '')
                  }
                >
                  {w.freezes ?? '—'}
                  {w.frozenMs !== undefined &&
                    ' · ' + Math.round(w.frozenMs) + ' ms'}
                </td>
                <td className="p-2">{w.gaps ?? '—'}</td>
                <td className="p-2">
                  {stamp(w.request)}
                  {w.request !== undefined && (
                    <div className="text-muted-foreground">
                      {w.generic ? 'Any leg' : 'SIP'}
                    </div>
                  )}
                </td>
                <td className="p-2">{stamp(w.keyframe)}</td>
                <td className="whitespace-nowrap p-2">
                  {w.delay !== undefined ? w.delay + ' ms' : '—'}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="mt-2 text-xs text-muted-foreground">
        — หมายถึงหลักฐานไม่พอ · เวลา Request → frame วัดจากคำขอฝั่ง SIP
        ถึงคีย์เฟรมถัดไปที่พบในตัวอย่าง อาจมีเหตุการณ์คั่นระหว่างตัวอย่าง
        จึงใช้ดูช่วงเวลาที่สัมพันธ์กันเท่านั้น
      </p>
    </section>
  )
}
