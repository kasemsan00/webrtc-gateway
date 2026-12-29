package session

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

func TestQueueLateBridgeSavesRequestForActualSource(t *testing.T) {
	s, a := flowPair(t, "queue", true)
	sent := make(chan time.Time, 4)
	a.writeWebRTCRTCP = func(_ []rtcp.Packet) error { sent <- time.Now(); return nil }
	start := time.Now()
	s.NoteBridgeAnswer(a, start)
	a.noteQueueCameraIDR(start.Add(75 * time.Millisecond))
	select {
	case <-sent:
		t.Fatal("spent camera request on waiting clip")
	case <-time.After(431 * time.Millisecond):
	}
	if !a.reserveQueueCameraFeedback(time.Now()) {
		t.Fatal("released too early")
	}
	bridge := time.Now()
	s.NoteQueueSource("timestamp-jump", bridge)
	select {
	case at := <-sent:
		if at.Before(bridge) || at.Sub(bridge) >= queueCameraRetry {
			t.Fatal("late keyframe request", at.Sub(bridge))
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("missed source transition")
	}
	s.NoteFlowGate(true, time.Now())
	s.NoteFlowDelivery(time.Now())
	select {
	case <-sent:
		t.Fatal("unnecessary retry after first complete IDR")
	case <-time.After(queueCameraRetry + 25*time.Millisecond):
	}
}

func TestQueueLateBridgeWithoutVideoStillHasBoundedRecovery(t *testing.T) {
	s, a := flowPair(t, "queue", true)
	sent := make(chan time.Time, 4)
	a.writeWebRTCRTCP = func(_ []rtcp.Packet) error { sent <- time.Now(); return nil }
	start := time.Now()
	s.NoteBridgeAnswer(a, start)
	a.noteQueueCameraIDR(start)
	for i := 0; i < 2; i++ {
		select {
		case at := <-sent:
			if at.Sub(start) < queueBridgeDeadline-time.Millisecond {
				t.Fatal("fallback fired too early")
			}
			if i == 1 && at.Sub(start) < queueBridgeRescue-time.Millisecond {
				t.Fatal("spent reserved PLI before rescue deadline")
			}
		case <-time.After(queueBridgeRescue + 300*time.Millisecond):
			t.Fatal("unbounded camera wait")
		}
	}
	if a.reserveQueueCameraFeedback(start.Add(time.Second)) {
		t.Fatal("feedback remained reserved")
	}
}

func TestEarlyDirectFeedbackUsesOneReplayAndTracksTheFirstVisibleFrame(t *testing.T) {
	for _, tc := range []struct {
		name   string
		direct bool
		reason string
		age    int64
		ok     bool
	}{
		{"startup", true, "browser-pli", 55, true}, {"queue", false, "browser-pli", 55, false}, {"too soon", true, "browser-pli", 7, false},
		{"late", true, "browser-pli", 200, false}, {"manual", true, "ws-request_keyframe", 35, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, at := observedPair(t, tc.direct)
			b.LastKeyframe = time.Now().Add(-time.Duration(tc.age) * time.Millisecond)
			pkt := &rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 5, Timestamp: 123, Marker: true}, Payload: []byte{101, 5}}
			b.BindH264AUReplayRewriter(func(ps []*rtp.Packet) []*rtp.Packet { ps[0].Timestamp = 456; ps[0].SequenceNumber++; return ps })
			b.RememberSIPVideoIDR(NormalizedH264AccessUnit{IsIDR: true, ParameterSetsReady: true, Packets: []*rtp.Packet{pkt}}, true)
			b.NotePictureWritten(123, true, at, at)
			if b.RequestSIPVideoIDRReplay(tc.reason) != tc.ok {
				t.Fatal("bad startup decision")
			}
			if !tc.ok {
				return
			}
			ok, _ := b.WritePendingSIPVideoIDR(func(p []byte) (int, error) { return len(p), nil })
			if !ok || b.RequestSIPVideoIDRReplay("browser-pli") || b.RequestSIPVideoIDRReplay("ice-connected") {
				t.Fatal("unbounded replay")
			}
			p := b.RecordPlayout(true, nil, nil, at.Add(time.Second))
			if p == nil || len(p.RTP) != 2 || p.RTP[1] != 456 {
				t.Fatal("replay timestamp missing", p)
			}
			rx, decode, ord := uint32(31), uint32(8), uint32(1)
			b.RecordPlayout(true, &FrameReceipt{At: p.At, RTP: 456, Age: 1840, Elapsed: 980, Receive: &rx, Decode: &decode, Ordinal: &ord}, nil, at.Add(2*time.Second))
			v := a.queueSnapshot().Playout.Recipient
			if v.EarlyPLI == 0 || v.Presentation == nil || v.Presentation.Index != 1 || v.Presentation.Kind != "replay" || *v.Presentation.Decode != 8 || *v.Presentation.Receive != 31 || *v.Presentation.Ordinal != 1 {
				t.Fatal(v)
			}
		})
	}
}
func TestReceiptActionUsesOnlyAnsweringLegAndOneClientClock(t *testing.T) {
	for _, tc := range []struct {
		age           uint32
		accepting, ok bool
	}{
		{2100, true, true}, {2100, false, false}, {1880, true, false}, {50000, true, false},
	} {
		_, b, at := observedPair(t, true)
		leg := b.queueVideo.Load().leg
		if tc.accepting {
			leg.accept = at.UnixMilli()
		} else {
			leg.accept = 0
		}
		b.NotePictureWritten(111, true, at, at)
		p := b.RecordPlayout(true, nil, nil, at.Add(time.Second))
		if p == nil {
			t.Fatal("probe")
		}
		b.RecordPlayout(true, &FrameReceipt{At: p.At, RTP: 111, Age: 1880, Elapsed: 980, ActionAge: &tc.age}, nil, at.Add(2*time.Second))
		r := leg.firstPicture.Load().shown.Load()
		if r == nil || (r.Action != 0) != tc.ok {
			t.Fatal(tc, r)
		}
		if tc.ok && (r.ActionDelay != 220 || r.Action != at.UnixMilli()-110 || r.ActionError != 11) {
			t.Fatal(r)
		}
	}
}

