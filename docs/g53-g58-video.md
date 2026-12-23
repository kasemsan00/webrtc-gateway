# G53–G58 · การวัดวิดีโอ H.264

ผลบน Windows และ NVIDIA GeForce RTX 5090 ใช้ภาพเคลื่อนไหวสังเคราะห์ ส่งกลับผ่าน WebRTC ในเครื่อง ไม่มี SIP, OBS, Kamailio หรือ RTPengine ในเส้นทางนี้

| ขนาดและ FPS ที่ขอ | Rust ส่ง / รับ | Electron ส่ง / รับ |
| --- | --- | --- |
| 1280×720 50 | 50 / 50 | 49.8 / 50.1 |
| 1280×720 60 | 60 / 60 | 60 / 60 |
| 1920×1080 30 | 30 / 30 | 30 / 30 |
| 1920×1080 60 | 60 / 60 | 60 / 60 |

Rust ใช้ media_benchmark ใน SDK ตั้ง start 3000 และ max 6500 kbps ใช้ NVIDIA H.264 ในโหมด Auto อ่านค่า FPS จากสถิติ WebRTC ท้ายการทดสอบ Electron ใช้ videoSenderPolicyForConfig จากแอปกับ RTCPeerConnection โดยตรง วัดผลต่างจำนวนเฟรมในช่วง 5 วินาทีหลังเริ่ม 2.4 วินาที Chromium ไม่รายงานชื่อ encoder ในรอบนี้ การทดสอบทั้งสองยืนยันความสามารถของแต่ละเส้นทางเท่านั้น ไม่ใช้จัดอันดับความเร็วหรือคุณภาพของแอป

## ทดสอบซ้ำจาก softphone-desktop-rust ใน PowerShell

```powershell
cargo test --locked -p softphone-sdk --lib media_benchmark -- --ignored --nocapture
$env:SOFTPHONE_TEST_NVDEC_CONCEALED='1'
try {
  cargo test --locked -p softphone-sdk --lib nvdec_concealed -- --ignored --nocapture
} finally {
  Remove-Item Env:SOFTPHONE_TEST_NVDEC_CONCEALED
}
& ../ems-agent-electron/node_modules/electron/dist/electron.exe scripts/video-policy-loopback.cjs
```

G53 และ G55 ดู Debug ฝั่ง Rust แยก SSRC ของวิดีโอหลักและวิดีโอเสริม ตัวเลขตามลำดับคือ error, concealed และ keyframe request จำกัดคำขอจากตัวถอดรหัสแต่ละตัวไว้หนึ่งครั้งต่อ 2 วินาที ให้ libwebrtc จัดการ feedback ตามการเจรจา ผลจำลอง concealed สามเฟรมติดกันพบ PLI ส่ง 1 รับ 1 และคีย์เฟรมรวม 2 เฟรม การจำลองสูญเสีย NVDEC ด้วย SOFTPHONE_TEST_NVDEC_LOSS ผ่านการสลับไปใช้ FFmpeg

G54 ดู Active Sessions → Media Quality ตัวนับ Invalid RTP, Invalid RTCP และ Unexpected PT สำหรับวิดีโอหลักจาก SIP ตรวจรูปแบบก่อนเรียนรู้ที่อยู่ปลายทาง PT ที่ต่างจาก SDP ยังส่งผ่านเพื่อรองรับคู่สายที่ใช้ PT สองทิศทางต่างกัน

G56 และ G57 เลือกความละเอียดและ FPS ในการตั้งค่าวิดีโอสำหรับสายทั่วไป ค่าเริ่มต้น 30 FPS ใช้การตั้งค่าแชร์หน้าจอและประชุมแยกกัน ตรวจขนาดจริง FPS และ quality limitation ระหว่างสาย

G58 ดู Session Detail → Stats เมื่อมีอย่างน้อยสองตัวอย่างใหม่ในหน้าเดียวกัน ใช้ call_stats.data.videoQuality ไม่มีการเติมข้อมูลย้อนหลัง กราฟแสดงวิดีโอหลักสองทิศทาง Loss เป็นค่าประมาณจากผลต่างของตัวนับ ข้ามช่วงที่เปลี่ยนแหล่งสถิติเป็น RTCP RR หรือมีการรีเซ็ตตัวนับ ช่วงห่างระหว่าง RTP marker เกิน 250 ms จะนับเมื่อมีเฟรมถัดไป อาจรวมช่วงพักกล้อง ไม่สามารถยืนยันการค้างที่จอผู้รับได้จากข้อมูลนี้เพียงอย่างเดียว
