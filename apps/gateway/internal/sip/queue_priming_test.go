package sip

import (
	"bytes"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/session"
)

func primePair(direct, enabled bool, at time.Time) *session.Session {
	dst := "test-queue"
	if direct {
		dst = "callee"
	}
	a := &session.Session{Direction: "outbound", From: "caller", To: dst, State: session.StateActive}
	b := &session.Session{Direction: "inbound", From: "caller", To: "callee", State: session.StateActive}
	a.WatchCallFlow(true, true, false)
	a.SetQueueAudioPacing(enabled)
	a.NoteFlowPacket(100, at.Add(-time.Second))
	a.NoteBridgeOffer(b)
	a.NoteBridgeAnswer(b, at)
	return b
}
func TestQueueAgentFirstPacketBounded(t *testing.T) {
	at := time.Now()
	for _, test := range []struct {
		direct, enabled, valid, early bool
		delay                         time.Duration
	}{
		{false, true, true, false, 0}, {false, true, true, true, 0}, {true, true, true, false, 0}, {false, false, true, false, 0},
		{false, true, false, false, 0}, {false, true, true, false, 2 * time.Second},
	} {
		leg := primePair(test.direct, test.enabled, at)
		now := at.Add(test.delay)
		prime := agentPrime{}
		first := handoffAudio(65535, 0xffffff00, 7)
		second := handoffAudio(0, 704, 7)
		b1, _ := first.Marshal()
		b2, _ := second.Marshal()
		want := [][]byte{bytes.Clone(b1), b2}
		count := 0
		send := func(b []byte) bool {
			if count >= len(want) || !bytes.Equal(b, want[count]) {
				t.Fatal("audio reordered or changed")
			}
			count++
			return true
		}
		prime.forward(leg, b1, first, test.valid, now, send)
		if test.enabled && !test.direct && test.valid && test.delay == 0 {
			if count != 0 || prime.due.Sub(now) != 16*time.Millisecond {
				t.Fatal("reserve not bounded")
			}
			clear(b1)
			if !test.early {
				prime.flush(send)
			}
		} else if count != 1 || !prime.due.IsZero() {
			t.Fatal("delayed ordinary audio")
		}
		prime.forward(leg, b2, second, true, now.Add(20*time.Millisecond), send)
		prime.flush(send)
		if count != 2 || prime.pending != nil || prime.stage != nil || !prime.due.IsZero() {
			t.Fatal("sticky lead")
		}
	}
}

func TestQueueAdaptiveReserveFollowsLateArrivals(t *testing.T) {
	t0 := time.Now()
	r := &promptRing{started: t0, hold: true, size: 2}
	e := &r.estimator
	feed := func(delay time.Duration) {
		t0 = t0.Add(delay)
		r.due = t0
		e.observe(t0, r, true)
		if e.trim > time.Millisecond || e.trim < -time.Millisecond || e.target > 100*time.Millisecond {
			t.Fatal("unbounded controller")
		}
	}
	for i := 0; i < 79; i++ {
		feed(opusPeriod)
	}
	if e.target != 80*time.Millisecond || e.trim != 0 {
		t.Fatal("initial reserve")
	}
	feed(opusPeriod)
	if e.target != 40*time.Millisecond || e.trim != 0 {
		t.Fatal("smooth clock", e)
	}
	feed(85 * time.Millisecond)
	if e.target != 100*time.Millisecond || e.trim <= 0 {
		t.Fatal("did not grow", e)
	}
	r.size = 5
	for i := 0; i < 60; i++ {
		feed(opusPeriod)
	}
	if e.target != 40*time.Millisecond || e.trim >= 0 {
		t.Fatal("did not recover", e)
	}
	r.hold = false
	feed(opusPeriod)
	if e.target != 0 || e.trim >= 0 {
		t.Fatal("reserve not released", e)
	}
}
