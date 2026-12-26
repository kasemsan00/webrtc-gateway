# จุดเชื่อม Kamailio สำหรับ K2 Direct Universal

ใช้ตรวจระบบ G30 หรือ merge ครั้งแรกเท่านั้น ถ้าเป็น G44 ที่มีจุดเหล่านี้แล้วให้คัดลอกสองไฟล์ตาม README ได้เลย ห้ามวางเอกสารนี้ทั้งไฟล์ใน cfg

ตรวจ branch flags 12–15 ว่าง มี htable, pv, kex, nathelper, textops, xlog, digest auth และ PUBLIC_IP จาก kamailio-local.cfg เดิม

หลังโหลด htable และกำหนด PUBLIC_IP

    include_file "cfg/k2/settings.cfg"

หลังโหลด modules ก่อน routing

    include_file "cfg/k2/routes.cfg"

หลัง auth_check สำเร็จ ก่อน consume_credentials เท่านั้น

    $avp(k2auth) = $au;

ใน REGISTRAR ใช้ save เดิมครั้งเดียว คง error handling เดิม

    route(K2_REG);
    if (!save("location")) {
        sl_reply_error();
    } else {
        route(K2_SAVED);
    }

กำหนด `$avp(to_ast22) = "1";` เฉพาะเมื่อ routing หลักอนุญาตให้ส่งไป Asterisk แล้ว รวมถึง in-dialog ที่ตรวจปลายทางแล้ว ขากลับกำหนด `$avp(astrr)` จาก PBX ที่เชื่อถือได้และ lookup("location") ก่อน relay ถ้ามีการอ่าน k2reg ใน config หลัก ให้เปลี่ยนคีย์จาก user เป็น user@domain ตาม REGISTER

ใน route[RELAY] ก่อน t_relay เรียกคำสั่งนี้ ตรวจทั้งสองระบบว่ามี ASTERISK_TARGET, ASTERISK_PORT, SIP_PORT และ socket UDP ตรงกับระบบเดิม

    route(K2_TO_PBX);

ใน branch_route[MANAGE_BRANCH] ก่อน RTPengine โดย K2_BRANCH เรียก K2_KEEP เอง

    route(K2_BRANCH);
    if (isbflagset(13)) return;

ใน route[NATMANAGE] ก่อน RTPengine

    if (is_request() && has_totag()) route(K2_KEEP);
    if (isbflagset(13)) return;

ใน onreply_route[MANAGE_REPLY] ก่อน NATMANAGE ใช้แทนคู่ K2_STRIP และ K2_REPORT ของ G30

    route(K2_REPLY);

ตรงส่วนเลือก RTP profile ของ RTPengine หลังตั้งค่า flags พื้นฐาน ให้ครอบส่วนเลือก profile เดิมไว้ใน else เพื่อหลีกเลี่ยง profile ซ้ำ

    if (is_request() && $avp(k2legacy) == "1") {
        $xavp(r=>$T_branch_idx) = $xavp(r=>$T_branch_idx) + " rtcp-mux-offer RTP/AVP";
    } else if (is_request() && $avp(k2topeer) != $null) {
        $xavp(r=>$T_branch_idx) = $xavp(r=>$T_branch_idx) + " rtcp-mux-offer RTP/" + $avp(k2topeer);
    } else {
        # เก็บส่วนเลือก profile เดิมที่นี่
    }

ตรวจ t_on_branch และ t_on_reply ทั้งสองทิศทาง แยก SIP NAT, Record-Route, ACL และ authentication ออกจากจุด return ของ RTPengine เสมอ ทดสอบ kamailio -c ก่อน restart

