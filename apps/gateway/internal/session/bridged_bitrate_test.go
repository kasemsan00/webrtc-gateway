package session

import (
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"webrtc-sip-gateway/internal/config"
)

func TestVideoRepairStorm(t *testing.T) {
	for _, tc := range []struct{ original, limit int }{{1000, 15000}, {10000, 50000}} {
		var b repairBudget
		start := time.Unix(1, 0)
		used := 0
		for i := 0; i < 100; i++ {
			now := start.Add(time.Duration(i) * 10 * time.Millisecond)
			for j := 0; j < tc.original/1000; j++ {
				r := b.record(1000, now)
				for repeat := 0; repeat < 50; repeat++ {
					if b.allow(&r, 1000, now) {
						used += 1002
					}
				}
			}
		}
		if used > repairBurst+tc.limit || used < tc.limit || b.limited == 0 {
			t.Fatalf("original=%d repaired=%d limited=%d", tc.original*100, used, b.limited)
		}
		t.Logf("one second original=%d repaired=%d limited=%d", tc.original*100, used, b.limited)
	}
}

func TestRepairAgeRetryAndMiss(t *testing.T) {
	s := &Session{}
	s.initVideoRTPHistory()
	s.CacheVideoRTPPacket(65535, make([]byte, 1000))
	start := s.videoRetries[1023].stored
	for _, ms := range []int{0, 10, 60, 140} {
		data, miss := s.reserveRepair(65535, start.Add(time.Duration(ms)*time.Millisecond))
		if miss || (data != nil) != (ms == 0 || ms == 60) {
			t.Fatalf("retry at %d ms miss=%v data=%d", ms, miss, len(data))
		}
	}
	if s.videoNACKBytes != 1000 {
		t.Fatal("repeat counted as new loss")
	}
	s.CacheVideoRTPPacket(1023, []byte{1})
	if _, miss := s.reserveRepair(65535, start); !miss {
		t.Fatal("overwritten slot should miss")
	}
	if data, miss := s.reserveRepair(1023, s.videoRetries[1023].stored.Add(time.Second)); data != nil || miss {
		t.Fatal("expired packet must stay suppressed")
	}
}

func TestDownlinkAdaptation(t *testing.T) {
	const minVideoRate = 240_000
	const reportTimeout = 6 * time.Second
	var c downlinkController
	v := videoSample{at: time.Unix(10, 0), source: 1, receiver: 2, agent: "A"}
	tick := func(loss uint8, nacked uint64) int {
		v.at = v.at.Add(time.Second)
		v.bytes += 400000
		v.nacked += nacked
		p := DefaultBandwidth()
		p.MinKbps = minVideoRate / 1000
		stats, _ := c.update(v, loss, p)
		return stats.Target * 1000
	}
	if tick(200, 0) != 0 || tick(16, 0) != 0 || tick(0, 0) != 0 {
		t.Fatal("transient loss triggered cap")
	}
	if got := tick(0, 300000); got != 960000 {
		t.Fatalf("NACK pressure target=%d", got)
	}
	for i := 0; i < 9; i++ {
		tick(200, 0)
	}
	if c.target != minVideoRate {
		t.Fatalf("floor=%d", c.target)
	}
	if tick(0, 0) != minVideoRate || tick(0, 0) != minVideoRate || tick(0, 0) <= minVideoRate {
		t.Fatal("recovery hysteresis")
	}
	for i := 0; i < 25; i++ {
		if tick(0, 0) == releaseVideoRate {
			break
		}
	}
	if c.target != 0 {
		t.Fatal("did not release")
	}
	tick(180, 0)
	v.agent = "B"
	if tick(180, 0) != 0 {
		t.Fatal("carried cap to another agent")
	}
	tick(180, 0)
	v.at = v.at.Add(reportTimeout)
	if tick(180, 0) != 0 {
		t.Fatal("stale cap")
	}
}

func TestBitratePeerRequiresUniqueActiveCall(t *testing.T) {
	caller := &Session{ID: "c", Direction: "outbound", From: "90002", State: StateActive, WebRTCTWCCEnabled: true}
	agent := &Session{ID: "a", Direction: "inbound", From: "90002", State: StateActive, WebRTCTWCCEnabled: true}
	list := []*Session{caller, agent}
	caller.listBridgeSessions = func() []*Session { return list }
	if caller.bitratePeer() != agent {
		t.Fatal("missing bridge")
	}
	list = append(list, &Session{ID: "other", Direction: "outbound", From: "90002", State: StateActive})
	if caller.bitratePeer() != nil {
		t.Fatal("ambiguous bridge")
	}
	list = list[:2]
	agent.State = StateEnded
	if caller.bitratePeer() != nil {
		t.Fatal("ended bridge")
	}
}

