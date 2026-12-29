package session

import (
	"context"
	"testing"
	"time"

	"github.com/pion/rtcp"
)

func flowPair(t *testing.T, dst string, camera bool) (*Session, *Session) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a := &Session{ID: "out", Direction: "outbound", From: "sip:caller@example.test", To: dst, State: StateActive, ctx: ctx}
	b := &Session{ID: "in", Direction: "inbound", From: "caller", To: "sip:callee@pbx.test", State: StateActive, ctx: ctx}
	a.WatchCallFlow(true, true, camera)
	a.NoteFlowPacket(100, time.Now().Add(-time.Second))
	if FindBridgedGatewayPeer([]*Session{a, b}, b) != a {
		t.Fatal("pair")
	}
	return a, b
}

func TestQueueDirectPeerNeverStartsPrompt(t *testing.T) {
	a, b := flowPair(t, "callee", true)
	a.NoteBridgeOffer(b)
	if !a.QueueDirectPeer() {
		t.Fatal("unprotected during ringing")
	}
	a.NoteBridgeAnswer(b, time.Now())
	if a.DetectQueuePrompt(false) || a.DetectQueuePrompt(true) || a.QueueWaiting() {
		t.Fatal("direct misclassified")
	}
	a.NoteQueueSource("ssrc", time.Now())
	for _, s := range []*Session{a, b} {
		if v := s.queueSnapshot(); v.State != "direct" || v.Agent != 0 || v.CameraRequests != 0 || v.Answer != 0 {
			t.Fatalf("%+v", v)
		}
	}
	a.ResetMediaState()
	if a.queueSnapshot() != nil {
		t.Fatal("old call state survived")
	}
}

