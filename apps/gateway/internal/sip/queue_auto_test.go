package sip

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"

	"github.com/pion/rtp"

	"webrtc-sip-gateway/internal/session"
)

func TestQueueAutoPolicyAllDialStrings(t *testing.T) {
	srv := &Server{}
	saved := []QueueNumber{{"001", "single"}}
	c := QueueControls{Detection: "automatic", VideoTiming: true, AdaptiveAudio: true, AgentKeyframe: true, Monitor: true}
	p, err := NewQueuePolicyWithControls(1, saved, c)
	if err != nil {
		t.Fatal(err)
	}
	srv.PublishQueuePolicy(p)
	active := srv.queueHandoffFor("001")
	for _, n := range []string{"001", "9999", "14131", "global-test", "sip:somebody@example.test", "+660012345", "0000000000000000"} {
		if opts := srv.queueHandoffFor(n); opts != active || !opts.automatic || opts.continuous || opts.stretchVideo || !opts.paceAudio {
			t.Fatalf("dial string changed policy: %+v", opts)
		}
	}
	c.Detection = "disabled"
	p, _ = NewQueuePolicyWithControls(2, saved, c)
	srv.PublishQueuePolicy(p)
	if srv.queueHandoffFor("001") != (queueHandoffOptions{}) || !active.automatic {
		t.Fatal("disabled mode or snapshot")
	}
	c.Detection = "manual"
	p, _ = NewQueuePolicyWithControls(3, saved, c)
	srv.PublishQueuePolicy(p)
	if !srv.queueHandoffFor("001").stretchVideo || srv.queueHandoffFor("1").stretchVideo {
		t.Fatal("manual overrides")
	}
}