// Verify the wire path on two independent SRTP connections. The RR names
// the client-facing sender. The REMB must name the agent camera instead.
func TestBridgedBitrateLoopback(t *testing.T) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, agentPC, camera, source := connectLocalMedia(t, nil)
	_, clientPC, egress, video := connectLocalMedia(t, nil)
	ready := make(chan struct{})
	agentPC.OnTrack(func(_ *webrtc.TrackRemote, _ *webrtc.RTPReceiver) { close(ready) })
	check(source.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 1, Timestamp: 9000, Marker: true}, Payload: []byte{0x65, 1, 2}}))
	select {
	case <-ready:
	case <-time.After(3 * time.Second):
		t.Fatal("no camera track")
	}
	agent := &Session{ID: "a", PeerConnection: agentPC, Direction: "inbound", State: StateActive, From: "90002", WebRTCTWCCEnabled: true}
	client := &Session{ID: "c", VideoTrack: video, Direction: "outbound", State: StateActive, From: "90002", RemoteVideoSSRC: 42, RTPBufferSize: 1500, WebRTCTWCCEnabled: true}
	client.listBridgeSessions = func() []*Session { return []*Session{client, agent} }
	ssrc := uint32(egress.GetParameters().Encodings[0].SSRC)
	client.downlinkRate.previous = videoSample{at: time.Now().Add(-time.Second), source: 42, receiver: ssrc, agent: "a"}
	client.videoOriginalBytes = 250000
	go client.readVideoSenderRTCP(egress)
	check(clientPC.WriteRTCP([]rtcp.Packet{&rtcp.ReceiverReport{SSRC: 100, Reports: []rtcp.ReceptionReport{{SSRC: ssrc, FractionLost: 180}}}}))
	check(camera.SetReadDeadline(time.Now().Add(3 * time.Second)))
	for {
		packets, _, err := camera.ReadRTCP()
		check(err)
		for _, pkt := range packets {
			if cap, ok := pkt.(*rtcp.ReceiverEstimatedMaximumBitrate); ok {
				if len(cap.SSRCs) != 1 || cap.SSRCs[0] != uint32(camera.GetParameters().Encodings[0].SSRC) || cap.Bitrate < 140000 || cap.Bitrate > 1200000 {
					t.Fatalf("incorrect feedback %v", cap)
				}
				return
			}
		}
	}
}

func connectLocalMedia(t *testing.T, delivery *downlinkTWCC) (*webrtc.PeerConnection, *webrtc.PeerConnection, *webrtc.RTPSender, *webrtc.TrackLocalStaticRTP) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	api, err := newGatewayWebRTCAPIWithMux(true, "abr", config.WebRTCICEConfig{}, nil, delivery)
	check(err)
	tx, err := api.NewPeerConnection(webrtc.Configuration{})
	check(err)
	t.Cleanup(func() { tx.Close() })
	rx := newLoopbackPeerConnection(t)
	t.Cleanup(func() { rx.Close() })
	connected := watchLoopbackConnected(tx, rx)
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "camera", "test")
	check(err)
	sender, err := tx.AddTrack(track)
	check(err)
	offer, err := tx.CreateOffer(nil)
	check(err)
	gather := webrtc.GatheringCompletePromise(tx)
	check(tx.SetLocalDescription(offer))
	<-gather
	check(rx.SetRemoteDescription(*tx.LocalDescription()))
	answer, err := rx.CreateAnswer(nil)
	check(err)
	gather = webrtc.GatheringCompletePromise(rx)
	check(rx.SetLocalDescription(answer))
	<-gather
	check(tx.SetRemoteDescription(*rx.LocalDescription()))
	connected(t)
	return tx, rx, sender, track
}

func TestLocalTransportFeedback(t *testing.T) {
	d := &downlinkTWCC{}
	_, rx, sender, track := connectLocalMedia(t, d)
	go func() {
		for {
			if _, _, err := sender.ReadRTCP(); err != nil {
				return
			}
		}
	}()
	rx.OnTrack(func(r *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			if _, _, err := r.ReadRTP(); err != nil {
				return
			}
		}
	})
	for i := 1; i < 180; i++ {
		if err := track.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: uint16(i), Timestamp: uint32(i * 900), Marker: true}, Payload: append([]byte{0x61}, make([]byte, 900)...)}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
		if m := d.sample(time.Now()); m.bps > 0 {
			t.Logf("SRTP delivered=%d loss=%d", m.bps, m.loss)
			return
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	t.Fatalf("no TWCC feedback after %d stamped packets", d.sequence)
}
