package session

import (
	"math"
	"testing"
	"time"
)

func TestEarlyDirectStaleReferenceIsNotReplayedIntoLiveVideo(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		direct, connected, delivered bool
		generation                   int
		advance                      bool
	}{
		{"active direct", true, true, true, 0, true},
		{"pre-dtls", true, false, true, 0, false},
		{"queue", false, true, true, 0, false},
		{"undelivered", true, true, false, 0, false},
		{"renegotiation", true, true, true, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, s, at := observedPair(t, tc.direct)
			if tc.connected {
				s.insights.connected.Store(at.Add(-time.Second).UnixMilli())
			}
			s.SwitchGeneration = tc.generation
			idr := testIDRAccessUnit(tc.generation, 5441670)
			idr.ParameterSetsReady = true
			s.LastKeyframe = at.Add(-30 * time.Millisecond)
			s.RememberSIPVideoIDR(idr, tc.delivered)
			s.NotePictureWritten(5441670, true, at, at)
			s.NotePictureWritten(5441670, false, at, at)
			if actual := s.RequestSIPVideoIDRReplay("ice-startup-retry"); actual == tc.advance {
				t.Fatal("wrong startup replay", actual)
			}
			// An immediate ICE/DTLS transition can still queue a replay,
			// but a subsequent write must supersede it on the Direct leg.
			if !s.RequestSIPVideoIDRReplay("ice-connected") {
				t.Fatal("lost early recovery")
			}
			s.NotePictureWritten(5447250, false, at, at.Add(time.Millisecond*10))
			if s.HasPendingSIPVideoIDRWrite() == tc.advance {
				t.Fatal("bad replay after delta")
			}
			if tc.advance {
				if s.RequestSIPVideoIDRReplay("browser-pli") || s.RequestSIPVideoIDRReplay("ice-startup-retry") {
					t.Fatal("replayed obsolete IDR")
				}
				if ok, _ := s.WritePendingSIPVideoIDR(func(b []byte) (int, error) { t.Fatal("obsolete write"); return len(b), nil }); ok {
					t.Fatal("obsolete replay")
				}
				fresh := testIDRAccessUnit(0, 5535180)
				fresh.ParameterSetsReady = true
				s.RememberSIPVideoIDR(fresh, true)
				if !s.RequestSIPVideoIDRReplay("ice-connected") {
					t.Fatal("permanently blocked")
				}
			}
		})
	}
}

func TestLiveFramesRequireChallengeAndConsecutiveIntervals(t *testing.T) {
	s, b, at := observedPair(t, true)
	b.NotePictureWritten(172, true, at, at)
	probe := b.RecordPlayout(true, nil, nil, at.Add(time.Second))
	now := at.Add(2 * time.Second)
	sample := LiveFrames{At: probe.At, Intervals: 22, MaxGap: 267, Gaps: 1, Excluded: 3}
	b.RecordLiveFrames(&sample, now)
	if b.queueSnapshot().Playout.Recipient.Live != nil {
		t.Fatal("unverified first frame")
	}
	b.RecordPlayout(true, &FrameReceipt{At: probe.At, Age: 1750, Elapsed: 980, RTP: 172, Width: 1280, Height: 720}, nil, now)
	for _, bad := range []LiveFrames{
		{At: probe.At + 1, Intervals: 2, MaxGap: 270, Gaps: 1},
		{At: probe.At, MaxGap: 244},
		{At: probe.At, Intervals: 10, MaxGap: 250},
		{At: probe.At, Intervals: 10, MaxGap: 249, Gaps: 1},
		{At: probe.At, Intervals: 10, MaxGap: 266, Gaps: 9},
		{At: probe.At, Intervals: 3, MaxGap: 4000, Gaps: 1},
		{At: probe.At, Intervals: 111111, MaxGap: 50},
	} {
		b.RecordLiveFrames(&bad, now)
	}
	if b.queueSnapshot().Playout.Recipient.Live != nil {
		t.Fatal("accepted impossible callbacks")
	}
	b.RecordLiveFrames(&sample, now)
	sample.MaxGap = 299
	b.RecordLiveFrames(&sample, now)
	sample.Intervals = 9
	b.RecordLiveFrames(&sample, now)
	v := s.queueSnapshot()
	r := v.Playout.Recipient
	if r.Presentation.Width != 1280 || r.Presentation.Height != 720 || r.Live == nil || r.Live.MaxGap != 267 || r.Live.Intervals != 22 || r.Live.Excluded != 3 || flowValues(v, true)[flowLiveGap] != 267 {
		t.Fatalf("unexpected sample %+v", r)
	}
	if flowValues(v, false)[flowLiveGap] != -1 {
		t.Fatal("combined directions")
	}
}
func TestQueueRTPWaitSpansConfirmedAnswer(t *testing.T) {
	zero := uint64(0)
	step := int16(1)
	g := &PromptGap{Start: 500, End: 6750, SameSource: true, SamePeer: true, Step: &step, Marked: true, SocketDrops: &zero, Audio: 310, Before: 27, Sender: &PromptSender{Packets: 27, After: 2000}}
	v := &QueueVideoSnapshot{WireGap: g, State: "agent-live", Answer: 6450}
	h := handoffObservation(v)
	if h.Waiting == nil || h.Waiting.Before != 5950 || h.Waiting.After != 300 || h.Split {
		t.Fatalf("mistook packet gap for rendered gap %+v", h)
	}
	for _, a := range []int64{0, 367, 6800} {
		v.Answer = a
		if handoffObservation(v).Waiting != nil {
			t.Fatal("no overlapping answer")
		}
	}
	v.Answer = 6450
	step = 3
	if h := handoffObservation(v); h.Waiting != nil || h.Evidence != "sequence-gap" {
		t.Fatal("masked loss")
	}
	step = 1
	zero = 1
	if h := handoffObservation(v); h.Waiting != nil || h.Evidence != "gateway-drop" {
		t.Fatal("masked pressure")
	}
}
func TestCameraRateUsesPairedSamplesAfterEncoderStart(t *testing.T) {
	s, a, at := observedPair(t, false)
	a.noteQueueCameraIDR(at)
	source, enc := 30.0, 25.0
	v := ClientVideo{Policy: "adaptive", Capture: &source, EncodeFPS: &enc}
	a.RecordClientVideo(v, at)
	a.RecordClientVideo(v, at.Add(time.Second))
	v.EncodeFPS = nil
	a.RecordClientVideo(v, at.Add(2*time.Second))
	enc2 := 23.0
	v.EncodeFPS = &enc2
	a.RecordClientVideo(v, at.Add(3*time.Second))
	bad := math.NaN()
	v.EncodeFPS = &bad
	a.RecordClientVideo(v, at.Add(4*time.Second))
	p := s.queueSnapshot().Playout
	if r := p.Recipient.Rate; r == nil || r.Samples != 2 || r.Encode != 24 || r.Capture != 30 || p.Caller.Rate != nil {
		t.Fatal("bad paired stats", r)
	}
}
