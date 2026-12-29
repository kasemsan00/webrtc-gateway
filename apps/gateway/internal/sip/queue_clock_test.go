package sip

import (
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"github.com/pion/rtp"
	"webrtc-sip-gateway/internal/session"
)

func TestQueueBurstClockAndPreemption(t *testing.T) {
	// 123 packets in a 963ms prompt can arrive in one scheduler tick on
	// an image with a different file playback timebase. No catch-up burst.
	q := newVideoQueue(128)
	start := time.Now().Add(time.Second)
	var ahead, late int
	live := false
	q.prompt = &promptVideo{continuous: true, timing: promptTiming{report: func(hz uint32, a, b int) { ahead, late = a, b }, live: func() bool { return live }}}
	origin := uint32(0xffffe500)
	for i := 0; i < 123; i++ {
		kind := byte(1)
		if i == 0 {
			kind = 7
		}
		if q.push(handoffFrame(start, origin+uint32(i/4)*2880, 31, kind, i%4 == 3 || i == 122), true) {
			t.Fatal("unnecessary drop")
		}
	}
	if ahead != 960 || late != 0 || q.count != 123 {
		t.Fatalf("lead=%d late=%d packets=%d", ahead, late, q.count)
	}
	for i, x := range q.frames {
		due := q.prompt.rollingDue(x.packets[0])
		want := start.Add(rollingLead + time.Duration(i)*32*time.Millisecond)
		if !due.Equal(want) {
			t.Fatalf("frame %d %s / %s", i, due, want)
		}
	}
	if _, ok, _ := q.pop(func(time.Time) bool { return false }); ok {
		t.Fatal("burst was not held")
	}
	// Explicit PBX handover while SSRC and clock remain continuous.
	live = true
	q.push(handoffFrame(time.Now(), origin+90000, 31, 5, true), true)
	p, ok, _ := q.pop(func(time.Time) bool { return false })
	if !ok || q.prompt != nil || q.count != 0 || keyFor(p).ts != origin+90000 {
		t.Fatal("agent blocked by backlog")
	}
}

func TestQueueClockIdentification(t *testing.T) {
	for _, in := range []struct{ hz, step uint32 }{{1000, 40}, {8000, 320}, {90000, 3600}} {
		start := time.Now().Add(-4 * time.Second)
		q := newVideoQueue(128)
		sess := &session.Session{}
		sess.WatchCallFlow(false, true, true)
		q.prompt = &promptVideo{continuous: true, timing: promptTiming{report: sess.NoteQueueClock}}
		origin := uint32(0xffffff50)
		var last uint32
		for n := 0; n < 22; n++ {
			at := start.Add(time.Duration(40*n+n%2) * time.Millisecond)
			raw := origin + uint32(n)*in.step
			for part := 0; part < 2; part++ {
				nal := byte(1)
				if n == 0 && part == 0 {
					nal = 7
				}
				p := handoffFrame(at, raw, 9, nal, part == 1)
				sess.NoteFlowPacket(len(p.data), at)
				q.push(p, true)
				p, ok, _ := q.pop(func(time.Time) bool { return false })
				if !ok {
					t.Fatal("missing frame")
				}
				stamp := keyFor(p).ts
				if part == 1 && stamp != last {
					t.Fatal("split timestamp")
				}
				if part == 0 && n >= 6 && stamp-last != 3600 {
					t.Fatalf("input %d frame %d delta %d", in.hz, n, stamp-last)
				}
				if (in.hz == 90000 || n < 5) && stamp != raw {
					t.Fatal("rewritten before evidence")
				}
				last = stamp
			}
		}
		want := in.hz
		if want == 90000 {
			want = 0
		}
		if q.prompt.timing.hz != want || q.prompt.timing.late != 0 {
			t.Fatalf("clock %#v", q.prompt.timing)
		}
		// The PBX may move from a misconfigured prompt to a correctly clocked MOH generator.
		next := handoffFrame(start.Add(880*time.Millisecond), origin+21*in.step+3600, 9, 7, true)
		q.push(next, true)
		if keyFor(next).ts-last != 3600 {
			t.Fatal("new 90kHz player incorrectly scaled")
		}
		agent := handoffFrame(time.Now(), 760000, 19, 5, true)
		q.push(agent, true)
		p, ok, _ := q.pop(func(time.Time) bool { return false })
		if !ok || q.prompt != nil || keyFor(p).ts != 760000 {
			t.Fatal("agent timestamp changed")
		}
	}
}

