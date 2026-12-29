package session

import (
	"bytes"
	"io"
	"testing"
	"time"
)

// An Opus or SIP clock cannot identify these copies. The original browser
// RTP identity is still intact here. A new SIP sequence would hide it.
func TestQueueLiveFiltersFiveRTXBeforeSIPNumbering(t *testing.T) {
	for _, direct := range []bool{false, true} {
		a, b, at := observedPair(t, direct)
		sender := a
		if !direct {
			a.NoteQueueSource("ssrc", at)
			a.NoteFlowGate(true, at)
			a.NoteFlowDelivery(at)
			sender = b
		}
		var unique, wire [][]byte
		for i := range 7 {
			unique = append(unique, mode0SlicePacket(uint16(65533+i), uint32(5790690+i*3000), true, []byte{0x41, 0x80, byte(i)}))
		}
		wire = append(wire, unique[:6]...)
		wire = append(wire, unique[1:6]...)
		wire = append(wire, unique[6])
		r := queueIDRReader{rtpByteReader: &sliceReader{packets: wire}, sess: sender, view: sender.queueVideo.Load(), first: at.Add(-4 * time.Second)}
		buf := make([]byte, 1500)
		var forwarded [][]byte
		for {
			n, err := r.Read(buf)
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			forwarded = append(forwarded, bytes.Clone(buf[:n]))
		}
		rx := sender.LivePath(time.Now(), time.Second).RX[3]
		t.Logf("direct=%t wire=%d duplicate=%d to SIP packetizer=%d expected=%d", direct, rx[1], rx[4], len(forwarded), len(unique))
		if rx[1] != 12 || rx[4] != 5 || rx[2] != 0 || len(forwarded) != len(unique) {
			t.Error("copies reached the SIP packetizer or raw counters changed")
			continue
		}
		if sender.queueVideo.Load().leg.snapshot().LateCopies != 5 {
			t.Fatal("lost sender copy count")
		}
		for i := range unique {
			if !bytes.Equal(unique[i], forwarded[i]) {
				t.Fatal("mutated original")
			}
		}
	}
}

func TestQueueLiveRTXPreservesFirstRepairAndClockChanges(t *testing.T) {
	a, _, at := observedPair(t, true)
	a.bandwidth = nil // Monitoring never enables media behavior.
	r := queueIDRReader{sess: a}
	view := a.queueVideo.Load()
	p := func(seq uint16, stamp uint32) []byte { return mode0SlicePacket(seq, stamp, true, []byte{0x41, 0x83}) }
	if r.duplicate(view, p(100, 111), at) {
		t.Fatal("original")
	}
	now := at.Add(5 * time.Second)
	if r.duplicate(view, p(102, 222), now) || r.duplicate(view, p(101, 111), now) || !r.duplicate(view, p(101, 111), now) {
		t.Fatal("suppressed first repair or passed second copy")
	}
	change := p(101, 333)
	if r.duplicate(view, change, now) {
		t.Fatal("new timestamp")
	}
	change[1]++
	if r.duplicate(view, change, now) {
		t.Fatal("new type")
	}
	change[9]++
	if r.duplicate(view, change, now) {
		t.Fatal("new source")
	}
	if view.leg.lateCopies.Load() != 0 {
		t.Fatal("monitor disabled")
	}
	a.WatchCallFlow(true, false, false)
	if r.duplicate(a.queueVideo.Load(), change, now) {
		t.Fatal("reused call history")
	}
}

func TestQueueLiveRTXAfterLongWait(t *testing.T) {
	a, b := flowPair(t, "queue", false)
	start := time.Now().Add(-8 * time.Second)
	a.NoteFlowPacket(180, start)
	r := queueIDRReader{sess: a}
	v := a.queueVideo.Load()
	raw := mode0SlicePacket(1, 90, true, []byte{0x41, 0x87})
	r.duplicate(v, raw, start)
	if r.duplicate(v, raw, start.Add(4*time.Second)) || r.history.recent != nil {
		t.Fatal("unconfirmed TTL")
	}
	at := time.Now()
	a.NoteBridgeAnswer(b, at)
	a.NoteQueueSource("ssrc", at)
	a.NoteFlowGate(true, at)
	a.NoteFlowDelivery(at)
	if r.duplicate(v, raw, at) || !r.duplicate(v, raw, at) {
		t.Fatal("waiting history carried or protection did not resume")
	}
	a.EnableK2VideoRecovery()
	if r.duplicate(v, raw, at) || r.history.recent != nil {
		t.Fatal("duplicated established K2 guard")
	}
}
