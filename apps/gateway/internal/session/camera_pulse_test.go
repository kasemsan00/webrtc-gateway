package session

import (
	"testing"
	"time"
)

func TestCameraPulsePacketContextAndSeparation(t *testing.T) {
	a, b, at := observedPair(t, true)
	src, sink := a.queueVideo.Load(), b.queueVideo.Load()
	var c cameraClock
	feed := func(seq uint16, ts uint32, ms int, mark bool, body ...byte) {
		pkt := h264Packet(seq, ts, mark, body)
		raw, _ := pkt.Marshal()
		c.observe(src, raw, at.Add(time.Duration(ms)*time.Millisecond))
	}
	feed(65534, 1, 0, true, 0x41, 1)
	feed(65535, 3001, 30, false, 0x67, 1)
	feed(0, 3001, 32, false, 0x7c, 0x85, 1)
	if sink.pulse(false).get(at.Add(34*time.Millisecond)) != cameraBuilding || src.pulse(false).get(at.Add(34*time.Millisecond)) != 0 {
		t.Fatal("wrong direction")
	}
	feed(1, 3001, 50, false, 0x7c, 5, 4)
	feed(2, 3001, 132, true, 0x7c, 0x45, 3)
	r := src.leg.camera.Load()
	p := r.Widest
	if p == nil || p.Packets != 4 || p.Payload != 11 || p.Pauses != 2 || p.MaxPause != 82 || p.Span != 102 || p.Before == nil || *p.Before != 30 || r.KeyGaps != 1 {
		t.Fatalf("context %+v", p)
	}
	if sink.pulse(false).get(at.Add(134*time.Millisecond)) != cameraDraining || sink.pulse(false).get(at.Add(230*time.Millisecond)) != 0 || sink.pulse(false).get(at) != 0 {
		t.Fatal("stale key hint")
	}
	feed(3, 6001, 193, false, 0x7c, 0x85, 1)
	feed(4, 6001, 194, true, 0x7c, 0x41, 1)
	if sink.pulse(false).get(at.Add(194*time.Millisecond)) != 0 {
		t.Fatal("mixed fragmented NAL considered complete")
	}
	feed(5, 9001, 228, true, 0x41, 2)
	feed(6, 12001, 299, true, 0x65, 2)
	if m := src.leg.camera.Load(); m.Skipped != 1 || m.Short != 1 || m.Widest != p || p.Span != 102 || p.Payload != 11 {
		t.Fatal(m)
	}
}

func TestPictureClockCameraPulseRecoveryBothWays(t *testing.T) {
	a, b, at := observedPair(t, true)
	for _, v := range [][2]*Session{{a, b}, {b, a}} {
		src, recv := v[0].queueVideo.Load(), v[1]
		var c PictureClock
		var cam cameraClock
		ts := uint32(10000)
		push := func(n int, ms int) {
			pkt := h264Packet(uint16(n), ts, true, []byte{0x41, 3})
			raw, _ := pkt.Marshal()
			cam.track(src, raw, at.Add(time.Duration(ms)*time.Millisecond), false)
		}
		for i := range 12 {
			ts += 1500
			push(i, i*17)
			tm := at.Add(time.Duration(i*17) * time.Millisecond)
			c.Commit(recv, timedPicture(ts, tm, i == 0), tm, 0)
		}
		if src.leg.camera.Load() != nil {
			t.Fatal("disabled metrics published")
		}
		next := c.written.Add(2 * time.Millisecond)
		ts += 1500
		push(12, 189)
		early := timedPicture(ts, next, false)
		wait := c.Delay(recv, early, next)
		if !c.aligned || wait < 4*time.Millisecond || wait > time.Second/120 {
			t.Fatal("60fps budget", wait)
		}
		for _, flag := range []uint32{cameraBuilding, cameraDraining} {
			src.pulse(true).put(next, flag)
			if c.Delay(recv, early, next) != 0 || !c.drain {
				t.Fatal("keyframe delayed")
			}
		}
		src.pulse(true).put(next.Add(-91*time.Millisecond), cameraBuilding)
		if c.Delay(recv, early, next) == 0 || c.aligned || c.drain {
			t.Fatal("expired hint did not fall back")
		}
		src.pulse(true).put(next, 1500)
		c.Delay(recv, early, next)
		c.Commit(recv, early, next.Add(wait), wait)
		keyAt := next.Add(131 * time.Millisecond)
		key := timedPicture(ts+1500, keyAt, true)
		key.FirstIngress = next.Add(20 * time.Millisecond)
		src.pulse(true).put(keyAt, cameraDraining|1500)
		if c.Delay(recv, key, keyAt) != 0 {
			t.Fatal("key delayed")
		}
		c.Commit(recv, key, keyAt, 0)
		ts += 3000
		tm := keyAt.Add(time.Millisecond)
		after := timedPicture(ts, tm, false)
		src.pulse(true).put(tm, 1500)
		if c.Delay(recv, after, tm) > 0 || !c.drain || c.periods.n != 10 {
			t.Fatal("first delta did not drain", c.periods)
		}
		c.Commit(recv, after, tm, 0)
		if c.sample.Drain != 1 || c.sample.Aligned != 1 || c.sample.InGaps != 1 || c.sample.IDRGaps != 1 {
			t.Fatal(c.sample)
		}
	}
}
