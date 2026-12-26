# Universal บน dev-text วันที่ 22 ธันวาคม 2026

ระบบหลักใช้ Asterisk 22 PJSIP และ Kamailio เดิม เปลี่ยนเฉพาะ cfg/k2 หลังตรวจว่าไม่มีสายและมีเพียง lab90001 ใน usrloc รอบแรกอ่านนโยบายรายเครื่องไม่ได้จึงคืนไฟล์เดิม จากนั้นใช้ K2_LOCAL_POLICY บังคับโหลด policy-local.cfg ตั้ง default relay และ lab90001 auto ตรวจค่าเทียบกับก่อน deploy แล้ว

Asterisk ใช้ Contact ของ Kamailio ที่ sip:127.0.0.1:5060;transport=tcp ทำให้ To ในขากลับมีโดเมน loopback ส่วน REGISTER ใช้โดเมน public จึงเพิ่มการแปลงเฉพาะคีย์ค้นหาสำหรับ PBX ที่ผ่านการตรวจ โดยคงการตรวจ tuple ของปลายทาง ผลหลังแก้พบ c=IN IP4 203.151.21.121 ทั้ง 36 บรรทัดที่ตรวจใน Gateway ทั้ง 5 สายมี X-K2-Actual-Route relay และ profile_mismatch ที่ขา Kamailio เพราะ policy ของ Gateway 5060 ใช้ AVP ส่วน endpoint kamailio ของ PJSIP เปิด use_avpf

## สายจริงชุดสุดท้ายบนระบบหลัก

| เส้นทาง | ผู้แชร์ | ผลวัดที่ฝั่งรับ |
|---|---|---|
| lab90001 → 9999 | ไม่มี | รับสาย 312 ms เฟรมแรก 377 ms รับ 110 เฟรม |
| lab90001 → 14131 → 00025 | Electron | ภาพแชร์เปลี่ยน 97 กล้องระหว่างแชร์ 117 หลังหยุด 142 ช่วงห่างสูงสุด 110 ms |
| 00025 → lab90001 | Electron | ภาพแชร์เปลี่ยน 97 กล้องระหว่างแชร์ 111 หลังหยุด 117 ช่วงห่างสูงสุด 104 ms |
| lab90001 → 14131 → 00025 | Rust | ภาพแชร์ 59 กล้องระหว่างแชร์ 160 หลังหยุด 70 |
| 00025 → lab90001 | Rust | ภาพแชร์ 59 กล้องระหว่างแชร์ 159 หลังหยุด 71 |

ใช้ scripts/video-14131.mjs ใน softphone-desktop-rust ภาพเคลื่อนไหวและเสียงทดสอบ ตัววัดของสอง SDK ต่างกัน ระยะห่างเฟรมเป็นค่าจาก Rust ฝั่งรับเท่านั้น

## Asterisk 15.5.0 chan_sip ใน Docker network none บน dev-text

ใช้ Kamailio กับ cfg/k2 ชุดเดียวกันและ routing ภายนอกเฉพาะทดสอบ ใช้ SIP client ทดสอบแทน SDK และ Gateway จริง ใช้ Digest กับ lab90001 และ static peer สำหรับ 00025 ตั้ง Queue 001 ให้ 14131 เรียก 00025 รอบแรกมี Contact ซ้ำและปัญหาส่ง ACK ในชุดทดสอบ แยก registration ทีละกรณีและแก้การส่ง ACK ในชุดทดสอบก่อนรันใหม่ ไม่ทดสอบแชร์จอ

ทั้ง 9999, 14131 และขากลับได้ Direct RTP รับ Opus 145 จาก 145 แพ็กเก็ตและ H.264 87 จาก 87 แพ็กเก็ตต่อฝั่ง ในการทดสอบเพิ่มเติมที่ใช้ User-Agent ปกติ ไม่มี K2 Header โทร 9999 ผ่าน RTPengine พอร์ต 15022 ได้ PCMU 100 จาก 100 แพ็กเก็ต ตรวจ offer, answer และ delete ใน RTPengine แล้ว ไม่มีการทดสอบผ่าน NAT ภายนอกหรือโหลดหลายบัญชี

## ย้อนกลับเฉพาะ dev-text

สำเนาก่อนเปลี่ยนอยู่ใน `/root/k2-universal.YDMZv2Ay/backup` เป้าหมายคือ `/data/new_ippbx_ttrs_ivvr/kamailio/kamailio_cfg/cfg/k2` ตรวจว่าไม่มีการเปลี่ยนแปลงอื่น ไม่มีสาย ไม่มีผู้ใช้ที่จะถูกตัด แล้วสำรองชุดปัจจุบัน คืน routes.cfg และ settings.cfg จาก backup ย้าย policy-local.cfg ที่เพิ่มในรอบนี้ออกจากโฟลเดอร์ ตรวจ kamailio -c ก่อน restart เฉพาะ ttrs-ippbx-kamailio-1 ตรวจ htable.dump k2policy, REGISTER ใหม่ และ pjsip show contacts
