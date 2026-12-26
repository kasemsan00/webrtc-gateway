# Kamailio K2 Direct Universal

ใช้ `cfg/k2/settings.cfg` และ `cfg/k2/routes.cfg` ชุดเดียวทั้งสองระบบ ไม่มี site.json หรือรายการ IP ของ Gateway ตรวจ [จุดเชื่อมหลัก](HOOKS-TH.md) ก่อนติดตั้งครั้งแรก

## วิธีเลือกเส้นทาง

เมื่อ REGISTER และ INVITE ของ Gateway ที่ผ่านการยืนยันใช้ K2 Auto  ให้ใช้ Direct RTP ทั้งสองทิศทาง ขาเข้าตรวจจาก REGISTER ที่ตรงกับ Contact หลัง lookup ส่วน Standard SIP, Inherit และ Always relay คงทางเดิมผ่าน RTPengine

TCP และ UDP กำหนดการส่ง SIP เท่านั้น ความต่างของ AVP/AVPF, codec, RTCP mux, พอร์ต RTP หรือประเภทคิวจะไม่บังคับให้ใช้ relay ระบบส่ง SDP ให้ปลายทางตกลงกันเองและยังแก้ loopback ของ PBX หากปลายทางต้องแปลงสื่อหรือเข้าถึงกันไม่ได้ ให้เลือก Always relay เพราะ Direct อาจเกิดสายถูกปฏิเสธ เสียงหาย หรือภาพดำได้

หากใช้ chan_sip แบบ UDP แต่ routing หลักยังบังคับ TCP เหมือน dev-text ให้เพิ่ม `#!define K2_PBX_UDP` ใน kamailio-local.cfg ก่อน include routes.cfg เฉพาะเครื่องที่ใช้ PBX แบบ UDP เท่านั้น ค่านี้บังคับทางออกสำหรับ K2 ที่ผ่านการตรวจ ใช้ชุดไฟล์เดิมทั้งสองระบบ ไม่ต้องกำหนด IP เพิ่ม

ทุกบัญชีใช้กฎเดียวกันตาม Media Routing ของ Gateway โดยไม่ต้องกำหนดรายชื่อผู้ใช้ใน Kamailio

## Asterisk 22 PJSIP และ Direct RTP ที่มีทั้ง AVP กับ AVPF

ใน K2 Auto ที่เลือก Direct RTP ให้ตรวจโปรไฟล์ของ offer ที่ส่งถึง Asterisk และ endpoint ที่ PJSIP เลือกจริง หาก endpoint บังคับ AVPF แล้วได้ข้อเสนอ AVP อาจได้ 488 ก่อนตกลง codec ตรวจ [วิธีพิสูจน์และผลโทรจริงบน dev-text](../docs/gateway/sip488-kamailio-2026-12-26/README.md) ก่อนเปลี่ยนค่า 488 เพียงอย่างเดียวบอกสาเหตุไม่ได้

สำหรับขาที่รับ plain RTP จาก Kamailio ภายในที่เชื่อถือได้และต้องรองรับทั้งสองโปรไฟล์ ให้ตรวจ `pjsip show identify kamailio-identify` และ `pjsip show endpoint kamailio` ที่ dev-text ต้นทางจำกัดไว้ที่ 127.0.0.1 และใช้ media_encryption=no ค่า `use_avpf=yes` ยังคงเป็นค่าเริ่มต้นของ offer ที่ Asterisk สร้างเอง เพิ่ม `media_use_received_transport=yes` เฉพาะในส่วน endpoint `[kamailio](+)` ของ pjsip_custom.conf เพื่อให้ answer ตาม transport ของ offer ที่เข้ามา

