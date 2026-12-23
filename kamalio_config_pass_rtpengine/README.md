# Kamailio K2 Direct Universal

ใช้ `cfg/k2/settings.cfg` และ `cfg/k2/routes.cfg` ชุดเดียวทั้งสองระบบ ไม่มี site.json หรือรายการ IP ของ Gateway ตรวจ [จุดเชื่อมหลัก](HOOKS-TH.md) ก่อนติดตั้งครั้งแรก

## วิธีเลือกเส้นทาง

เมื่อ REGISTER และ INVITE ของ Gateway ที่ผ่านการยืนยันใช้ K2 Auto  ให้ใช้ Direct RTP ทั้งสองทิศทาง ขาเข้าตรวจจาก REGISTER ที่ตรงกับ Contact หลัง lookup ส่วน Standard SIP, Inherit และ Always relay คงทางเดิมผ่าน RTPengine

TCP และ UDP กำหนดการส่ง SIP เท่านั้น ความต่างของ AVP/AVPF, codec, RTCP mux, พอร์ต RTP หรือประเภทคิวจะไม่บังคับให้ใช้ relay ระบบส่ง SDP ให้ปลายทางตกลงกันเองและยังแก้ loopback ของ PBX หากปลายทางต้องแปลงสื่อหรือเข้าถึงกันไม่ได้ ให้เลือก Always relay เพราะ Direct อาจเกิดสายถูกปฏิเสธ เสียงหาย หรือภาพดำได้

หากใช้ chan_sip แบบ UDP แต่ routing หลักยังบังคับ TCP เหมือน dev-text ให้เพิ่ม `#!define K2_PBX_UDP` ใน kamailio-local.cfg ก่อน include routes.cfg เฉพาะเครื่องที่ใช้ PBX แบบ UDP เท่านั้น ค่านี้บังคับทางออกสำหรับ K2 ที่ผ่านการตรวจ ใช้ชุดไฟล์เดิมทั้งสองระบบ ไม่ต้องกำหนด IP เพิ่ม

ทุกบัญชีใช้กฎเดียวกันตาม Media Routing ของ Gateway โดยไม่ต้องกำหนดรายชื่อผู้ใช้ใน Kamailio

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
