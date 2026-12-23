const reasons: Record<string, [string, string]> = {
  compatible: ['Compatible', 'ตรวจสอบ SDP ผ่านแล้ว'],
  policy: ['Policy', 'เลือกเส้นทางตามนโยบายของ Gateway'],
  sdp: ['SDP incompatible', 'SDP ไม่ผ่านเงื่อนไข Direct RTP'],
  'local-policy': ['Local policy', 'นโยบายของ Kamailio ให้ใช้ RTPengine'],
  unverified: ['Unverified', 'ยืนยันแหล่งที่มาของสายไม่ได้'],
  profile_mismatch: [
    'Profile mismatch',
    'โปรไฟล์ AVP หรือ AVPF ของ Gateway, PBX และ SDP ไม่ตรงกัน',
  ],
  profile_missing: [
    'Profile missing',
    'ไม่มีข้อมูลโปรไฟล์จาก Gateway สำหรับเส้นทางนี้',
  ],
  profile_changed: [
    'Profile changed',
    'โปรไฟล์ตอนโทรต่างจากตอนลงทะเบียน รอ REGISTER รอบใหม่',
  ],
  media_ip_mismatch: ['Media IP mismatch', 'IP ของสื่ออยู่นอกค่าที่อนุญาต'],
  media_port_out_of_range: [
    'Media port out of range',
    'พอร์ตสื่ออยู่นอกช่วงที่อนุญาต',
  ],
  rtcp_mux_missing: ['Missing RTCP mux', 'มีช่องสื่อที่ไม่ระบุ rtcp-mux'],
  codec_incompatible: [
    'Codec mismatch',
    'ช่องเสียงต้องมี Opus และช่องวิดีโอต้องมี H.264',
  ],
  unsupported_media: [
    'Unsupported SDP',
    'ชนิดสื่อหรือรูปแบบ SDP ไม่รองรับ Direct RTP',
  ],
  rewrite_failed: ['Rewrite failed', 'เปลี่ยนที่อยู่สื่อของ PBX ไม่สำเร็จ'],
  loopback_rewritten: [
    'PBX IP corrected',
    'Kamailio เปลี่ยนที่อยู่สื่อจาก 127.0.0.1 เป็น IP ของ PBX โดยคงพอร์ตเดิม',
  ],
}

export function routeReason(reason?: string) {
  return reason && Object.hasOwn(reasons, reason) ? reasons[reason] : undefined
}
