package session

import (
	"net"
	"testing"
	"time"
)

func TestFlowSummaryMinimumAndRank(t *testing.T) {
	vals := []float64{19, 17, 14, 15, 5, 18, 0, 1, 2, 3, 4, 6, 7, 8, 9, 10, 11, 12, 13, 16}
	if d := flowDistribution(nil); d.N != 0 || d.Mean != nil || d.P95 != nil {
		t.Fatal("absent included")
	}
	if d := flowDistribution(vals[:19]); d.N != 19 || d.P95 != nil {
		t.Fatal("premature p95")
	}
	if d := flowDistribution(vals); d.N != 20 || *d.P95 != 18 || *d.Mean != 9.5 {
		t.Fatal("nearest rank", d)
	}
}
func TestFlowSummaryOncePerPair(t *testing.T) {
	a, b, at := observedPair(t, true)
	m := &Manager{sessions: map[string]*Session{a.ID: a, b.ID: b}}
	c := &Session{}
	c.WatchCallFlow(true, true, false)
	c.NoteFlowPacket(500, at)
	c.NoteFlowPacket(500, at.Add(time.Second))
	m.flows.finish(c, at)
	a.RecordPlayout(false, nil, &ClientAudio{Samples: 96000, Concealed: 527, Events: 1}, at)
	m.DeleteSession(b.ID)
	m.DeleteSession(a.ID)
	m.DeleteSession(a.ID)
	d := m.FlowSummary()
	if d.Queue.Calls != 0 || d.Direct.Calls != 1 || d.Direct.Metrics["answerRender"].N != 0 || *d.Direct.Metrics["callerPLC"].Mean != 10.979 {
		t.Fatal(d)
	}
}
func TestFlowTerminalPreservesLateReceipt(t *testing.T) {
	a, b, at := observedPair(t, true)
	b.NotePictureWritten(12, true, at.Add(time.Millisecond), at.Add(2*time.Millisecond))
	probe := b.RecordPlayout(true, nil, nil, at.Add(time.Second))
	a.NoteSIPIngress(true, []byte{128, 96, 0, 1, 0, 0, 0, 8, 0, 0, 0, 1, 101}, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5123}, at)
	if a.SamplePath(at.Add(time.Second), time.Second) == nil {
		t.Fatal("periodic path")
	}
	b.RecordPlayout(true, &FrameReceipt{At: probe.At, RTP: 12, Elapsed: 980, Age: 1600}, nil, at.Add(2*time.Second))
	end := a.FinalPath(at.Add(time.Second * 3))
	if end == nil || end.QueueVideo.Playout.Recipient.Presentation == nil || a.FinalPath(at.Add(4*time.Second)) != nil {
		t.Fatal("lost late frame or duplicate final")
	}
}
