package session

import (
	"github.com/pion/rtp"
	"testing"
	"time"
)

func TestH264DropReasonOnePerAU(t *testing.T) {
	a, b, at := observedPair(t, false)
	accepted := 0
	n := NewH264AccessUnitNormalizer(H264AccessUnitNormalizerConfig{DropSession: a, MaxPackets: 3}, func(NormalizedH264AccessUnit) { accepted++ })
	n.SetNow(func() time.Time { return at })
	push := func(seq uint16, ts uint32, m bool, data ...byte) {
		n.Push(&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: seq, Timestamp: ts, SSRC: 1, Marker: m}, Payload: data})
	}
	push(65534, 1, false, 0x7c, 0x85, 0x80)
	push(0, 1, true, 0x7c, 0x45, 1)
	push(1, 2, true, 0x7c, 0x45, 1)
	push(2, 3, false, 0x67, 0x80)
	push(3, 4, true, 0x7c, 0x85, 0x80)
	push(4, 5, false, 0x41, 0x80)
	push(5, 6, true, 0x41, 0x80)
	push(6, 7, true, 0x3f, 0x80)
	push(7, 8, false, 0x41, 0x80)
	n.ResetForSwitch(1)
	push(8, 9, false, 0x41, 0x80)
	at = at.Add(2 * time.Second)
	push(9, 9, true, 0x41, 0x80)
	for i := range 4 {
		push(uint16(10+i), 10, i == 3, 0x41, 0x80)
	}
	push(14, 11, false, 0x41, 0x80)
	n.Drain()
	n.Drain()
	d := b.queueSnapshot().Playout.Caller.Discards
	if d == nil || d.First.Stage != "handoff" || d.First.Reason != "sequence-gap" || d.First.Packets != 2 {
		t.Fatalf("invalid attribution %+v", d)
	}
	want := []string{"sequence-gap", "orphan-fragment", "headers-only", "unfinished-fu", "missing-marker", "invalid-nal", "source-reset", "age", "limit", "end-of-track"}
	for _, key := range want {
		if d.Counts[key] != 1 {
			t.Fatalf("expected %s, got %+v", key, d)
		}
	}
	s := n.Stats()
	if d.Total != uint64(len(want)) || s.DroppedIncomplete+s.DroppedOverflow != d.Total || accepted != 2 || a.queueSnapshot().Playout.Recipient.Discards != nil {
		t.Fatal(s, d)
	}
	a.path.disabled = true
	push(15, 12, true, 0x3f, 1)
	if a.flow().leg.discards.snapshot().Total != d.Total {
		t.Fatal("disabled")
	}
}

func TestReceiverJitterFilterAndLeg(t *testing.T) {
	for _, direct := range []bool{true, false} {
		a, b, at := observedPair(t, direct)
		a.noteReceiverAudioJitter(960)
		if a.flow().leg.jitterSnapshot() != nil {
			t.Fatal("premature")
		}
		if direct {
			a.ObserveLiveOpus([]byte{248, 255, 254}, at)
			a.NoteLiveAudioWritten()
		} else {
			a.NoteQueueSource("ssrc", at.Add(5*time.Millisecond))
			a.NoteFlowGate(true, at.Add(6*time.Millisecond))
			a.NoteFlowDelivery(at.Add(7 * time.Millisecond))
		}
		a.noteReceiverAudioJitter(0)
		first := a.queueSnapshot()
		if first.Playout.Caller.Jitter == nil || first.Playout.Caller.Jitter.Mean != 0 {
			t.Fatal("zero lost")
		}
		a.noteReceiverAudioJitter(960)
		a.noteReceiverAudioJitter(0xffffffff)
		later := b.queueSnapshot()
		if j := later.Playout.Caller.Jitter; j == nil || j.Reports != 2 || j.Mean != 10 || later.Playout.Recipient.Jitter != nil {
			t.Fatal(j)
		}
		if progress(first) != progress(later) {
			t.Fatal("average alone generated DB update")
		}
		if c := flowValues(later, direct); c[flowCallerJitter] != 10 || c[flowRecipientJitter] != -1 {
			t.Fatal(c)
		}
	}
}
func TestFlowSummaryMatchedPictureSegments(t *testing.T) {
	leg := &LegSnapshot{OK: 100, FirstRTP: 132, IDR: 170, Write: 172, Presentation: &Presentation{Written: 209, At: 231}}
	flow := &QueueVideoSnapshot{Answer: 80, Agent: 140, Playout: &PlayoutSnapshot{Caller: leg, Recipient: leg}}
	for _, direct := range []bool{true, false} {
		v := flowValues(flow, direct)
		expected := float64(30)
		if direct {
			expected = 38
		}
		if v[flowSourceIDR] != expected || v[flowIDRWrite] != 2 || v[flowWriteRender] != 22 {
			t.Fatal(v)
		}
	}
	leg.Presentation.Written = 0
	flow.Agent = 190
	v := flowValues(flow, false)
	if v[flowWriteRender] != -1 || v[flowSourceIDR] != -1 {
		t.Fatal("unmeasured fields counted")
	}
}
func TestDirectOpusResetAndMonitor(t *testing.T) {
	a, b, at := observedPair(t, true)
	p := b.DirectOpusPolicy(at)
	if p == nil || p.Pace || p.Caller || !p.Monitor || !p.Current(b) || !p.SameLeg(b) {
		t.Fatal("monitor only")
	}
	p.Record(OpusCadence{Intervals: 1, Input: 10, Output: 10})
	if a.queueSnapshot().Playout.Recipient.Cadence.Intervals != 1 {
		t.Fatal("missing cadence")
	}
	b.ResetMediaState()
	if p.Current(b) || p.SameLeg(b) {
		t.Fatal("stale policy")
	}
}
