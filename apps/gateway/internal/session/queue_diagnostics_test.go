package session

import (
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"

	"github.com/pion/rtcp"
)

func TestQueueAudioTimingSummary(t *testing.T) {
	s := &Session{}
	s.WatchCallFlow(true, true, false)
	if s.NewQueueAudioTiming() != nil {
		t.Fatal("disabled path")
	}
	s.bandwidth = &bandwidthStore{}
	meter := s.NewQueueAudioTiming()
	start := time.Now()
	s.DetectQueuePrompt(false)
	for i, ms := range []int{0, 20, 109, 110, 111} {
		seq := uint16(65534 + i)
		ts := uint32(0xfffff900 + int([]int{0, 960, 5232, 5280, 5328}[i]))
		meter.Input(start.Add(time.Duration(ms)*time.Millisecond), seq, ts, 1)
		b := []byte{128, 111, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}
		binary.BigEndian.PutUint16(b[2:], seq)
		binary.BigEndian.PutUint32(b[4:], uint32(960*i))
		meter.Output(start.Add(time.Duration(80+20*i)*time.Millisecond), b)
	}
	meter.Buffer(80*time.Millisecond, 4)
	meter.Buffer(0, 7)
	v := s.queueSnapshot().AudioTiming
	if v.In.Packets != 5 || v.In.PeakGap != 89 || v.In.GapAt != 109 || v.In.PeakStep != 89 || v.In.Fast != 2 || v.In.Gaps != 1 ||
		v.Out.PeakGap != 20 || v.Out.PeakStep != 20 || v.Out.Gaps != 0 || v.Out.First-v.In.First != 80 || v.Lead != 80 || v.Peak != 7 {
		t.Fatalf("%+v", v)
	}
	meter.Input(start.Add(time.Second), 10, 1, 1)
	meter.Input(start.Add(2*time.Second), 11, 1000, 2)
	if s.queueSnapshot().AudioTiming.In.PeakGap != 89 {
		t.Fatal("sequence loss or source change counted as timing gap")
	}
	s.NoteQueueSource("ssrc", start.Add(3*time.Second))
	if meter.Finished(start.Add(3200*time.Millisecond)) || !meter.Finished(start.Add(3600*time.Millisecond)) {
		t.Fatal("transition boundary")
	}
	s.WatchCallFlow(true, false, true)
	if s.NewQueueAudioTiming() != nil || s.queueSnapshot() != nil {
		t.Fatal("monitor off")
	}
}

func TestQueuePromptSIPAndPlayoutAreDistinct(t *testing.T) {
	s, _ := flowPair(t, "queue", false)
	t0 := time.UnixMilli(s.flow().first.Load())
	s.DetectQueuePrompt(false)
	s.NoteFlowVideo(101, t0.Add(time.Millisecond*50), true)
	s.NoteFlowVideo(99, t0.Add(time.Millisecond*40), false)
	s.NoteFlowFrame(t0.Add(time.Second))
	s.NoteQueueSource("paired-camera", t0.Add(time.Second*4))
	s.NoteFlowVideo(999, t0.Add(time.Second*4), true)
	v := s.queueSnapshot()
	if v.PromptPackets != 3 || v.PromptMarkers != 1 || v.PromptLongestGap != 50 || v.LastPromptRTP-v.First != 50 ||
		v.LastPrompt-v.First != 1000 || v.Waiting != 300 || v.Live != 999 {
		t.Fatalf("%+v", v)
	}
}

