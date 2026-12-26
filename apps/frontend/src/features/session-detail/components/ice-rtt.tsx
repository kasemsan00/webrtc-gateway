export const levels = [
  { max: 30, label: 'ดีเยี่ยม', color: '#059669' },
  { max: 50, label: 'ดีมาก', color: '#16a34a' },
  { max: 100, label: 'ดี', color: '#65a30d' },
  { max: 150, label: 'พอใช้', color: '#ca8a04' },
  { max: 200, label: 'หน่วงปานกลาง', color: '#ea750c' },
  { max: 300, label: 'หน่วงสูง', color: '#ea580c' },
  { max: 500, label: 'แย่', color: '#dc2626' },
  { max: Infinity, label: 'วิกฤต', color: '#be123c' },
]
const unknown = { label: 'ไม่มีข้อมูล', color: '#94a3b8' }
export function rttLevel(ms?: number | null) {
  if (ms == null || !Number.isFinite(ms) || ms < 0) return unknown
  return levels.find((x) => ms <= x.max) ?? unknown
}
export function RttGuide() {
  return (
    <div lang="th" className="space-y-2 text-sm">
      <p>
        เวลาไปกลับระหว่าง Gateway กับแอปของสายนี้บนเส้นทาง WebRTC ที่ใช้อยู่
        หน่วยมิลลิวินาที (ms) ยิ่งต่ำยิ่งตอบสนองเร็ว
        ค่านี้ไม่รวมเวลาเข้ารหัสภาพและเวลารอเล่นที่ปลายทาง
      </p>
      <p className="text-xs font-medium">
        เกณฑ์แนะนำสำหรับความหน่วง · เป้าหมายไม่เกิน 100 ms
      </p>
      <ul className="space-y-1 text-xs tabular-nums">
        {levels.map((l, i) => (
          <li key={l.label} className="flex items-center gap-2">
            <i
              aria-hidden
              className="size-2.5 rounded-full"
              style={{ background: l.color }}
            />
            <span className="flex-1">{l.label}</span>
            <span>
              {i === 0
                ? '0–30'
                : i === 7
                  ? '> 500'
                  : '> ' + levels[i - 1].max + ' ถึง ' + l.max}{' '}
              ms
            </span>
          </li>
        ))}
      </ul>
      <p className="text-xs text-muted-foreground">
        ดูร่วมกับ Jitter และ Loss แม้ RTT ต่ำก็อาจมีภาพสะดุดได้ เครื่องหมาย —
        หมายถึงไม่มีค่าที่วัดได้
      </p>
    </div>
  )
}