func TestQueueLateClockDoesNotAddDelay(t *testing.T) {
	start := time.Now().Add(-3 * time.Second)
	q := newVideoQueue(128)
	q.prompt = &promptVideo{continuous: true}
	for i := 0; i < 7; i++ {
		nal := byte(1)
		if i == 0 {
			nal = 7
		}
		x := handoffFrame(start.Add(time.Duration(i)*320*time.Millisecond), uint32(i)*3600, 71, nal, true)
		q.push(x, true)
		if i > 0 && !q.prompt.rollingDue(x).Equal(x.arrived) {
			t.Fatal("source already late")
		}
	}
	if q.prompt.timing.late != 1680 || q.prompt.timing.hz != 0 {
		t.Fatal("incorrectly rescaled slow PBX")
	}
}

func TestQueueClockRejectsInconsistentAndInvalidInputs(t *testing.T) {
	start := time.Now().Add(-time.Second)
	q := newVideoQueue(128)
	q.prompt = &promptVideo{continuous: true}
	for i := 0; i < 13; i++ {
		kind := byte(1)
		if i == 0 {
			kind = 7
		}
		// Average 8k, but half of the packets were received in bursts.
		p := handoffFrame(start.Add(time.Duration(i/2)*80*time.Millisecond), uint32(i)*320, 2, kind, true)
		q.push(p, true)
		if keyFor(p).ts != uint32(i)*320 {
			t.Fatal("false detection")
		}
	}
	for _, b := range [][]byte{nil, {0x80}, make([]byte, 12), {0x90, 96, 0, 1, 0, 0, 0, 2, 0, 0, 0, 3, 0xb, 0, 255, 255}, {0xa0, 96, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 7, 0, 0, 255}} {
		if promptSPS(b) {
			t.Fatal("malformed SPS")
		}
	}
	for _, nal := range [][]byte{{0x67, 1, 2, 3}, {24, 0, 4, 0x67, 1, 2, 3}, {28, 0x87, 1, 2}} {
		h := rtp.Header{Version: 2, PayloadType: 102, SSRC: 3, CSRC: []uint32{1}}
		if err := h.SetExtension(1, []byte{8, 9}); err != nil {
			t.Fatal(err)
		}
		p := rtp.Packet{Header: h, Payload: nal}
		b, _ := p.Marshal()
		if !promptSPS(b) {
			t.Fatal("extension candidate")
		}
		binary.BigEndian.PutUint16(b[18:], 65535)
		if promptSPS(b) {
			t.Fatal("broken extension length")
		}
	}
}

func TestQueueClockStandardFrameRates(t *testing.T) {
	// Seconds per frame as a rational. Fractional frame rates alternate
	// between adjacent RTP deltas. A timestamp wrap must not change timing.
	for _, rate := range [][2]uint32{{5, 1}, {10, 1}, {15, 1}, {24, 1}, {25, 1}, {30000, 1001}, {30, 1}, {50, 1}, {60000, 1001}, {60, 1}} {
		start := time.Unix(10000, 0)
		v := &promptVideo{started: start, continuous: true}
		for i := uint32(0); i < 75; i++ {
			step := i * rate[1] * promptClock / rate[0]
			stamp := uint32(0xfffffb00) + step
			arrived := start.Add(time.Duration(step) * time.Second / promptClock)
			p := handoffFrame(arrived, stamp, 5, 7, true)
			v.observeTime(p, stamp)
			if v.timing.hz != 0 || keyFor(p).ts != stamp || v.timing.late != 0 || v.timing.early != 0 {
				t.Fatalf("unexpected correction at %v fps, frame %d", rate, i)
			}
		}
	}
}

func TestQueueClockSameSSRCBackToStandard(t *testing.T) {
	// A PBX can change from a misclocked intro to a normal 50/60 fps
	// generator without changing the SSRC or resetting the timestamp.
	for _, fps := range []uint32{5, 10, 15, 25, 30, 50, 60} {
		start := time.Unix(10000, 0)
		v := &promptVideo{started: start, continuous: true}
		raw := uint32(0xfffffbb0)
		var last uint32
		for n := 0; n <= 10; n++ {
			if n > 0 {
				raw += 320
			}
			p := handoffFrame(start.Add(time.Duration(n)*40*time.Millisecond), raw, 7, 1, true)
			v.observeTime(p, raw)
			last = keyFor(p).ts
		}
		if v.timing.hz != 8000 {
			t.Fatal("missing 8 kHz evidence")
		}
		// A real 200 ms gap at 8 kHz should keep its scale, even with
		// an RTP delta similar to 60 fps.
		raw += 1600
		gap := handoffFrame(start.Add(600*time.Millisecond), raw, 7, 1, true)
		v.observeTime(gap, raw)
		if keyFor(gap).ts-last != 18000 || v.timing.hz != 8000 {
			t.Fatal("a gap was mistaken for a change of clock")
		}
		last = keyFor(gap).ts
		for i := uint32(1); i <= 4; i++ {
			raw += promptClock / fps
			at := start.Add(600*time.Millisecond + time.Duration(i)*time.Second/time.Duration(fps))
			kind := byte(1)
			if i == 1 {
				kind = 7
			}
			p := handoffFrame(at, raw, 7, kind, true)
			v.observeTime(p, raw)
			if delta := keyFor(p).ts - last; delta != promptClock/fps {
				t.Errorf("%d fps returned to normal, got RTP delta %d", fps, delta)
				break
			}
			last = keyFor(p).ts
		}
	}
}

