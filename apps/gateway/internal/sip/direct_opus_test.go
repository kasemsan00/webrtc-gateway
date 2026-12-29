package sip

import (
	"bytes"
	"testing"
	"time"
	"webrtc-sip-gateway/internal/session"
)

func TestDirectOpusMeasuredCadence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		caller bool
		gaps   []int
		want   bool
	}{
		{"agent-receiver", true, []int{29, 11, 30, 10, 30, 10, 31, 9, 29, 11}, true},
		{"client-receiver", false, []int{9, 31, 10, 30, 9, 31, 10, 30, 10, 30}, true},
		{"early-first", true, []int{10, 30, 10, 30, 10, 30, 10, 30, 10, 30}, true},
		{"steady", false, []int{20, 20, 20, 20, 20, 20, 20, 20, 20, 20}, true},
		{"bypass", true, []int{29, 11, 30, 10, 30, 10, 31, 9, 29, 11}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := liveOpus{policy: &session.OpusPolicy{Caller: tc.caller, Pace: tc.want}}
			at := time.Unix(100, 0)
			now := at
			var out []time.Time
			var want [][]byte
			send := func(raw []byte) bool {
				if len(out) >= len(want) || !bytes.Equal(want[len(out)], raw) {
					t.Fatal("mutated or reordered packet")
				}
				out = append(out, now)
				return true
			}
			for i, gap := range append([]int{0}, tc.gaps...) {
				at = at.Add(time.Duration(gap) * time.Millisecond)
				if !p.due.IsZero() && !p.due.After(at) {
					now = p.due
					p.flush(send)
				}
				now = at
				pkt := handoffAudio(uint16(65534+i), uint32(0xffffff00+uint64(i)*opusStep), 33)
				buf, _ := pkt.Marshal()
				want = append(want, bytes.Clone(buf))
				if !p.forward(buf, pkt, now, send) {
					t.Fatal("send")
				}
				if !p.due.IsZero() && (p.due.Sub(at) > liveOpusLead || !p.due.After(at)) {
					t.Fatal("unbounded")
				}
				clear(buf)
			}
			if !p.due.IsZero() {
				now = p.due
				p.flush(send)
			}
			if len(out) != len(want) {
				t.Fatal("dropped")
			}
			var raw, smoothed time.Duration
			for i, gap := range tc.gaps {
				a := time.Duration(gap) * time.Millisecond
				b := out[i+1].Sub(out[i])
				if (!tc.want || tc.name == "steady") && a != b {
					t.Fatal("unexpected delay")
				}
				if b <= 0 {
					t.Fatal("burst")
				}
				raw += (a - opusPeriod).Abs()
				smoothed += (b - opusPeriod).Abs()
			}
			t.Log("mean spacing deviation", raw/time.Duration(len(tc.gaps)), "to", smoothed/time.Duration(len(tc.gaps)), "first gap", out[1].Sub(out[0]))
			if tc.want && raw > 0 && smoothed*3 >= raw {
				t.Fatal("excessive jitter")
			}
			if tc.want && out[1].Sub(out[0]) > 22*time.Millisecond {
				t.Fatal("initial starvation")
			}
		})
	}
}

func TestDirectOpusClockResets(t *testing.T) {
	for _, change := range []string{"seq", "source", "ts", "late", "bypass", "error"} {
		p := liveOpus{policy: &session.OpusPolicy{Caller: true, Pace: true}}
		at := time.Unix(100, 0)
		pkt := handoffAudio(1, 0, 1)
		buf, _ := pkt.Marshal()
		n := 0
		send := func(_ []byte) bool { n++; return change != "error" }
		if !p.forward(buf, pkt, at, send) || n != 0 || p.due.IsZero() {
			t.Fatal("no startup")
		}
		gap := 9 * time.Millisecond
		pkt = handoffAudio(2, 960, 1)
		switch change {
		case "seq":
			pkt.SequenceNumber++
		case "source":
			pkt.SSRC++
		case "ts":
			pkt.Timestamp += 480
		case "late":
			gap = time.Second
		case "bypass":
			p.bypass(send)
		}
		p.forward(buf, pkt, at.Add(gap), send)
		if !p.due.IsZero() || len(p.pending) != 0 || (change == "error" && n != 1) || (change != "error" && n != 2) {
			t.Fatal(change, n)
		}
	}
}

func TestDirectOpusOnlyAfterPair(t *testing.T) {
	at := time.Now()
	for _, direct := range []bool{true, false} {
		for _, enabled := range []bool{true, false} {
			p := primePair(direct, enabled, at).DirectOpusPolicy(at)
			if (p != nil) != (direct && enabled) {
				t.Fatalf("direct=%t enabled=%t", direct, enabled)
			}
			if p != nil && (p.Caller || !p.Pace) {
				t.Fatal("wrong direction")
			}
		}
	}
}
