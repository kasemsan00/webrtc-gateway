package session

import (
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func observedPair(t *testing.T, direct bool) (*Session, *Session, time.Time) {
	t.Helper()
	dest := "queue"
	if direct {
		dest = "callee"
	}
	a, b := flowPair(t, dest, false)
	a.bandwidth = &bandwidthStore{}
	b.bandwidth = a.bandwidth
	now := time.Now().Truncate(time.Millisecond)
	a.NoteBridgeOffer(b)
	a.observeAnswer(now.UnixMilli())
	b.insights.ok.Store(now.UnixMilli())
	a.NoteBridgeAnswer(b, now)
	return a, b, now
}
func TestDirectPlayoutBothDirections(t *testing.T) {
	a, b, at := observedPair(t, true)
	b.observeFirstRTP(at.Add(-time.Second))
	b.NotePictureWritten(1, true, at.Add(-time.Second), at)
	b.observeFirstRTP(at.Add(8 * time.Millisecond))
	b.NotePictureWritten(12, false, at, at)
	b.NotePictureWritten(0, true, at.Add(time.Millisecond*22), at.Add(time.Millisecond*24))
	b.NotePictureWritten(9000, false, at.Add(time.Millisecond*55), at.Add(time.Millisecond*56))
	a.noteQueueCameraIDR(at.Add(5 * time.Millisecond))
	b.noteQueueCameraIDR(at.Add(6 * time.Millisecond))
	sample := at.Add(time.Second)
	audio := &ClientAudio{Samples: 48000, Concealed: 528, Events: 1}
	if p := b.RecordPlayout(false, nil, audio, sample); p != nil {
		t.Fatal("legacy probe")
	}
	p := b.RecordPlayout(true, nil, audio, sample)
	if p == nil || len(p.RTP) != 2 || p.RTP[0] != 0 || p.RTP[1] != 9000 {
		t.Fatal(p)
	}
	if b.RecordPlayout(true, nil, nil, sample) != nil {
		t.Fatal("duplicate challenge")
	}
	receipt := FrameReceipt{At: p.At, RTP: 0, Elapsed: 980, Age: 1790}
	b.RecordPlayout(true, &receipt, nil, sample.Add(time.Second))
	for _, leg := range []*Session{a, b} {
		v := leg.queueSnapshot()
		c, r := v.Playout.Caller, v.Playout.Recipient
		if v.State != "direct" || v.Answer != 0 || c.UpIDR-c.OK != 5 || r.UpIDR-r.OK != 6 || r.FirstRTP-r.OK != 8 || r.IDR-r.OK != 22 || r.Write-r.OK != 24 || r.Presentation.At-r.OK != 200 || r.Presentation.Error != 11 || r.Presentation.Index != 0 || r.Audio.Concealed != 528 {
			t.Fatalf("client timing %+v %+v %+v", c, r, r.Presentation)
		}
	}
}

func TestQueuePlayoutRequiresEvidence(t *testing.T) {
	a, b, at := observedPair(t, false)
	a.NotePictureWritten(2, true, at, at)
	if a.RecordPlayout(true, nil, nil, at.Add(time.Second)) != nil {
		t.Fatal("probed prompt")
	}
	a.NoteQueueSource("ssrc", at.Add(100*time.Millisecond))
	a.NoteFlowGate(true, at.Add(130*time.Millisecond))
	a.NoteFlowDelivery(at.Add(133 * time.Millisecond))
	a.NotePictureWritten(7, true, at.Add(130*time.Millisecond), at.Add(133*time.Millisecond))
	if a.RecordPlayout(true, nil, nil, at.Add(150*time.Millisecond)) != nil {
		t.Fatal("premature challenge")
	}
	sample := at.Add(time.Second)
	probe := a.RecordPlayout(true, nil, nil, sample)
	if probe == nil || len(probe.RTP) != 1 || probe.RTP[0] != 7 {
		t.Fatal(probe)
	}
	gap := uint32(5234)
	bad := []FrameReceipt{
		{At: probe.At + 1, RTP: 7, Elapsed: 980, Age: 1500},
		{At: probe.At, RTP: 2, Elapsed: 980, Age: 1500},
		{At: probe.At, RTP: 7, Elapsed: 1800, Age: 1500},
		{At: probe.At, RTP: 7, Elapsed: 980, Age: 1900},
		{At: probe.At, RTP: 7, Elapsed: 300, Age: 1500},
	}
	for _, r := range bad {
		a.RecordPlayout(true, &r, &ClientAudio{Samples: 5, Concealed: 6}, sample.Add(time.Second))
		v := a.queueSnapshot().Playout.Caller
		if v.Presentation != nil || v.Audio != nil {
			t.Fatal("invalid input accepted", r)
		}
	}
	prev := uint32(2)
	r := FrameReceipt{At: probe.At, RTP: 7, Elapsed: 980, Age: 1500, Gap: &gap, Previous: &prev}
	b.RecordPlayout(true, &r, nil, sample.Add(time.Second))
	if a.queueSnapshot().Playout.Caller.Presentation != nil {
		t.Fatal("cross session")
	}
	a.RecordPlayout(true, &r, &ClientAudio{Samples: 96000}, sample.Add(time.Second))
	v := a.queueSnapshot()
	if v.Playout.Caller.Presentation.At-v.Answer != 490 || *v.Playout.Caller.Presentation.Gap != 5234 || v.Playout.Caller.Audio.Concealed != 0 {
		t.Fatal("wrong clock")
	}
	var w flowWindow
	w.finish(a, sample)
	w.finish(b, sample)
	m := w.group(0)
	if m.Calls != 1 || *m.Metrics["answerRender"].Mean != 490 || m.Metrics["answerRender"].P95 != nil || *m.Metrics["frameGap"].Mean != 5234 || m.Metrics["recipientPLC"].Mean != nil || *m.Metrics["callerPLC"].Mean != 0 {
		t.Fatal(m)
	}
}

func TestQueueCallbackSkipsIDRButConfirmsPrompt(t *testing.T) {
	for _, match := range []bool{true, false} {
		a, _, at := observedPair(t, false)
		a.NoteFlowFrame(at)
		a.NotePictureWritten(0, false, at, at)
		a.NoteQueueSource("paired-camera", at.Add(10*time.Millisecond))
		a.NoteFlowGate(true, at.Add(20*time.Millisecond))
		a.NoteFlowDelivery(at.Add(21 * time.Millisecond))
		a.NotePictureWritten(500, true, at.Add(20*time.Millisecond), at.Add(21*time.Millisecond))
		a.NotePictureWritten(800, false, at.Add(45*time.Millisecond), at.Add(45*time.Millisecond))
		p := a.RecordPlayout(true, nil, nil, at.Add(time.Second))
		prev, gap, skipped := uint32(0), uint32(5600), uint32(1)
		if !match {
			prev = 1
		}
		r := FrameReceipt{At: p.At, RTP: 800, Elapsed: 980, Age: 1550, Gap: &gap, Previous: &prev, Skipped: &skipped}
		a.RecordPlayout(true, &r, nil, at.Add(2*time.Second))
		v := a.queueSnapshot()
		d := v.Playout.Caller.Presentation
		if d.Index != 1 || d.FromPrompt != match || *d.Skipped != 1 || (flowValues(v, false)[flowGap] == 5600) != match {
			t.Fatal("unverified gap", d)
		}
	}
}

func TestQueueWireGapCrossCheck(t *testing.T) {
	a, _, at := observedPair(t, false)
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5123}
	a.NoteSocketDrops(true, 0)
	pkt := []byte{128, 224, 255, 255, 0, 0, 0, 0, 0, 0, 0, 1, 101}
	a.NoteSIPIngress(true, pkt, addr, at)
	a.NoteFlowVideo(13, at, true)
	for i := 1; i <= 5; i++ {
		a.NoteSIPIngress(false, []byte{128, 111, 0, byte(i), 0, 0, 0, 0, 0, 0, 0, 2, 1}, addr, at.Add(time.Duration(i)*20*time.Millisecond))
	}
	a.NotePromptSenderReport(1, 1, 1, at.Add(time.Millisecond*180))
	a.NoteSocketDrops(true, 2)
	a.NoteVideoEviction(1)
	v := a.queueSnapshotAt(at.Add(300 * time.Millisecond)).WireGap
	if v == nil || !v.InProgress || v.SocketDrops != nil || v.Audio != 5 || v.Reports != 1 || !v.Marked || v.Sender == nil || v.Sender.After != 180 || v.Sender.Packets != 1 {
		t.Fatal(v)
	}
	end := at.Add(6 * time.Second)
	binary.BigEndian.PutUint16(pkt[2:], 0)
	a.NoteSIPIngress(true, pkt, addr, end)
	a.NoteQueueSource("paired-camera", end)
	a.NoteFlowVideo(13, end, false)
	v = a.queueSnapshot().WireGap
	if v == nil || v.InProgress || v.End-v.Start != 6000 || *v.SocketDrops != 2 || v.Evictions != 1 || !v.SameSource || !v.SamePeer || *v.Step != 1 {
		t.Fatal(v)
	}
}

func TestQueueWireGapRejectsIntermediateRawRTP(t *testing.T) {
	a, _, at := observedPair(t, false)
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5123}
	pkt := []byte{128, 224, 255, 255, 0, 0, 0, 0, 0, 0, 0, 1, 101}
	a.NoteSIPIngress(true, pkt, addr, at)
	a.NoteFlowVideo(13, at, true)
	a.NoteSIPIngress(true, pkt, addr, at.Add(time.Second)) // never accepted by the gate
	end := at.Add(3 * time.Second)
	a.NoteSIPIngress(true, pkt, addr, end)
	a.NoteQueueSource("ssrc", end)
	if a.queueSnapshot().WireGap != nil {
		t.Fatal("discarded datagram counted as silence")
	}
}