// Measure only the extra per-frame timing work on an already allocated RTP
// buffer. The caller owns the UDP buffer and has already parsed the header.
func BenchmarkQueuePromptTiming(b *testing.B) {
	start := time.Unix(10000, 0)
	packet := handoffFrame(start, 0, 42, 7, true)
	var v promptVideo
	var frame uint32
	b.ReportAllocs()
	for b.Loop() {
		if frame == 0 {
			v = promptVideo{started: start, continuous: true}
		}
		stamp := uint32(0xfffffbb0) + frame*3600
		binary.BigEndian.PutUint32(packet.data[4:], stamp)
		packet.arrived = start.Add(time.Duration(frame) * 40 * time.Millisecond)
		v.observeTime(packet, stamp)
		_ = v.rollingDue(packet)
		frame = (frame + 1) % 25
	}
}

// At fractional frame rates an 8 kHz writer alternates between adjacent
// integers. Rounding each frame independently loses ticks on every loop.
func TestQueueClockFractionalAndDelayedFragments(t *testing.T) {
	for _, src := range []struct{ rate, fps uint32 }{{1000, 5}, {1000, 30}, {8000, 30}, {8000, 60}} {
		t.Run(fmt.Sprintf("%dHz_%dfps", src.rate, src.fps), func(t *testing.T) {
			start := time.Unix(10000, 0)
			v := &promptVideo{started: start, continuous: true}
			origin := uint32(0xfffffb22)
			var pivot, raw, stamp uint32
			var times [32]uint32
			var mapped [32]uint32
			send := func(at time.Time, ts uint32) uint32 {
				p := handoffFrame(at, ts, 5, 1, true)
				v.observeTime(p, ts)
				return keyFor(p).ts
			}
			for i := uint32(0); i <= src.fps*40; i++ {
				at := start.Add(time.Duration(i) * time.Second / time.Duration(src.fps))
				ts := origin + i*src.rate/src.fps
				before := v.timing.hz
				out := send(at, ts)
				if before == 0 && v.timing.hz == src.rate {
					pivot = raw
				}
				if i >= src.fps*2 && v.timing.hz != src.rate {
					t.Fatalf("missed clock %d, frame %d", src.rate, i)
				}
				if v.timing.hz != 0 {
					want := pivot + uint32(uint64(ts-pivot)*promptClock/uint64(src.rate))
					if out != want {
						t.Fatalf("mapped at %d: %d want %d", i, out, want)
					}
				}
				if i > 2 && (i < 30 || i%60 == 0) {
					j := (i - 2) % 32
					if got := send(at.Add(time.Millisecond), times[j]); got != mapped[j] {
						t.Fatalf("late frame %d after %d: %d want %d", i-2, i, got, mapped[j])
					}
				}
				times[i%32], mapped[i%32] = ts, out
				raw, stamp = ts, out
			}
			next := start.Add(40*time.Second + time.Second/30)
			if out := send(next, raw+3000); out != stamp+3000 {
				t.Fatal("standard clock did not resume")
			}
			j := (src.fps*40 - 1) % 32
			if out := send(next.Add(time.Millisecond), times[j]); out != mapped[j] {
				t.Fatal("late fragment changed at handoff")
			}
			if out := send(next.Add(time.Second/30), raw+6000); out != stamp+6000 {
				t.Fatal("late fragment shifted the live reference")
			}
		})
	}
}

func TestQueuePromptSPSWithLeadingDelimiter(t *testing.T) {
	for _, tc := range []struct {
		nal   []byte
		valid bool
	}{
		{[]byte{24, 0, 2, 9, 0xf0, 0, 4, 0x67, 1, 2, 3}, true},
		{[]byte{24, 0, 3, 6, 1, 2, 0, 4, 0x67, 1, 2, 3}, true},
		{[]byte{24, 0, 0, 0, 4, 0x67, 1, 2, 3}, false},
		{[]byte{24, 0, 2, 5, 1, 0, 4, 0x67, 1, 2, 3}, false},
		{[]byte{24, 0, 2, 9, 0xf0, 0, 4, 0x67, 1, 2}, false},
	} {
		p := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 102, SSRC: 2}, Payload: tc.nal}
		raw, _ := p.Marshal()
		if got := promptSPS(raw); got != tc.valid {
			t.Errorf("nal %v: detected=%t", tc.nal, got)
		}
	}
}