func TestQueueCameraReserveAndRelease(t *testing.T) {
	s, a := flowPair(t, "queue", true)
	sent := make(chan struct{}, 5)
	a.writeWebRTCRTCP = func(p []rtcp.Packet) error { sent <- struct{}{}; return nil }
	now := time.Now()
	s.NoteBridgeAnswer(a, now)
	a.noteQueueCameraIDR(now)
	// The FIR helper returns authorization, not the write result.
	a.SendBrowserPLIImmediate("startup")
	a.sendWebRTCFeedback("fir", nil)
	if len(sent) != 0 || !a.LastWebRTCPLISent.IsZero() || !a.LastWebRTCFIRSent.IsZero() {
		t.Fatal("requested before bridge")
	}
	if v := s.queueSnapshot(); v.DeferredRequests != 2 || v.FirstRequest != 0 || v.FirstCameraIDR != now.UnixMilli() || v.NextCameraIDR != 0 {
		t.Fatalf("%+v", v)
	}
	if a.reserveQueueCameraFeedback(now.Add(time.Second)) {
		t.Fatal("sticky feedback gate")
	}
	s.NoteQueueSource("paired-camera", now)
	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("no request on readiness")
	}
	a.noteQueueCameraIDR(now.Add(time.Millisecond * 40))
	s.NoteFlowGate(true, now.Add(time.Millisecond*41))
	s.NoteFlowDelivery(now.Add(time.Millisecond * 42))
	if a.reserveQueueCameraFeedback(now.Add(time.Millisecond * 43)) {
		t.Fatal("continued after delivery")
	}
	if v := s.queueSnapshot(); v.NextCameraIDR != now.UnixMilli()+40 {
		t.Fatal("missing post-source IDR")
	}
}

func TestQueueCameraFallbackIsBounded(t *testing.T) {
	s, a := flowPair(t, "queue", true)
	sent := make(chan time.Time, 4)
	a.writeWebRTCRTCP = func(p []rtcp.Packet) error { sent <- time.Now(); return nil }
	now := time.Now()
	s.NoteBridgeAnswer(a, now)
	for i := 0; i < 2; i++ {
		select {
		case at := <-sent:
			if at.Sub(now) < queueCameraFallback {
				t.Fatal("early fallback")
			}
		case <-time.After(time.Second):
			t.Fatal("missing fallback")
		}
	}
	select {
	case <-sent:
		t.Fatal("extra requests")
	case <-time.After(180 * time.Millisecond):
	}
	if v := s.queueSnapshot(); v.CameraRequests != 2 || v.FirstRequest < v.Answer || v.FirstRequest == 0 {
		t.Fatalf("%+v", v)
	}
}

func TestQueueNoDeferralForDirectOrDisabled(t *testing.T) {
	for _, camera := range []bool{true, false} {
		dst := "queue"
		if camera {
			dst = "callee"
		}
		s, a := flowPair(t, dst, camera)
		called := false
		a.writeWebRTCRTCP = func(p []rtcp.Packet) error { called = true; return nil }
		s.NoteBridgeAnswer(a, time.Now())
		if !a.SendBrowserPLIImmediate("startup") || !called {
			t.Fatal("ordinary feedback suppressed")
		}
	}
}

func TestQueueDirectCameraRefreshTiming(t *testing.T) {
	s, peer := flowPair(t, "callee", true)
	s.NoteBridgeOffer(peer)
	s.State = StateRinging
	s.mediaForwardReady = true
	s.CachedSPS = []byte{0x67, 1, 2}
	s.CachedPPS = []byte{0x68, 1, 2}
	calls := 0
	s.writeWebRTCRTCP = func([]rtcp.Packet) error { calls++; return nil }
	if s.SendBrowserPLIImmediate("startup") || calls != 0 || !s.LastWebRTCPLISent.IsZero() || s.queueSnapshot().DeferredRequests != 1 {
		t.Fatal("pre-answer refresh used up the direct camera")
	}
	if s.firstDirectPicturePending(time.Now()) {
		t.Fatal("unanswered")
	}
	ready := time.Now()
	s.bridgedPeerAnsweredAt = ready
	s.AsteriskVideoAddr = &net.UDPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 27000}
	if !s.SendBrowserPLIImmediate("sip-video-dest-ready") || calls != 1 {
		t.Fatal("early SDP target suppressed")
	}
	if !s.firstDirectPicturePending(ready.Add(30*time.Millisecond)) || s.firstDirectPicturePending(ready.Add(time.Second)) {
		t.Fatal("bad direct retry window")
	}
	s.LastUplinkKeyframe = ready
	if s.firstDirectPicturePending(ready.Add(30 * time.Millisecond)) {
		t.Fatal("unnecessary retry after IDR")
	}
}