func TestQueueAutoClipCadenceAndDirectBypass(t *testing.T) {
	for _, tc := range []struct {
		name      string
		step      uint32
		wall      time.Duration
		wait, off bool
	}{
		{"direct-30", 3000, 33333333, false, false}, {"direct-60", 1500, 16666666, false, false},
		{"direct-10", 9000, 100 * time.Millisecond, false, false}, {"one-idr-many-fragments", 0, 0, false, false},
		{"clip", 3600, time.Millisecond, true, false}, {"clip-disabled-timing", 3600, time.Millisecond, true, true},
		{"1khz", 40, 40 * time.Millisecond, true, false}, {"8khz", 320, 40 * time.Millisecond, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &session.Session{}
			s.WatchCallFlow(true, true, false)
			q := newVideoQueue(128)
			a := &autoPrompt{sess: s, disabled: tc.off}
			q.prompt = &promptVideo{continuous: true, auto: a}
			start := time.Now()
			for i := 0; i < 15; i++ {
				nal := byte(1)
				if i == 0 {
					nal = 9
				}
				if i == 1 {
					nal = 7
				}
				ts := uint32(0xfffff000) + uint32(i)*tc.step
				p := handoffFrame(start.Add(time.Duration(i)*tc.wall), ts, 12, nal, true)
				binary.BigEndian.PutUint16(p.data[2:], uint16(65530+i))
				q.push(p, true)
				if !tc.wait || tc.off {
					got, ok, _ := q.pop(func(time.Time) bool { return false })
					if !ok || keyFor(got).ts != ts || q.prompt != nil && q.prompt.timer != nil {
						t.Fatalf("buffered direct/disabled frame %d", i)
					}
				}
			}
			if s.QueueWaiting() != tc.wait || a.pacing != (tc.wait && !tc.off) {
				t.Fatalf("wait=%v pacing=%v", s.QueueWaiting(), a.pacing)
			}
			if a.pacing {
				next := handoffFrame(start.Add(50*time.Millisecond), 5412600, 12, 5, true)
				q.push(next, true)
				got, ok, _ := q.pop(func(time.Time) bool { return false })
				if !ok || keyFor(got).ts != 5412600 || q.prompt != nil {
					t.Fatal("new camera delayed")
				}
			}
		})
	}
}
func TestQueueAutoBurstUsesOnlyExistingFrames(t *testing.T) {
	s := &session.Session{}
	s.WatchCallFlow(true, true, false)
	q := newVideoQueue(128)
	q.prompt = &promptVideo{continuous: true, auto: &autoPrompt{sess: s}}
	start := time.Now()
	for i := 0; i < 27; i++ {
		nal := byte(1)
		if i == 0 {
			nal = 5
		}
		p := handoffFrame(start.Add(time.Duration(i)*time.Millisecond), uint32(5400+i*3600), 13, nal, true)
		binary.BigEndian.PutUint16(p.data[2:], uint16(i))
		q.push(p, true)
		if i < 4 {
			if _, ok, _ := q.pop(func(time.Time) bool { return false }); !ok {
				t.Fatal("evidence must precede buffering")
			}
		}
	}
	if !s.QueueWaiting() || !q.prompt.auto.pacing {
		t.Fatal("missed 27-frame file")
	}
	if _, ok, _ := q.pop(func(time.Time) bool { return true }); ok || q.prompt.timer == nil {
		t.Fatal("did not schedule remaining frames")
	}
	if q.count != 23 {
		t.Fatal("dropped or duplicated frames")
	}
	q.prompt.timer.Stop()
}
func TestQueueAutoSourceSignals(t *testing.T) {
	s := &session.Session{}
	s.WatchCallFlow(true, true, false)
	origin := netip.MustParseAddrPort("192.0.2.1:12000")
	moved := netip.MustParseAddrPort("192.0.2.1:13000")
	start := time.Now()
	regular := queueSource{at: start, firstTS: 5400, steps: 26}
	if !regular.promptReset(99000, 5412600, start.Add(7*time.Second)) || regular.promptReset(99000, 729000, start.Add(7*time.Second)) ||
		regular.promptReset(99000, 5412600, start.Add(20*time.Millisecond)) {
		t.Fatal("gap evidence")
	}
	v := queueSource{addr: origin, at: start}
	change := func(seq uint16, ts uint32, addr netip.AddrPort) string {
		p := &rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: ts}}
		return v.change(s, p, addr, start.Add(time.Millisecond*40), 1000, 99000, true)
	}
	if change(1001, 500000, origin) != "" {
		t.Fatal("no queue evidence")
	}
	s.DetectQueuePrompt(false)
	for _, tc := range []struct {
		seq  uint16
		ts   uint32
		addr netip.AddrPort
		want string
	}{
		{1001, 102000, moved, ""}, {999, 96000, origin, ""}, {1000, 99000, origin, ""},
		{1001, 5412600, origin, "timestamp-jump"}, {1001, 459000, origin, "timestamp-jump"},
		{2, 147000, moved, "sequence-restart"}, {1002, 102000, origin, ""},
	} {
		if got := change(tc.seq, tc.ts, tc.addr); got != tc.want {
			t.Fatalf("%+v got %q", tc, got)
		}
	}
	if sipVideoTimestampJumped(true, 99000, 96000) || sipVideoTimestampJumped(true, 0xffffff00, 2700) {
		t.Fatal("reorder or wrap")
	}
}
func TestQueueAutoAudioOnlyNegotiatedBursts(t *testing.T) {
	for _, pt := range []uint8{107, 111, 117} {
		s := &session.Session{}
		s.WatchCallFlow(true, true, false)
		s.SetSIPOpusPT(pt)
		var probe audioProbe
		start := time.Now()
		next := func(seq uint16, ts uint32, d time.Duration, typ uint8, toc byte) *promptAudio {
			p := handoffAudio(seq, ts, 11)
			p.PayloadType = typ
			p.Payload[0] = toc
			return probe.observe(s, p, p.PayloadType == s.GetSIPOpusPT(), start.Add(d))
		}
		for i := 0; i < 4; i++ {
			if next(uint16(i), uint32(48*i), 0, pt, 0xf8) != nil {
				t.Fatal("held direct")
			}
		}
		s.DetectQueuePrompt(false)
		for i := 0; i < 4; i++ {
			if next(uint16(i+4), uint32(960*i), time.Duration(i)*20*time.Millisecond, pt, 0xf8) != nil {
				t.Fatal("held regular audio")
			}
		}
		for i := 0; i < 4; i++ {
			if next(uint16(i+8), uint32(4800+i*48), time.Millisecond*80, 109, 0xf8) != nil {
				t.Fatal("unknown PT")
			}
		}
		if next(12, 7000, 81*time.Millisecond, pt, 0xf0) != nil {
			t.Fatal("unsupported ptime")
		}
		next(13, 100000, 100*time.Millisecond, pt, 0xf8)
		pacing := next(14, 100048, 101*time.Millisecond, pt, 0xf8)
		if pacing == nil {
			t.Fatalf("missed burst PT %d", pt)
		}
		pkt := handoffAudio(14, 100048, 11)
		data, _ := pkt.Marshal()
		pacing.forward(data, pkt, start.Add(101*time.Millisecond), func([]byte) bool { t.Fatal("too early"); return false })
		b := pacing.pop(start.Add(121 * time.Millisecond))
		if b == nil || binary.BigEndian.Uint32(b[4:]) != 100960 {
			t.Fatal("wrong Opus timeline")
		}
	}
}

func TestQueueShortVideoWriteCannotOpenGate(t *testing.T) {
	now := time.Now()
	sess := &session.Session{ID: "partial", VideoAUNormalizeEnabled: true, SwitchGeneration: 1}
	sess.WatchCallFlow(false, true, false)
	sess.NoteQueueSource("ssrc", now)
	sess.StartSwitchVideoGate(1, now, "ssrc")
	got := writeNormalizedVideoAccessUnit(sess, normalizedVideoAU(1, true, true, 6), now, func(b []byte) (int, error) { return len(b) - 1, nil })
	if got.emitted || got.gateReleased || !sess.IsSwitchVideoGateActive() {
		t.Fatal("partial delivery")
	}
}