// Frame timing and packet counts only, taken from waiting_short_1s_timed22.
// The first picture includes SPS/PPS. The 28 following pictures have four
// packets each. The varying intervals and marker boundaries matter here.
func TestQueueClockWaitingPromptMatrix(t *testing.T) {
	deltas := [...]uint32{
		0, 2430, 3240, 2430, 2430, 3240, 2430, 2430, 3240, 2430, 2430, 3240, 2430,
		5670, 2430, 5670, 4860, 3240, 4860, 3240, 2430, 2430, 3240, 2430, 2430, 3240, 2430, 2430, 3240,
	}
	for _, tt := range []struct {
		name                string
		fileHz, schedulerHz uint32
	}{
		{"file_1k", 1000, 1000},
		{"file_8k", 8000, 8000},
		{"file_44k1", 44100, 44100},
		{"file_48k", 48000, 48000},
		{"file_90k", 90000, 90000},
		{"legacy_burst", 1000, 90000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			q := newVideoQueue(128)
			q.prompt = &promptVideo{continuous: true}
			start := time.Unix(10000, 0)
			origin := uint32(0xfffffb12)
			var ticks uint32
			arrived := start
			for i, delta := range deltas {
				// Model the file reader's next interval and Asterisk's
				// integer milliseconds. Do not change outgoing RTP deltas.
				samples := uint64(delta) * uint64(tt.fileHz) / promptClock
				arrived = arrived.Add(time.Duration(samples/uint64(tt.schedulerHz/1000)) * time.Millisecond)
				ticks += delta
				fragments := 4
				if i == 0 {
					fragments = 11
				}
				for j := 0; j < fragments; j++ {
					kind := byte(1)
					if i == 0 && j == 0 {
						kind = 7
					}
					if q.push(handoffFrame(arrived, origin+ticks, 77, kind, j == fragments-1), true) {
						t.Fatal("dropped prompt packet")
					}
				}
				if len(q.frames) != i+1 || !q.frames[i].closed || len(q.frames[i].packets) != fragments {
					t.Fatalf("split frame %d", i)
				}
				for _, p := range q.frames[i].packets {
					due := q.prompt.rollingDue(p)
					expected := start.Add(rollingLead + time.Duration(ticks)*time.Second/promptClock)
					if !due.Equal(expected) || keyFor(p).ts != origin+ticks {
						t.Fatalf("frame %d due %s want %s", i, due, expected)
					}
				}
			}
			c := q.prompt.timing
			if ticks != 86670 || len(q.frames) != 29 || q.count != 123 || c.hz != 0 || c.late != 0 {
				t.Fatalf("unexpected prompt %d packets, %d ticks, %+v", q.count, ticks, c)
			}
			if tt.fileHz == tt.schedulerHz {
				if arrived.Sub(start) != 963*time.Millisecond || c.early != 0 {
					t.Fatal("normal file timing changed")
				}
			} else if !arrived.Equal(start) || c.early != 963 {
				t.Fatal("missed legacy burst")
			}
		})
	}
}

// A 1,600-tick delta at a 200 ms arrival interval is compatible both with
// an 8 kHz writer at 5 fps and a stalled 90 kHz player. Leave it alone.
// Ordinary 90 kHz streams with losses or jitter must also stay unchanged.
func TestQueueClockPreservesAmbiguousAndLossyInput(t *testing.T) {
	for _, tc := range []struct {
		step     uint32
		interval time.Duration
	}{
		{1600, 200 * time.Millisecond},
		{1500, time.Second / 60},
		{3003, 1001 * time.Second / 30000},
		{9000, 100 * time.Millisecond},
	} {
		start := time.Unix(10000, 0)
		v := &promptVideo{started: start, continuous: true}
		origin := uint32(0xfffff112)
		for i := uint32(0); i <= 72; i++ {
			if i > 8 && i%7 == 0 {
				continue
			}
			raw := origin + i*tc.step
			at := start.Add(time.Duration(i)*tc.interval + time.Duration(i%3)*time.Millisecond)
			p := handoffFrame(at, raw, 9, 1, true)
			v.observeTime(p, raw)
			if keyFor(p).ts != raw || v.timing.hz != 0 {
				t.Fatalf("offset applied to step %d at frame %d", tc.step, i)
			}
		}
		if tc.step == 1600 && v.timing.late == 0 {
			t.Fatal("late source was not flagged")
		}
	}
}
