package session

import (
	"testing"

	"github.com/pion/rtp"
)

func TestK2VideoHistory(t *testing.T) {
	var s Session
	var camera, screen k2VideoHistory
	p := browserPacket(65535, 5686740, true, auxTestIDR)
	if camera.duplicate(&s, p, "camera") || camera.duplicate(&s, p, "camera") || camera.recent != nil {
		t.Fatal("legacy sessions must not filter or allocate a window")
	}
	s.EnableK2VideoRecovery()
	if camera.duplicate(&s, p, "camera") || screen.duplicate(&s, p, "screen") {
		t.Fatal("independent originals")
	}
	for _, n := range []uint16{0, 2, 1} {
		if camera.duplicate(&s, browserPacket(n, 5698260, true, auxTestIDR), "camera") {
			t.Fatal("new, wrapped, out-of-order and missing packets must pass")
		}
	}
	if !camera.duplicate(&s, p, "camera") || !screen.duplicate(&s, p, "screen") {
		t.Fatal("late RTX was renumbered")
	}
	p.Timestamp++
	if camera.duplicate(&s, p, "camera") {
		t.Fatal("new timestamp")
	}
	p.SSRC++
	if camera.duplicate(&s, p, "camera") {
		t.Fatal("new source")
	}
	p.PayloadType++
	if camera.duplicate(&s, p, "camera") {
		t.Fatal("new payload type")
	}
}

func TestK2DelayedCopyDoesNotReachSIP(t *testing.T) {
	rig := newAuxTestRig(t)
	s := rig.sess
	peer := listenLoopbackUDP(t)
	s.EnableK2VideoRecovery()
	s.mediaForwardReady = true
	s.VideoRTPConn = listenLoopbackUDP(t)
	s.AsteriskVideoAddr = udpAddrOf(peer)
	s.CachedSPS = auxTestSPS
	s.CachedPPS = auxTestPPS
	original := browserPacket(1, 5686740, true, auxTestIDR)
	packets := []*rtp.Packet{original, browserPacket(2, 5690520, true, []byte{0x41, 0x81}), original, original, browserPacket(3, 5695200, true, []byte{0x41, 0x82})}
	s.forwardRTPToAsteriskFrom(&queuedRTPReader{packets: marshalBrowserPackets(t, packets...)}, "video")
	got := readRTP(t, peer)
	frames := 0
	for i, p := range got {
		if i > 0 && (p.SequenceNumber != got[i-1].SequenceNumber+1 || int32(p.Timestamp-got[i-1].Timestamp) < 0) {
			t.Fatalf("SIP numbering or clock regressed at %d", i)
		}
		if p.Marker {
			frames++
		}
	}
	if frames != 3 {
		t.Fatalf("expected three original frames, got %d markers in %d packets", frames, len(got))
	}
}
