package session

import (
	"bytes"
	"testing"
	"time"
)

func liveAudioBytes(value byte) []byte {
	raw := bytes.Repeat([]byte{value}, 96)
	raw[0], raw[1], raw[12] = 0x80, 107, 0xf8
	return raw
}

func TestQueueLiveOpusRequiresAnswerAndRealSwitch(t *testing.T) {
	a, b, at := observedPair(t, false)
	a.SetQueueAudioPacing(true)
	if a.QueueOpusPolicy(at) != nil || b.QueueOpusPolicy(at.Add(-time.Millisecond)) != nil {
		t.Fatal("prompt or early audio paced")
	}
	p := b.QueueOpusPolicy(at)
	if p == nil || p.Caller || !p.Pace || !p.Monitor || !p.Queue {
		t.Fatal("missing reverse policy")
	}
	raw := liveAudioBytes(32)
	b.notePairedAudioFrom(raw, at)
	if a.ObserveLiveOpus(liveAudioBytes(33)[12:], at) || a.QueueOpusPolicy(at) != nil {
		t.Fatal("mismatched audio enabled pacing")
	}
	at = time.Now().Add(10 * time.Millisecond)
	if !a.ObserveLiveOpus(raw[12:], at) {
		t.Fatal("lost switch")
	}
	p = a.QueueOpusPolicy(at)
	if p == nil || !p.Caller || !p.Pace || !p.Current(a) || p.Current(b) {
		t.Fatal("invalid forward policy")
	}
	p.Record(OpusCadence{Intervals: 15})
	view := a.queueSnapshot().Playout.Caller
	if view.Source == nil || view.Match == nil || view.Match.Sent != view.Source.Sent || view.Match.Returned != at.UnixMilli() || !view.Cadence.Queue {
		t.Fatal("post-answer timing lost", view)
	}
	a.SetQueueAudioPacing(false)
	if p.Current(a) || a.QueueOpusPolicy(at).Pace || !a.QueueOpusPolicy(at).Monitor {
		t.Fatal("monitor changed media")
	}
	a.ResetMediaState()
	if p.SameLeg(a) || p.Current(a) {
		t.Fatal("clock carried between calls")
	}
}

func TestQueueLiveOpusMonitorAndFallback(t *testing.T) {
	for _, monitor := range []bool{false, true} {
		a, b, at := observedPair(t, false)
		if !monitor {
			a.bandwidth = nil
			b.bandwidth = nil
		}
		a.SetQueueAudioPacing(!monitor)
		a.NoteQueueSource("ssrc", at)
		if a.QueueOpusPolicy(at) != nil {
			t.Fatal("uncommitted picture")
		}
		a.NoteFlowGate(true, at)
		a.NoteFlowDelivery(at)
		p := a.QueueOpusPolicy(at)
		if p == nil || p.Pace == monitor || p.Monitor != monitor {
			t.Fatal("monitor and pacing coupled")
		}
	}
	a, b, at := observedPair(t, true)
	a.SetQueueAudioPacing(true)
	if a.QueueOpusPolicy(at) != nil || b.QueueOpusPolicy(at) != nil {
		t.Fatal("direct treated as queue")
	}
	raw := liveAudioBytes(20)
	a.notePairedAudioFrom(raw, at)
	if b.ObserveLiveOpus(raw[12:], time.Now()) || a.flow().liveOpus.Load() || b.queueVideo.Load().leg.audioMatch.Load() == nil {
		t.Fatal("direct changed handoff state or missing timing")
	}
}

func TestBridgeOpusAmbiguousOrExpiredHasNoTransit(t *testing.T) {
	for _, repeat := range []bool{false, true} {
		a, b, at := observedPair(t, false)
		a.SetQueueAudioPacing(true)
		raw := liveAudioBytes(15)
		b.notePairedAudioFrom(raw, at)
		arrived := at.Add(3 * time.Second)
		if repeat {
			b.notePairedAudioFrom(raw, at)
			arrived = time.Now()
		}
		if a.ObserveLiveOpus(raw[12:], arrived) != repeat || a.flow().leg.audioMatch.Load() != nil {
			t.Fatal("invented transit time or accepted expired data")
		}
	}
}

func TestFlowSummaryLiveMeasurementsAndProgress(t *testing.T) {
	view := &LegSnapshot{OK: 100, FirstAudio: 200, AudioWrite: 201,
		Source: &AudioSource{Read: 120, Sent: 121}, Match: &AudioMatch{Sent: 170, Returned: 200},
		Cadence: &OpusCadence{Intervals: 20, Output: 0.4}, Pictures: &PictureCadence{Intervals: 7, IDRs: 1, MaxIn: 111, MaxOut: 101, MaxIDRSpan: 65, MaxLocal: 11}}
	for _, direct := range []bool{false, true} {
		legs := &PlayoutSnapshot{Caller: view}
		which := flowCallerSpacing
		v := &QueueVideoSnapshot{Answer: 100, Playout: legs}
		if direct {
			legs.Caller, legs.Recipient = nil, view
			which = flowRecipientSpacing
			v.Evidence = "direct-peer"
		}
		x := flowValues(v, direct)
		if x[which] != 0.4 || x[flowToSource] != 20 || x[flowToMatch] != 49 || x[flowOpusTransit] != 30 || x[flowAudioRelay] != 1 ||
			x[flowMaxVideoIn] != 111 || x[flowMaxVideoOut] != 101 || x[flowMaxIDRSpan] != 65 || x[flowMaxVideoLocal] != 11 {
			t.Fatal(x)
		}
		before := progress(v)
		view.Cadence.Output = 0.8
		view.Pictures.MaxOut = 120
		if before != progress(v) {
			t.Fatal("cadence tick forced DB work")
		}
		view.Cadence.Output = 0.4
		view.Pictures.MaxOut = 101
	}
	for _, n := range flowValues(&QueueVideoSnapshot{Playout: &PlayoutSnapshot{Caller: &LegSnapshot{}}}, false) {
		if n != -1 {
			t.Fatal("missing counted as zero")
		}
	}
}
