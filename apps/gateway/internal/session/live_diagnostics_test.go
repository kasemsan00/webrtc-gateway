package session

import (
	"encoding/binary"
	"testing"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/config"
)

func buildMinimalRTP(seq uint16, ts uint32, marker bool, payloadLen int) []byte {
	pkt := make([]byte, 12+payloadLen)
	pkt[0] = 0x80 // V=2
	if marker {
		pkt[1] = 0x80 | 96
	} else {
		pkt[1] = 96
	}
	binary.BigEndian.PutUint16(pkt[2:4], seq)
	binary.BigEndian.PutUint32(pkt[4:8], ts)
	binary.BigEndian.PutUint32(pkt[8:12], 0x12345678)
	return pkt
}

func TestLiveDiagnosticsTracksMediaSPSAndRTCP(t *testing.T) {
	cfg := &config.Config{}
	turnCfg := config.TURNConfig{Server: "turn:turn.example.com:3478"}
	sess, err := NewIncomingSession("diag-1", cfg, turnCfg)
	if err != nil {
		t.Fatalf("NewIncomingSession: %v", err)
	}
	sess.SetCallInfo("outbound", "00025", "9999", "sip-call-1")
	sess.SetMediaCodec("audio", "audio/opus")
	sess.SetMediaCodec("video", "video/H264")
	sess.mu.Lock()
	sess.SIPCachedSPS = buildBaselineSPS(66, 0xe0, 30, 640, 480, 0)
	sess.CachedSPS = buildBaselineSPS(66, 0xe0, 31, 1280, 720, 0)
	sess.RTPPort = 10004
	sess.VideoRTPPort = 10006
	sess.AudioRTCPPort = 10005
	sess.VideoRTCPPort = 10007
	sess.mu.Unlock()

	// Record SIP -> WebRTC video packets (seq 10, 12 -> 1 lost, 2 frames via marker)
	sess.noteVideoInRawRTP(buildMinimalRTP(10, 9000, true, 500))
	sess.noteVideoInRawRTP(buildMinimalRTP(12, 12000, true, 600))
	sess.noteAudioInRawRTP(120)

	// Record WebRTC -> SIP video & audio packets
	sess.noteUplinkRTP("video", 400, false, 1, 9000)
	sess.noteUplinkRTP("video", 450, true, 2, 9000)
	sess.noteUplinkRTP("audio", 100, false, 1, 960)

	snap := sess.LiveDiagnostics()
	if snap.SessionID != "diag-1" || snap.To != "9999" || snap.Direction != "outbound" {
		t.Fatalf("unexpected session metadata: %+v", snap)
	}
	if snap.VideoIn.Packets != 2 || snap.VideoIn.Frames != 2 || snap.VideoIn.Lost != 1 {
		t.Fatalf("unexpected VideoIn counters: %+v", snap.VideoIn)
	}
	if snap.VideoIn.Width != 640 || snap.VideoIn.Height != 480 {
		t.Fatalf("expected VideoIn 640x480, got %dx%d", snap.VideoIn.Width, snap.VideoIn.Height)
	}
	if snap.VideoOut.Packets != 2 || snap.VideoOut.Frames != 1 {
		t.Fatalf("unexpected VideoOut counters: %+v", snap.VideoOut)
	}
	if snap.VideoOut.Width != 1280 || snap.VideoOut.Height != 720 {
		t.Fatalf("expected VideoOut 1280x720, got %dx%d", snap.VideoOut.Width, snap.VideoOut.Height)
	}
	if snap.AudioIn.Packets != 1 || snap.AudioOut.Packets != 1 {
		t.Fatalf("unexpected audio counters: in=%+v out=%+v", snap.AudioIn, snap.AudioOut)
	}
	if !snap.Transport.TURNConfigured || snap.Transport.RTPAudioPort != 10004 || snap.Transport.RTPVideoPort != 10006 {
		t.Fatalf("unexpected transport metadata: %+v", snap.Transport)
	}

	// Browser & SIP RTCP ReceiverReport should override sequence-gap estimates.
	sess.NoteBrowserVideoReceiverReport(&rtcp.ReceiverReport{
		Reports: []rtcp.ReceptionReport{{TotalLost: 7, Jitter: 450}}, // 450 / 90 = 5.0 ms
	})
	sess.NoteSIPVideoReceiverReport(&rtcp.ReceiverReport{
		Reports: []rtcp.ReceptionReport{{TotalLost: 3, Jitter: 90}}, // 90 / 90 = 1.0 ms
	})
	snap2 := sess.LiveDiagnostics()
	if snap2.VideoIn.Lost != 7 || snap2.VideoIn.JitterMs != 5 {
		t.Fatalf("expected RTCP RR VideoIn lost=7 jitter=5ms, got %+v", snap2.VideoIn)
	}
	if snap2.VideoOut.Lost != 3 || snap2.VideoOut.JitterMs != 1 {
		t.Fatalf("expected RTCP RR VideoOut lost=3 jitter=1ms, got %+v", snap2.VideoOut)
	}
}

func TestPopulateICETransportDiagnostics(t *testing.T) {
	report := webrtc.StatsReport{
		"pair-1": webrtc.ICECandidatePairStats{
			ID:                   "pair-1",
			Nominated:            true,
			LocalCandidateID:     "loc-1",
			RemoteCandidateID:    "rem-1",
			CurrentRoundTripTime: 0.0245,
		},
		"loc-1": webrtc.ICECandidateStats{
			ID:            "loc-1",
			CandidateType: webrtc.ICECandidateTypePrflx,
			Protocol:      "udp",
		},
		"rem-1": webrtc.ICECandidateStats{
			ID:            "rem-1",
			CandidateType: webrtc.ICECandidateTypeRelay,
			Protocol:      "udp",
		},
	}
	var dst LiveTransportDiagnostics
	populateICETransportDiagnostics(&dst, report)
	if dst.Route != "relay" {
		t.Fatalf("expected route=relay, got %q", dst.Route)
	}
	if dst.LocalCandidateType != "prflx" || dst.RemoteCandidateType != "relay" {
		t.Fatalf("unexpected candidate types: %+v", dst)
	}
	if dst.RTTMs == nil || *dst.RTTMs != 24.5 {
		t.Fatalf("expected RTTMs=24.5, got %v", dst.RTTMs)
	}
}