func TestHandoffOnlySplitConfirmedCallbacks(t *testing.T) {
	n, skip, step, drops := uint32(5751), uint32(0), int16(1), uint64(0)
	g := &PromptGap{Audio: 1, Before: 127, SamePeer: true, SameSource: true, Marked: true, Step: &step, SocketDrops: &drops, Sender: &PromptSender{Packets: 127, After: 7}}
	p := &Presentation{At: 10328, Gap: &n, FromPrompt: true, Skipped: &skip}
	v := &QueueVideoSnapshot{Answer: 10000, WireGap: g, Playout: &PlayoutSnapshot{Caller: &LegSnapshot{Presentation: p}}}
	h := handoffObservation(v)
	if !h.Split || h.Before != 5423 || h.After != 328 || h.Evidence != "sender-pause" {
		t.Fatal(h)
	}
	v.Handoff = h
	vals := flowValues(v, false)
	if vals[flowBefore] != 5423 || vals[flowAfter] != 328 {
		t.Fatal(vals)
	}
	v.Playout.Recipient = &LegSnapshot{Presentation: &Presentation{Action: 9820, ActionError: 10}}
	p.Error = 9
	v.Handoff = handoffObservation(v)
	arr := flowValues(v, false)
	if g := v.Handoff.Action; g == nil || g.Before != 5243 || g.After != 508 || g.Error != 19 || arr[flowBeforeAction] != 5243 || arr[flowActionFrame] != 508 {
		t.Fatal("button gap", g)
	}
	skip = 1
	if handoffObservation(v).Split {
		t.Fatal("coalesced callback attributed")
	}
	skip = 0
	g.Sender = nil
	if handoffObservation(v).Evidence != "no-ingress" {
		t.Fatal("should not identify sender")
	}
	step = 4
	if handoffObservation(v).Evidence != "sequence-gap" {
		t.Fatal("missing packets")
	}
	drops = 1
	if handoffObservation(v).Evidence != "gateway-drop" {
		t.Fatal("local drops take precedence")
	}
	drops = 0
	g.SamePeer = false
	if handoffObservation(v).Evidence != "source-change" {
		t.Fatal("unrelated streams")
	}
}

