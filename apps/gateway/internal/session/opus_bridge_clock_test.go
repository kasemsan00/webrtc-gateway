package session

import (
	"encoding/binary"
	"testing"
	"time"
)

func TestOpusBridgeObservesSuccessfulWritesAndActualGaps(t *testing.T) {
	a, _, at := observedPair(t, false)
	m := a.NewQueueAudioTiming()
	if m == nil {
		t.Fatal("no clock")
	}
	write := func(ms int, seq uint16, stamp uint32, src uint32) {
		var b [14]byte
		b[0], b[1] = 128, 111
		binary.BigEndian.PutUint16(b[2:], seq)
		binary.BigEndian.PutUint32(b[4:], stamp)
		binary.BigEndian.PutUint32(b[8:], src)
		m.Output(at.Add(time.Duration(ms)*time.Millisecond), b[:])
	}
	before := at.Add(-20 * time.Millisecond)
	m.Input(before, 998, 8000, 4)
	write(-20, 65535, 0xfffffc40, 4)
	m.Input(at, 1001, 1000, 5)
	m.BeginBridge(at, 2, true, true, 3, -7000)
	write(2, 0, 0, 5)
	v := m.snapshot().Bridge
	if v == nil || !v.Compared || !v.InputChanged || !v.Matched || v.InputStep != 0 || v.Pending != 2 || v.OutputStep != 1 || v.OutputTicks != 960 || v.OutputGap != 22 || v.FirstDelay != 2 {
		t.Fatalf("boundary %+v", v)
	}
	// Input skips one, one write fails, and a packet arrives late. The loss
	// on the output must not be silently "repaired" in the measurement.
	m.Input(at.Add(40*time.Millisecond), 1003, 2920, 5)
	m.BridgeWriteFailed(at.Add(40 * time.Millisecond))
	m.Input(at.Add(60*time.Millisecond), 1004, 3880, 5)
	write(61, 3, 2880, 5)
	m.Input(at.Add(65*time.Millisecond), 1002, 1960, 5)
	write(66, 1, 960, 5)
	m.Input(at.Add(120*time.Millisecond), 1003, 5800, 5)
	write(121, 2, 4800, 5)
	m.Input(at.Add(160*time.Millisecond), 1, 1, 6)
	write(170, 3, 5760, 6)
	write(501, 99, 89000, 7)
	m.EndBridge()
	n := m.snapshot().Bridge
	if v.Out.Packets != 1 || n.Out.Packets != 5 || n.In.Skipped != 1 || n.Out.Skipped != 2 || n.In.Late != 1 || n.Out.Late != 1 || n.In.ClockSteps != 1 || n.Out.ClockSteps != 1 || n.In.Restarts != 1 || n.Out.Restarts != 0 || n.WritesFailed != 1 {
		t.Fatalf("clock %+v", n)
	}
}
func TestOpusBridgeGuardsAndOptionalAudioPackets(t *testing.T) {
	a, _, at := observedPair(t, true)
	m := &QueueAudioTiming{q: a.flow()}
	m.BeginBridge(at, 0, true, false, 1, 960)
	if !m.bridge.at.IsZero() {
		t.Fatal("classified direct as bridge")
	}
	discarded := uint32(2)
	p := &ClientAudio{Samples: 9600, Packets: &AudioPackets{Received: 10, Lost: -1, Discarded: &discarded}}
	a.RecordPlayout(false, nil, p, at)
	p.Packets.Received = 0
	discarded = 900
	got := a.flow().leg.audio.Load()
	if got.Packets == nil || got.Packets.Lost != -1 || got.Packets.Received != 10 || *got.Packets.Discarded != 2 {
		t.Fatal(got)
	}
	a.RecordPlayout(false, nil, p, at)
	if v := a.flow().leg.audio.Load(); v.Packets != nil || v.Samples != 9600 {
		t.Fatal("invalid optional counters damaged main sample")
	}
}
