# แก้ SIP 488 ของ Kamailio กับ Asterisk 22 บน dev-text

ตรวจเมื่อ 26 ธันวาคม 2026 ในช่วง 11.49–12.43 น. ตามเวลาไทย Gateway หลักใช้ branch `upgrade` รุ่น `541c940-sip488-1798261274534` จาก working tree ในเครื่อง ภาพ Docker มี ID `sha256:99a10582e2e73c89c406d5081292893984188679ce7afe1351635e63c3dbd5f9` ตรวจเวอร์ชันผ่าน local และ public URL ตรงกัน

โทรผ่าน Kamailio สำเร็จ 8 จาก 8 ครั้งหลัง deploy รุ่นสุดท้าย ขา SIP ทั้ง 12 ขามีผลตอบรับ 200 และระดับ Verified ทั้งเสียงและภาพ ไม่พบ SIP 488 หรือ SIP Parsing Error ในชุดทดสอบนี้ ขณะเปลี่ยนจากคลิปรอสายเป็น Agent ยังพบการหยุดของภาพสั้น ๆ ในทุกสาย 14131

## การวิเคราะห์และการแก้ไข

- ก่อนแก้ สาย [vegYdcs61453](https://k2-gateway.kasemsan.com/admin/sessions/vegYdcs61453) เสนอ AVP ทั้งสองสื่อ Kamailio เลือก K2 Direct และ Asterisk ปฏิเสธตอนเจรจา audio stream หลังผ่านการยืนยันตัวตน ได้ 407 → 100 → 488 ใน 152 ms เมื่อทดลอง AVPF กับบัญชีและปลายทางเดิม สาย [h8K6mZhiZshY](https://k2-gateway.kasemsan.com/admin/sessions/h8K6mZhiZshY) ได้ 200
- Asterisk 22.10.1 ใช้ endpoint `kamailio` ซึ่งมี `use_avpf=yes` และเดิมปิด `media_use_received_transport` จึงตรวจโปรไฟล์ที่รับกับค่าตายตัวก่อนเจรจาสื่อ ตัวเลือก media_use_received_transport ให้ PJSIP ใช้ transport ของ offer ในคำตอบ ดู [เอกสาร Asterisk 22](https://docs.asterisk.org/Asterisk_22_Documentation/API_Documentation/Module_Configuration/res_pjsip/#media_use_received_transport) และ [การตรวจในซอร์สรุ่น 22.10.1](https://github.com/asterisk/asterisk/blob/22.10.1/res/res_pjsip_sdp_rtp.c#L1453-L1460)
- เพิ่มเพียง `media_use_received_transport=yes` ใน `[kamailio](+)` ของ `pjsip_custom.conf` คง `use_avpf=yes` เป็นค่าเริ่มต้นของขาออก ตรวจว่าต้นทางที่เข้า endpoint นี้เป็น loopback เท่านั้นและเป็นขา plain RTP เดิม รีโหลดเฉพาะ `res_pjsip.so` ขณะ 0 สายและตรวจผลบน endpoint จริง
- หลัง reload และก่อนสลับ Gateway เดิม [OUu91hIHZw24](https://k2-gateway.kasemsan.com/admin/sessions/OUu91hIHZw24) โทร 9999 ด้วย AVP สำเร็จและได้ AVP ตอบกลับ สาย 14131 [mUIhYK90ZNlA](https://k2-gateway.kasemsan.com/admin/sessions/mUIhYK90ZNlA) ไปถึง Agent [bAZ2heT4ehhA](https://k2-gateway.kasemsan.com/admin/sessions/bAZ2heT4ehhA) จึงแยกผลของการแก้ที่ PJSIP ออกจากการเพิ่มข้อมูลวินิจฉัยใน Gateway ได้
- Gateway เพิ่ม offeredAudioProfile, offeredVideoProfile และ requestedMediaRoute เมื่อมีข้อมูลในเหตุการณ์ปฏิเสธ SDP 488/606 เดิม โดยอ่านจาก INVITE ของครั้งนั้น คงเหตุผลและสถานะเดิม ไม่บันทึก SDP หรือข้อมูลยืนยันตัวตนลงฟิลด์ใหม่ ไม่ส่ง INVITE ซ้ำเพื่อบังคับเปลี่ยนโปรไฟล์ และตัด debug ที่แสดง challenge กับข้อมูลบัญชีออกจากขั้นตอบ challenge
- ตรวจสถานะก่อนสลับ Gateway ไม่มีสายค้าง ระหว่างเริ่มคอนเทนเนอร์พบ 502 ชั่วคราวก่อน API ตอบปกติ ไม่มีการ restart Asterisk, Kamailio หรือ RTPengine ค่าของ Agent 00025 ผ่าน 5160 คงเป็น AVP ตลอดการทดสอบ เมื่อจบคืนค่าหน้า SIP Servers ของ 5060 เป็น `inherit / k2-auto` มีผลเป็น AVP revision 68 ส่วน 5160 คง `inherit / pbx`

## ผลโทรผ่าน Gateway หลักหลัง deploy

ตารางแสดงเวลา ms จากการกดโทรของ Client ถึงแต่ละเหตุการณ์ โดย Active ของ 14131 คือการที่ PBX ตอบรับก่อนรอคิว คอลัมน์ภาพคือภาพเคลื่อนไหวจากคู่สายที่ตรวจด้วยสีและแถบเลื่อน ส่วนเสียงคือโทนที่ตรวจพบของปลายทาง ครั้งละ 2 รอบต่อโปรไฟล์และหมายเลข

| หมายเลข | ขา Kamailio | Client Session | Agent Session | Active | ภาพคู่สาย | เสียงคู่สาย | ค้างตอนเปลี่ยนคลิป |
| --- | --- | --- | --- | ---: | ---: | ---: | ---: |
| 9999 | AVP | [84zcaXjNUwh8](https://k2-gateway.kasemsan.com/admin/sessions/84zcaXjNUwh8) | — | 293 | 359 | 363 | — |
| 9999 | AVP | [QbuiLlGErI7B](https://k2-gateway.kasemsan.com/admin/sessions/QbuiLlGErI7B) | — | 243 | 275 | 308 | — |
| 9999 | AVPF | [RbQE8qioh6gx](https://k2-gateway.kasemsan.com/admin/sessions/RbQE8qioh6gx) | — | 292 | 362 | 367 | — |
| 9999 | AVPF | [Oo4wWzgAsR29](https://k2-gateway.kasemsan.com/admin/sessions/Oo4wWzgAsR29) | — | 250 | 304 | 342 | — |
| 14131 | AVP | [KHyVr8dteYmd](https://k2-gateway.kasemsan.com/admin/sessions/KHyVr8dteYmd) | [UkzPByLJPM5I](https://k2-gateway.kasemsan.com/admin/sessions/UkzPByLJPM5I) | 260 | 3,598 | 3,670 | 349 |
| 14131 | AVP | [20BAp5e9BTz5](https://k2-gateway.kasemsan.com/admin/sessions/20BAp5e9BTz5) | [iiEN9PhZbFsZ](https://k2-gateway.kasemsan.com/admin/sessions/iiEN9PhZbFsZ) | 229 | 3,587 | 3,671 | 347 |
| 14131 | AVPF | [f2f4XHImTXzg](https://k2-gateway.kasemsan.com/admin/sessions/f2f4XHImTXzg) | [wFuSnZfHKgfN](https://k2-gateway.kasemsan.com/admin/sessions/wFuSnZfHKgfN) | 240 | 3,545 | 3,626 | 330 |
| 14131 | AVPF | [0JKxnF1y55dk](https://k2-gateway.kasemsan.com/admin/sessions/0JKxnF1y55dk) | [Y7DAS6KvHmXc](https://k2-gateway.kasemsan.com/admin/sessions/Y7DAS6KvHmXc) | 228 | 3,606 | 3,681 | 377 |

[ดาวน์โหลดข้อมูลแยกครบ 12 ขา](calls.csv) ค่าเป็นตัววัดปลายทางจาก WebRTC getStats และตัวตรวจภาพเสียง ตัวเลขศูนย์ของ packet loss มาจากตัวนับที่อ่านได้ก่อนวางสาย

## ภาพและเสียง

โทร SIP จริงผ่าน Electron 45.4.1 และ WsAgentService กับ SDK 0.1.54 ใช้สื่อสังเคราะห์ทั้งสองฝั่งในหน้าต่างซ่อน โดย Client ส่งเสียง 730 Hz และภาพพื้นน้ำเงิน Agent ส่งเสียง 1,000 Hz และภาพพื้นแดง มีแถบเคลื่อนที่เพื่อตรวจการเปลี่ยนเฟรม ทดสอบเสียงที่ถอดรหัสด้วย Web Audio และตรวจภาพใน video element ด้วย requestVideoFrameCallback การวัดนี้ไม่ครอบคลุมกล้อง ไมโครโฟน ลำโพงจริง หรือความชัดเจนของบทสนทนาจากคน

รอบก่อนแก้ใช้แหล่งภาพ canvas ที่ถูกจำกัดอัตราเข้ารหัสเมื่อซ่อนหน้าต่าง จึงใช้รอบนั้นยืนยันเฉพาะการเชื่อมต่อ รอบสุดท้ายทั้ง 8 สายใช้ MediaStreamTrackGenerator แบบเดียวกันที่ 1280×720 30 fps ใช้เวลาประมาณ 12.5 วินาทีหลังพบภาพคู่สายต่อครั้ง สลับลำดับทดสอบโดยเริ่มและจบที่ AVP ไม่มีการจำกัดเครือข่าย

- ถอดรหัส H.264 ได้ 29.87–30.09 fps ระหว่างการสนทนา อัตราภาพที่ตรวจจาก video element อยู่ที่ 26.65–29.37 fps ทุกขารับ Opus และวิดีโอคู่สาย มีภาพเคลื่อนไหวอย่างน้อย 300 ครั้งต่อขา
- ผลรวมตัวนับ WebRTC ฝั่งรับมีเสียง 7,749 และภาพ 8,032 แพ็กเก็ต ไม่พบ packet loss หรือ framesDropped ไม่มี write errors ในตัวอย่าง RTP Path ที่บันทึกบน Gateway ตรวจพบโทนถูกฝั่งครบ 2,865/2,865 จุดตรวจช่วงคงที่
- 14131 คิว 001 มี ENTERQUEUE, CONNECT และ COMPLETECALLER ครบอย่างละ 4 ครั้ง คลิปรอเป็น 640×480 และเปลี่ยนเป็น 1280×720 เมื่อ Agent รับสาย ภาพ Agent ปรากฏที่ Client ใน 112–121 ms หลัง Agent เข้า Active
- Chromium รายงานภาพค้างครั้งเดียวต่อสาย 14131 ตรงกับการเปลี่ยนคลิปรอเป็น Agent 330–377 ms ไม่มี freeze เพิ่มหลังเห็นภาพคู่สายและผ่านช่วงเริ่มต้น ทั้ง 4 สายมีช่วงห่างสูงสุดระหว่างภาพ Agent ที่ตรวจได้ 68–84 ms
- Audio Concealment ที่ Client ของ 14131 ทั้งสายอยู่ที่ 0.970–1.652% ส่วนใหญ่เกิดก่อนหรือระหว่างเปลี่ยนเป็น Agent เมื่อวัดจากตัวอย่างแรกหลังพบภาพคู่สายอย่างน้อย 500 ms ถึงตัวอย่างสุดท้าย พบ 0% ใน 3 สาย อีกสายพบ 0.212% ฝั่ง Agent อยู่ที่ 0% ทั้ง 4 สาย Echo 9999 อยู่ที่ 0–0.088% ทั้งสาย
- การทดลองมีเพียง 2 ครั้งต่อช่อง จึงยังสรุปไม่ได้ว่า AVP หรือ AVPF เร็วกว่า ความสะดุดช่วงเปลี่ยนคลิปยังเกิดได้ทั้งคู่ ควรตรวจระยะห่างของเฟรมสุดท้ายจากคลิปกับ IDR แรกจาก Agent แยกจากเหตุปฏิเสธ SDP

## การยืนยัน Media Route

ตรวจ K2DIRECT ใน log Kamailio ด้วย SIP Call-ID ครบทั้ง 8 สายขา Client ตรวจ SDP offer และ answer ครบ 24 รายการ โปรไฟล์ตรงกันทั้งเสียงและภาพ ปลายทาง SDP, RTP source และ RTP destination ตรงกับ Asterisk ครบ 12 ขา อยู่ในช่วงพอร์ต 10000–14999 ไม่มีขาที่ใช้ RTPengine ในชุดนี้

อ่าน API รายละเอียด ประวัติที่กรองตามเส้นทาง และ sip-call-profile ของทุก Session แล้วเทียบกับข้อมูลดิบ ตรวจป้ายทั้ง 12 รายการใน Chrome โดยใช้ frontend ที่ deploy และส่งค่าจาก API ที่เก็บมาจริงให้หน้าแสดงผลหลังตัดข้อมูลระบุตัวผู้ใช้ ปิดการเรียกอื่นที่ไม่เกี่ยวข้อง มี 0 page errors ภาพตัวอย่างด้านล่างเป็นสองขาของสายเดียวกัน

### Client ผ่าน Kamailio

![Direct RTP AVPF พร้อมหลักฐานเสียงและภาพ](f2f4XHImTXzg.png)

### Agent ต่อ Asterisk โดยตรง

![Direct PBX AVP พร้อมหลักฐานเสียงและภาพ](wFuSnZfHKgfN.png)

## ตรวจซ้ำและการดูแลระบบ

ผ่าน go test ./..., go vet ./..., Go race detector เฉพาะชุดเกี่ยวข้อง และทดสอบสคริปต์แปลงไฟล์ PJSIP ทั้งแบบปกติ การรันซ้ำ และค่าขัดแย้ง ดู [แนวทางติดตั้งสำหรับ PJSIP](../../../kamalio_config_pass_rtpengine/README.md) ไฟล์สำรองก่อนแก้อยู่ที่ `/data/k2-gateway/release-sip488-1798261274534` บน dev-text มี `pjsip_custom.before` และ `override.bak` สำหรับย้อนแต่ละส่วนแยกกัน ตรวจค่าและ diff ก่อนย้อนเพื่อรักษาการเปลี่ยนแปลงที่เกิดภายหลัง

หลังวางสายไม่มีการลงทะเบียนทดสอบค้าง ไม่มี active channels และ Gateway healthy ยังมี REGISTER retry เดิมของ trunk 44, 55 และ 57 ซึ่งแยกจากการยืนยันตัวตน INVITE ของสายทดสอบ