func TestQueueDirectFeedbackExceptions(t *testing.T) {
	for _, tc := range []string{"unpaired", "priming", "queue", "previous-target", "off", "vp8", "active"} {
		t.Run(tc, func(t *testing.T) {
			s, peer := flowPair(t, "callee", tc != "off")
			s.State = StateConnecting
			s.mediaForwardReady = true
			s.CachedSPS = []byte{0x67, 1, 2}
			s.CachedPPS = []byte{0x68, 1, 2}
			if tc == "queue" {
				s.DetectQueuePrompt(false)
			} else if tc != "unpaired" {
				s.NoteBridgeOffer(peer)
			}
			switch tc {
			case "priming":
				s.CachedSPS = nil
			case "previous-target":
				s.sipVideoDestReadyAt = time.Now()
			case "vp8":
				s.SIPVideoCodec = VideoCodecVP8
			case "active":
				s.State = StateActive
			}
			s.writeWebRTCRTCP = func([]rtcp.Packet) error { return nil }
			if !s.SendBrowserPLIImmediate("test") || s.firstDirectPicturePending(time.Now()) {
				t.Fatal("wrongly changed feedback")
			}
		})
	}
}

func TestQueueIDRLateRTXAndParameters(t *testing.T) {
	fragments := fuaIDR(paddedNAL(0x65, 3000), 1000)
	pkt := func(i int) []byte { return mode0SlicePacket(uint16(65535+i), 90000, i == 2, fragments[i]) }
	params := mode0SlicePacket(65534, 90000, false, []byte{24, 0, 2, 0x67, 1, 0, 2, 0x68, 2})
	if onlyParameterSets([]byte{24, 0, 2, 0x65, 2}) || onlyParameterSets([]byte{24, 0, 2, 0x67}) || onlyParameterSets([]byte{24, 0, 2, 0x67, 1, 0}) {
		t.Fatal("unsafe parameter set")
	}
	end := mode0SlicePacket(2, 93000, true, paddedNAL(0x41, 120))
	for _, ordinary := range []bool{false, true} {
		s := &Session{State: StateActive, bandwidth: &bandwidthStore{}}
		s.WatchCallFlow(true, true, false)
		q := s.flow()
		packets := [][]byte{pkt(1), params, pkt(0), pkt(2), pkt(1), pkt(2), end}
		order := []uint16{65534, 65535, 0, 1, 2}
		if !ordinary {
			q.answer.Store(time.Now().UnixMilli())
			s.queueVideo.Store(&queueTrace{peerView: q})
		} else {
			q.evidence.Store(flowDirect)
			order = []uint16{0, 65534, 65535, 1, 2}
		}
		r := &queueIDRReader{rtpByteReader: &sliceReader{packets: packets}, sess: s}
		b := make([]byte, 2048)
		for _, want := range order {
			n, err := r.Read(b)
			if err != nil || n < 12 || binary.BigEndian.Uint16(b[2:]) != want {
				t.Fatal("bad order", want, err)
			}
		}
		if _, err := r.Read(b); err != io.EOF {
			t.Fatal("duplicate survived", err)
		}
		if !ordinary && (q.dropped.Load() != 0 || q.duplicates.Load() != 2 || q.reordered.Load() != 1) {
			t.Fatalf("drop=%d duplicate=%d reorder=%d", q.dropped.Load(), q.duplicates.Load(), q.reordered.Load())
		}
		if got := s.LivePath(time.Now(), time.Second); got == nil || got.RX[3][1] != uint64(len(packets)) {
			t.Fatal("wire counters lost duplicates")
		}
		next := mode0SlicePacket(2, 96000, true, paddedNAL(0x41, 120))
		if r.duplicate(r.view, next, time.Now()) || !r.duplicate(r.view, next, time.Now()) || r.duplicate(r.view, next, time.Now().Add(3*time.Second)) {
			t.Fatal("timestamp reuse or TTL")
		}
	}
}