func TestBridgeOpusVerifiedPayloadAndDirect(t *testing.T) {
	for _, direct := range []bool{false, true} {
		a, b, at := observedPair(t, direct)
		a.SetQueueAudioPacing(true)
		raw := make([]byte, 96)
		raw[0], raw[1] = 0x80, 107
		binary.BigEndian.PutUint32(raw[12:], 0xf8112200)
		b.notePairedAudio(raw)
		if a.ObserveLiveOpus(raw[12:24], at) {
			t.Fatal("short comfort noise")
		}
		if a.ObserveLiveOpus(raw[13:], at) {
			t.Fatal("different message")
		}
		if a.ObserveLiveOpus(raw[12:], at) == direct || a.ObserveLiveOpus(raw[12:], at) {
			t.Fatal("bad switch decision")
		}
		if direct {
			b.ObserveLiveOpus(raw[12:], at)
			b.NoteLiveAudioWritten()
		} else {
			a.NoteLiveAudioWritten()
		}
		v := a.queueSnapshot().Playout
		leg := v.Caller
		if direct {
			leg = v.Recipient
		}
		if leg.FirstAudio == 0 || leg.AudioWrite < leg.FirstAudio {
			t.Fatal(leg)
		}
	}
	a, b, at := observedPair(t, false)
	a.SetQueueAudioPacing(true)
	raw := make([]byte, 96)
	raw[0], raw[1] = 0x80, 111
	b.notePairedAudio(raw)
	if a.ObserveLiveOpus(raw[12:], at.Add(4*time.Second)) {
		t.Fatal("late match")
	}
}
func TestReceiverIntervalRequiresProgressEvidence(t *testing.T) {
	for _, c := range []struct {
		received, decoded, rendered, lost, local, sipLost int
		evidence                                          string
	}{
		{7, 0, 2, 2, 0, 0, ""}, {8, 0, 1, 0, 1, 0, ""},
		{8, 0, 0, 0, 0, 0, "decode-stall"}, {9, 2, 0, 0, 0, 0, "render-stall"}, {8, 0, 0, 2, 0, 0, "downlink-loss"}, {8, 0, 0, 0, 1, 0, "gateway-drop"}, {0, 0, 0, 0, 0, 1, "sip-loss"}, {0, 0, 0, 0, 0, 0, "no-ingress"}, {8, 2, 2, 0, 0, 0, ""}, {-1, 0, 0, 0, 0, 0, ""},
	} {
		_, b, at := observedPair(t, true)
		f := func(n int) *float64 { a := float64(10 + n); return &a }
		v := ClientVideo{Policy: "fixed2", Received: f(0), Decoded: f(0), Rendered: f(0), Lost: f(0)}
		b.RecordClientVideo(v, at)
		b.path.rx[1].totals[2] = uint64(c.sipLost)
		b.pacing.dropped.Store(uint64(c.local))
		v.Received, v.Decoded, v.Rendered, v.Lost = f(c.received), f(c.decoded), f(c.rendered), f(c.lost)
		if !b.RecordClientVideo(v, at.Add(time.Second)) {
			t.Fatal("sample rejected")
		}
		stall := b.queueSnapshot().Playout.Recipient.Stall
		if c.evidence == "" && stall != nil || c.evidence != "" && (stall == nil || stall.Evidence != c.evidence) {
			t.Fatal(c, stall)
		}
	}
}
func TestReceiverNativeDeliveryIsNotPresentation(t *testing.T) {
	a, b, at := observedPair(t, true)
	for _, platform := range []string{"android", "ios", "browser"} {
		if !b.RecordClientVideo(ClientVideo{Policy: "fixed5", Platform: platform}, at) {
			t.Fatal(platform)
		}
		at = at.Add(time.Second)
	}
	b.RecordRenderer("ios", &RendererSnapshot{Stage: "native-sink", First: 51, Frames: 5, Gap: 20})
	b.RecordRenderer("ios", &RendererSnapshot{Stage: "native-sink", First: 88, Frames: 2, Gap: 500})
	b.RecordRenderer("browser", &RendererSnapshot{Stage: "native-sink", First: 90, Frames: 500, Gap: 300})
	leg := a.queueSnapshot().Playout.Recipient
	if leg.Renderer == nil || leg.Renderer.First != 51 || leg.Presentation != nil {
		t.Fatal(leg)
	}
}