func TestQueueLateOfferAndFinalSample(t *testing.T) {
	a, b := flowPair(t, "unlisted", false)
	a.NoteBridgeOffer(b)
	if v := a.queueSnapshot(); v.State != "waiting-video" || v.Evidence != "agent-offer" {
		t.Fatalf("late offer %+v", v)
	}
	a.NoteQueueSource("ssrc", time.Now())
	if a.queueSnapshot().State != "waiting-video" {
		t.Fatal("looped prompt was marked live while ringing")
	}
	a.bandwidth = &bandwidthStore{}
	a.path.tx[1].bytes.Store(110)
	now := time.Now()
	before := a.SamplePath(now, time.Second*5)
	a.NoteBridgeAnswer(b, now)
	a.NoteQueueSource("timestamp-jump", now.Add(time.Millisecond*30))
	a.NoteFlowGate(true, now.Add(time.Millisecond*80))
	a.NoteFlowDelivery(now.Add(time.Millisecond * 86))
	end := a.FinalPath(now.Add(time.Second))
	if before == nil || end == nil || end.QueueVideo.State != "agent-live" || end.QueueVideo.Delivered-end.QueueVideo.Ready != 6 ||
		a.FinalPath(now.Add(time.Second)) != nil {
		t.Fatal("missing or duplicated final transition")
	}
}
func TestQueuePeerSafetyAndHandover(t *testing.T) {
	a, b := flowPair(t, "another-destination", true)
	c := &Session{ID: "other", Direction: "inbound", From: "caller", State: StateActive}
	if FindBridgedGatewayPeer([]*Session{a, b, c}, a) != nil || FindBridgedGatewayPeer([]*Session{a, b, c}, b) != nil {
		t.Fatal("unsafe pairing")
	}
	sent := make(chan struct{}, 3)
	b.LastWebRTCPLISent = time.Now()
	b.writeWebRTCRTCP = func(p []rtcp.Packet) error {
		if len(p) != 1 {
			t.Error("feedback burst")
		}
		if _, ok := p[0].(*rtcp.PictureLossIndication); !ok {
			t.Error("expected a PLI")
		}
		sent <- struct{}{}
		return nil
	}
	a.NoteBridgeAnswer(b, time.Now())
	if a.queueSnapshot().State != "switching" || b.queueSnapshot().Waiting != 0 || !b.queueSnapshot().PeerView {
		t.Fatal("missing bridge state")
	}
	data := make([]byte, 80)
	data[0] = 0x41
	b.noteQueueCameraSlice(data)
	if !a.MatchesQueueCamera(data, time.Now()) || a.MatchesQueueCamera(data, time.Now().Add(time.Minute)) {
		t.Fatal("slice window")
	}
	data[20] = 1
	if a.MatchesQueueCamera(data, time.Now()) {
		t.Fatal("different payload")
	}
	data[0] = 0x67
	b.noteQueueCameraSlice(data)
	if a.MatchesQueueCamera(data, time.Now()) {
		t.Fatal("matched SPS")
	}
	a.NoteQueueSource("paired-camera", time.Now())
	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("camera not refreshed")
	}
	a.NoteFlowGate(false, time.Now())
	a.NoteFlowGate(true, time.Now())
	if a.queueSnapshot().State != "switching" {
		t.Fatal("IDR still being written")
	}
	a.NoteFlowDelivery(time.Now())
	a.NoteFlowPacket(32, time.Now())
	if v := a.queueSnapshot(); v.State != "agent-live" || v.SourceChange != "paired-camera" || v.Rejected != 1 || v.Live != 32 || v.Waiting != 100 {
		t.Fatalf("%+v", v)
	}
	if b.queueSnapshot().State != "agent-live" {
		t.Fatal("stale mirror")
	}
	select {
	case <-sent:
		t.Fatal("unnecessary second PLI")
	case <-time.After(290 * time.Millisecond):
	}
}
func TestQueueControlAndSignals(t *testing.T) {
	s := &Session{}
	s.WatchCallFlow(true, false, false)
	s.NoteSIPQueued()
	if !s.QueueWaiting() || s.queueSnapshot() != nil {
		t.Fatal("monitor opt-out changed detection")
	}
	s.QueueSignal()
	if !s.QueueSignalled() || s.QueueWaiting() {
		t.Fatal("explicit signal")
	}
	s.NoteQueueSource("switch-signal", time.Now())
	if s.QueueSignalled() || !s.QueueSourceChanged() {
		t.Fatal("signal consumed twice")
	}
	s.WatchCallFlow(true, true, false)
	s.NoteFlowPacket(30, time.Now())
	if s.queueSnapshot().State != "unknown" {
		t.Fatal("no evidence")
	}
	s.NoteFlowPacket(30, time.Now().Add(time.Second))
	if s.queueSnapshot().State != "direct" {
		t.Fatal("ordinary camera")
	}
}
func TestQueueVideoINFORequiresMatchingACK(t *testing.T) {
	for _, dir := range []string{"inbound", "outbound"} {
		s := &Session{State: StateRinging, Direction: dir, SIPCallID: "call-1"}
		now := time.Now()
		if s.TakeReadyVideoINFO("fir", now) != "" || s.TakeReadyVideoINFO("pli", now) != "" {
			t.Fatal("early INFO")
		}
		s.MarkVideoACK("another", "local", "remote")
		s.SetSIPDialogState("local", "remote", "sip:local@example.test", "example.test", 5060, 1, nil)
		s.SetState(StateActive)
		if s.TakeReadyVideoINFO("", now) != "" {
			t.Fatal("no ACK")
		}
		if dir == "inbound" {
			s.MarkVideoACK("call-1", "wrong", "remote")
			if s.TakeReadyVideoINFO("", now) != "" {
				t.Fatal("wrong dialog")
			}
		}
		s.MarkVideoACK("call-1", "local", "remote")
		if s.TakeReadyVideoINFO("", now) != "pli" || s.TakeReadyVideoINFO("", now) != "" || s.TakeReadyVideoINFO("fir", now) != "" {
			t.Fatal("coalescing")
		}
		if s.TakeReadyVideoINFO("fir", now.Add(time.Second)) != "fir" {
			t.Fatal("in-dialog INFO")
		}
		s.SetState(StateEnded)
		if s.TakeReadyVideoINFO("fir", now.Add(2*time.Second)) != "" {
			t.Fatal("late INFO")
		}
	}
}
func TestQueueVideoINFOAckArrivesBeforeState(t *testing.T) {
	s := &Session{State: StateIncoming, Direction: "inbound", SIPCallID: "id"}
	s.MarkVideoACK("id", "a", "b")
	if s.TakeReadyVideoINFO("fir", time.Now()) != "" {
		t.Fatal("premature")
	}
	s.SetSIPDialogState("a", "b", "sip:agent@example.test", "example.test", 5060, 1, nil)
	s.SetState(StateActive)
	if s.TakeReadyVideoINFO("", time.Now()) != "fir" {
		t.Fatal("lost early ACK")
	}
	s.ResetMediaState()
	if s.TakeReadyVideoINFO("fir", time.Now()) != "" {
		t.Fatal("reused ACK")
	}
}

func TestQueueIDRFragmentRepair(t *testing.T) {
	fragments := fuaIDR(paddedNAL(0x65, 3000), 1000)
	for _, tc := range []struct {
		name  string
		order []int
		want  int
	}{
		{"normal", []int{0, 1, 2}, 3}, {"late-start", []int{1, 0, 2}, 3}, {"duplicate", []int{0, 1, 1, 2}, 3},
		{"missing-start", []int{1, 2}, 0}, {"missing-middle", []int{0, 2}, 0}, {"missing-end", []int{0, 1}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var packets [][]byte
			for _, i := range tc.order {
				packets = append(packets, mode0SlicePacket(uint16(65535+i), 90000, i == 2, fragments[i]))
			}
			packets = append(packets, mode0SlicePacket(3, 93000, true, paddedNAL(0x41, 120)))
			q := &queueTrace{}
			q.answer.Store(time.Now().UnixMilli())
			got, _ := forwardUplinkVideoForTest(t, packets, nil, func(s *Session) {
				s.queueVideo.Store(&queueTrace{peerView: q})
				s.State = StateActive
				s.SetSIPVideoPacketizationMode(1)
				s.LastUplinkKeyframe = time.Now()
			})
			idr, sps, pps := countWireIDRs(got)
			if idr != tc.want || (tc.want > 0 && (sps == 0 || pps == 0)) || (tc.want == 0 && q.dropped.Load() == 0) {
				t.Fatalf("idr=%d sps=%d pps=%d dropped=%d", idr, sps, pps, q.dropped.Load())
			}
		})
	}
}
