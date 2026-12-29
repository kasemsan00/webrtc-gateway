package sip

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"webrtc-sip-gateway/internal/session"
)

// A virtual clock drives exactly the same deadlines as the UDP reader.
// Test packet headers only, no external SIP connection or recorded audio.
func TestQueueAdaptiveOpusFileBoundary(t *testing.T) {
	for _, lateVideo := range []bool{false, true} {
		s := &session.Session{}
		s.WatchCallFlow(true, true, false)
		s.SetState(session.StateActive)
		start := s.AnsweredAt().Add(time.Second)
		first := uint16(65520)
		var probe audioProbe
		var a *promptAudio
		var at time.Time
		var n int
		if !lateVideo {
			s.DetectQueuePrompt(false)
		}
		send := func(b []byte) bool {
			want := start.Add(promptLead + time.Duration(n)*opusPeriod)
			if n == 0 {
				want = want.Add(primeOpusLead)
			}
			if len(b) != 15 || binary.BigEndian.Uint16(b[2:]) != first+uint16(n) || binary.BigEndian.Uint32(b[4:]) != 240+uint32(n)*opusStep || !at.Equal(want) {
				t.Fatalf("packet %d at %s want %s (%x)", n, at.Sub(start), want.Sub(start), b)
			}
			n++
			return true
		}
		drain := func(now time.Time) {
			for a != nil && !a.deadline().IsZero() && !a.deadline().After(now) {
				at = a.deadline()
				if b := a.pop(at); b != nil {
					send(b)
				}
			}
		}
		input := func(ms, i int, ts uint32) {
			now := start.Add(time.Duration(ms) * time.Millisecond)
			drain(now)
			at = now
			p := handoffAudio(first+uint16(i), ts, 11)
			b, _ := p.Marshal()
			if i == 0 {
				a = probe.first(s, p, true, now)
			}
			if a == nil || !a.forward(b, p, now, send) || a.ring == nil {
				t.Fatal("lost adaptive reader", i)
			}
			clear(b)
			if i == 0 && lateVideo {
				if !a.deciding || a.deadline() != start.Add(audioDecision) {
					t.Fatal("missing decision window")
				}
				drain(start.Add(10 * time.Millisecond))
				s.DetectQueuePrompt(false)
			}
		}
		for i := 0; i < 49; i++ {
			input(20*i, i, 240+uint32(i)*960)
		}
		for i := 0; i < 7; i++ {
			input(1049+i, 49+i, 51264+uint32(i)*48)
		}
		for i := 1; i <= 9; i++ {
			input(1059+i*20, 55+i, 51696+uint32(i)*960)
		}
		drain(start.Add(1380 * time.Millisecond))
		if n != 65 || !a.ring.hold || a.ring.size != 0 {
			t.Fatalf("sent=%d ring=%+v", n, a.ring)
		}
		// A later prompt packet must never delay the new live source.
		input(1400, 65, 61296)
		s.NoteQueueSource("paired-camera", start.Add(1401*time.Millisecond))
		p := handoffAudio(first+66, 99876, 11)
		b, _ := p.Marshal()
		written := false
		a.forward(b, p, start.Add(1402*time.Millisecond), func(b []byte) bool {
			written = binary.BigEndian.Uint16(b[2:]) == first+65 && binary.BigEndian.Uint32(b[4:]) == 240+65*960
			return true
		})
		if !written || a.ring != nil || !a.deadline().IsZero() {
			t.Fatal("live source delayed or misnumbered")
		}
	}
}

func TestQueueAdaptiveAudioNoFalseReserve(t *testing.T) {
	s := &session.Session{}
	s.SetState(session.StateActive)
	s.WatchCallFlow(true, true, false)
	start := s.AnsweredAt()
	p := handoffAudio(1, 240, 11)
	if (&audioProbe{}).first(s, p, true, start) != nil {
		t.Fatal("delayed ordinary call")
	}
	late := start.Add(time.Second)
	if (&audioProbe{}).first(s, p, false, late) != nil {
		t.Fatal("wrong PT")
	}
	p.Payload[0] = 0xf0
	if (&audioProbe{}).first(s, p, true, late) != nil {
		t.Fatal("wrong ptime")
	}
	p.Payload[0] = 0xf8
	for _, second := range []bool{true, false} {
		a := (&audioProbe{}).first(s, p, true, late)
		b, _ := p.Marshal()
		if a == nil || !a.deciding {
			t.Fatal("expected short probe")
		}
		a.forward(b, p, late, func([]byte) bool { t.Fatal("early"); return false })
		if second {
			p2 := handoffAudio(2, 1200, 11)
			b2, _ := p2.Marshal()
			want := [][]byte{b, b2}
			a.forward(b2, p2, late.Add(time.Millisecond), func(data []byte) bool {
				if len(want) == 0 || !bytes.Equal(data, want[0]) {
					t.Fatal("input changed")
				}
				want = want[1:]
				return true
			})
			if len(want) != 0 {
				t.Fatal("lost packet")
			}
		} else if !bytes.Equal(a.pop(late.Add(audioDecision)), b) {
			t.Fatal("timeout corrupted data")
		}
		if !a.trialEnded || a.ring != nil || !a.deadline().IsZero() {
			t.Fatal("sticky timer")
		}
	}
	s.NoteFlowPacket(1, start)
	s.NoteFlowPacket(1, late)
	if (&audioProbe{}).first(s, p, true, late) != nil {
		t.Fatal("live peer")
	}
	s = &session.Session{From: "caller", To: "callee", Direction: "outbound"}
	s.WatchCallFlow(true, true, false)
	s.SetState(session.StateActive)
	s.NoteBridgeOffer(&session.Session{From: "caller", To: "callee", Direction: "inbound", State: session.StateActive})
	if !s.QueueDirectPeer() || (&audioProbe{}).first(s, p, true, s.AnsweredAt().Add(time.Second)) != nil {
		t.Fatal("held direct")
	}
}

func TestQueueAdaptiveReserveDrainsAtSteadyCadence(t *testing.T) {
	s := &session.Session{}
	s.WatchCallFlow(true, true, false)
	s.DetectQueuePrompt(false)
	start := time.Now()
	var a *promptAudio
	var at, prev time.Time
	sent := 0
	send := func(b []byte) bool {
		if sent == 1 && at.Sub(prev) != opusPeriod-primeOpusLead {
			t.Fatal("unexpected first gap", at.Sub(prev))
		}
		if sent > 1 && (at.Sub(prev) < 19*time.Millisecond || at.Sub(prev) > 20*time.Millisecond) {
			t.Fatal("burst release", at.Sub(prev))
		}
		if int(binary.BigEndian.Uint16(b[2:])) != sent {
			t.Fatal("wrong order")
		}
		sent++
		prev = at
		return true
	}
	for i := 0; i < 180; i++ {
		now := start.Add(time.Duration(i) * opusPeriod)
		p := handoffAudio(uint16(i), uint32(i)*960, 11)
		if i == 0 {
			a = (&audioProbe{}).first(s, p, true, now)
		}
		for !a.deadline().IsZero() && !a.deadline().After(now) {
			at = a.deadline()
			send(a.pop(at))
		}
		at = now
		b, _ := p.Marshal()
		a.forward(b, p, at, send)
	}
	if a.ring != nil || sent != 180 {
		t.Fatal("unnecessary delay remaining", sent)
	}
}