ตัวเลือกนี้เปลี่ยนการตรวจ media transport รวมถึงการตรวจความเข้ากันได้ด้าน encryption ในเส้นทางปกติ ใช้เฉพาะ endpoint ที่ประเมินข้อกำหนดการเข้ารหัสและต้นทางเรียบร้อย ห้ามนำตัวอย่างไปตั้งทั้งระบบหรือใช้เป็นค่าเริ่มต้นสำหรับ SRTP, WebRTC หรือ chan_sip ดู [เอกสาร PJSIP](https://docs.asterisk.org/Asterisk_22_Documentation/API_Documentation/Module_Configuration/res_pjsip/#media_use_received_transport) และ [ซอร์ส Asterisk 22.10.1](https://github.com/asterisk/asterisk/blob/22.10.1/res/res_pjsip_sdp_rtp.c#L1453-L1460)

สคริปต์นี้สร้างไฟล์ใหม่สำหรับตรวจ diff รันจากโฟลเดอร์นี้ในพื้นที่ส่วนตัวที่มีสำเนาไฟล์ custom เดิม สคริปต์ตรวจเฉพาะข้อความในไฟล์ จึงยังต้องตรวจค่าที่มีผลจริงจาก Asterisk โดยเฉพาะ identify และการเข้ารหัส

```sh
umask 077
python3 -B -m unittest test_pjsip_received_transport
python3 -B pjsip_received_transport.py pjsip_custom.before pjsip_custom.proposed
diff -u pjsip_custom.before pjsip_custom.proposed
```

ตรวจว่า diff เพิ่มเพียงบรรทัดดังกล่าว สำรองต้นฉบับอีกครั้งก่อนติดตั้ง คง inode เดิมหากใช้ single-file bind mount ตรวจเนื้อหาใน container ก่อน reload เมื่อไม่มีสาย ใช้ `module reload res_pjsip.so` ตรวจ effective endpoint ทั้งขา Kamailio และขา Agent ทดสอบ REGISTER ใหม่ จากนั้นตรวจ INVITE, 200, audio/video และ Media Route ของแต่ละขา หากต้องย้อน ให้ตรวจว่าต้นฉบับที่ใช้งานยังตรงกับไฟล์ที่เพิ่งติดตั้งแล้วคืนสำเนาและ reload ใหม่ การแก้เฉพาะ PJSIP นี้ไม่ต้อง restart Kamailio

## วิธีใช้บนเครื่องที่มี G44 แล้ว

เปิด shell จากโฟลเดอร์ที่มี README ตรวจว่า `ROOT` ตรงกับ bind mount ของเครื่อง คำสั่งตรวจ syntax นี้ใช้ image ของ dev-text

```sh
set -eu
ROOT=/data/new_ippbx_ttrs_ivvr/kamailio/kamailio_cfg
BACKUP=$(mktemp -d /root/k2-before-copy.XXXXXXXX)
cp -a "$ROOT/cfg/k2/." "$BACKUP/"
echo "$BACKUP"
docker run --rm --network none --entrypoint kamailio \
  -v "$ROOT:/etc/kamailio:ro" -v "$PWD/cfg/k2:/etc/kamailio/cfg/k2:ro" \
  thspinsoft/ttrs-ippbx-kamailio:1.1.0 -c -f /etc/kamailio/kamailio.cfg
```

เมื่อ syntax ผ่าน ตรวจว่าไม่มีสายและเลือกเวลาที่รีสตาร์ตได้ TCP registrations จะต้องเชื่อมต่อใหม่ ตัวอย่างชื่อ container เป็นของ dev-text

```sh
cp cfg/k2/settings.cfg cfg/k2/routes.cfg "$ROOT/cfg/k2/"
docker restart ttrs-ippbx-kamailio-1
docker exec ttrs-ippbx-kamailio-1 kamcmd htable.dump k2request
```

รอ REGISTER ใหม่แล้วตรวจ `kamcmd htable.dump k2profile` จากใน container ใช้คีย์ `user@domain` ตาม REGISTER ตรวจทั้งขาเข้าและออกใน Active Sessions และทดสอบ SIP เดิม การเปลี่ยนค่าใน Admin UI มีผลเมื่อ REGISTER ใหม่และเริ่มสายใหม่

ย้อนกลับใน shell เดิมช่วงที่ไม่มีสาย

```sh
cp "$BACKUP/settings.cfg" "$BACKUP/routes.cfg" "$ROOT/cfg/k2/"
docker restart ttrs-ippbx-kamailio-1
```

## ขอบเขต

- ใช้ `PUBLIC_IP` จาก Kamailio เดิมสำหรับ SIP ของ Gateway เครื่องเดียวกันและ IP สื่อของ PBX ตัวอย่างนี้ใช้ PBX บน loopback หากเครื่องไม่มีการแทนค่า `PUBLIC_IP` ให้ตรวจระบบเดิมก่อนเปิดใช้
- อ่าน user, domain, port และ TCP flow จาก REGISTER ตรวจ Contact กับต้นทาง ไม่มีรายการ IP หรือเบอร์ปลายทางเพิ่มเติม ใช้ปลายทางที่ routing หลักอนุญาตแล้วเท่านั้น
- ระบบแยกเครื่องรองรับ TCP listener ส่วนตัวที่มี ACL หรือ VPN จำกัดเฉพาะ Gateway โดยตั้ง `K2_PRIVATE_PORT` เป็นพอร์ตฝั่ง Kamailio ที่มีอยู่แล้ว ค่า 0 ปิดทางนี้ ห้ามใช้พอร์ตที่เปิดให้ผู้ใช้ทั่วไป ห้ามใช้ต้นทางร่วมกับ proxy หรือ NAT ที่รวมผู้ใช้ซึ่งไม่ได้รับความเชื่อถือ
- ข้อมูล REGISTER อายุ 150 วินาที หนึ่ง TCP flow ล่าสุดต่อบัญชี ใช้ relay สำหรับหลาย contact หรือ fork

## ทดสอบแบบแยกจากระบบจริง

smoke.py จำลอง auth และ lookup ใน container ที่ปิด network ใช้สำหรับนักพัฒนาเท่านั้น รันจากโฟลเดอร์นี้บน Linux

```sh
set -e
for opt in "" "--chan" "--private" "--chan --private" "--chan --override"; do
  docker run --rm --network none -v "$PWD:/test:ro" -w /test --entrypoint python3 thspinsoft/ttrs-ippbx-kamailio:1.1.0 -B smoke.py $opt
done
```

[ผลทดสอบรุ่นก่อนเปลี่ยนนโยบาย Direct บน dev-text](dev-text-universal.md)
