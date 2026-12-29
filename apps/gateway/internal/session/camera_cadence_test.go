package session

import (
	"testing"
	"time"
)

func TestCameraCadenceWebRTCHolesAndRollover(t *testing.T) {
	s, _, at := observedPair(t, true)
	v := s.flow()
	var c cameraClock
	feed := func(seq uint16, ts uint32, ms int, p []byte, end bool) {
		pkt := h264Packet(seq, ts, end, p)
		b, err := pkt.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		c.observe(v, b, at.Add(time.Duration(ms)*time.Millisecond))
	}
	feed(65534, 0xfffff100, 0, []byte{0x67, 2}, false)
	feed(65535, 0xfffff100, 10, []byte{0x7c, 0x85, 1}, false)
	feed(0, 0xfffff100, 43, []byte{0x7c, 0x45, 1}, true)
	feed(0, 0xfffff100, 45, []byte{0x7c, 0x45, 1}, true)
	feed(1, 2000, 83, []byte{0x41, 2}, true)
	feed(2, 5000, 195, []byte{0x78, 0, 2, 0x65, 1}, true)
	m := v.leg.snapshot().Camera
	if m == nil || m.FirstIDRSpan != 43 || m.MaxIDRPackets != 3 || m.IDRs != 2 || m.CloseIDRs != 1 || m.Pictures != 3 || m.Intervals != 2 || m.MaxGap != 112 || m.Gaps != 1 {
		t.Fatal(m)
	}
	feed(4, 8000, 305, []byte{0x41, 2}, true)
	feed(5, 11000, 405, []byte{0x7c, 0x45, 1}, true)
	feed(6, 14000, 500, []byte{0x7c, 0x85, 1}, false)
	feed(7, 17000, 800, []byte{0x65, 2}, true)
	m = v.leg.snapshot().Camera
	if m.Skipped != 3 || m.IDRs != 3 || m.Intervals != 2 || m.MaxGap != 112 {
		t.Fatal(m)
	}
	if s.queueSnapshot().Playout.Caller.Camera != m {
		t.Fatal("snapshot")
	}
	if v := flowValues(s.queueSnapshot(), true); v[flowCameraGap] != 112 || v[flowCameraSpan] != 43 {
		t.Fatal(v)
	}
	if v := flowValues(s.queueSnapshot(), false); v[flowCameraGap] != -1 {
		t.Fatal(v)
	}
}

func TestCameraCadenceQueuePromptExcluded(t *testing.T) {
	a, b, at := observedPair(t, false)
	var c cameraClock
	p, _ := h264Packet(1, 9000, true, []byte{0x65, 1}).Marshal()
	c.observe(a.flow(), p, at)
	if a.flow().leg.camera.Load() != nil {
		t.Fatal("unpaired prompt")
	}
	a.NoteQueueSource("ssrc", at)
	c.observe(b.queueVideo.Load(), p, at.Add(time.Second))
	if v := flowValues(a.queueSnapshot(), false); v[flowCameraSpan] != 0 || v[flowCameraGap] != -1 {
		t.Fatal(v)
	}
}
func TestLiveFramesOptionalCadenceBounds(t *testing.T) {
	a, b, at := observedPair(t, true)
	b.NotePictureWritten(172, true, at, at)
	p := b.RecordPlayout(true, nil, nil, at.Add(time.Second))
	if p == nil || !p.PaceVideo {
		t.Fatal("probe", p)
	}
	now := at.Add(2 * time.Second)
	b.RecordPlayout(true, &FrameReceipt{At: p.At, Age: 1750, Elapsed: 980, RTP: 172}, nil, now)
	n, d, buffer := uint32(66), uint32(4), uint32(25)
	good := FrameCadence{Short: 2, Long: 1, RTP: 1, Receive: 1, Local: 1, Display: 15, DisplayGaps: 2, Decode: &d, P95: &n, Buffer: &buffer, Requested: 34}
	v := LiveFrames{At: p.At, Intervals: 30, MaxGap: 120, Cadence: &good}
	for _, f := range []func(*FrameCadence){
		func(c *FrameCadence) { c.Long = 0 },
		func(c *FrameCadence) { c.DisplayGaps = 16 },
		func(c *FrameCadence) { c.RTP = 2 },
		func(c *FrameCadence) { c.Short = ^uint32(0) },
		func(c *FrameCadence) { c.Local = ^uint32(0) },
		func(c *FrameCadence) { c.P95 = &d },
		func(c *FrameCadence) { c.Requested = 200 },
		func(c *FrameCadence) { c.Requested = 16 },
		func(c *FrameCadence) { c.Requested = 43 },
		func(c *FrameCadence) { c.ArrivalDisplay = 2 },
		func(c *FrameCadence) { c.ArrivalLong = 1 },
	} {
		x := good
		f(&x)
		v.Cadence = &x
		b.RecordLiveFrames(&v, now)
		if b.queueSnapshot().Playout.Recipient.Live != nil {
			t.Fatal(x)
		}
	}
	v.Cadence = &good
	if good.validated(&v, nil, 2000, false) != nil {
		t.Fatal("pacing off")
	}
	b.RecordLiveFrames(&v, now)
	n, d, buffer = 81, 6, 1
	good.RTP = 0
	v.Intervals++
	b.RecordLiveFrames(&v, now)
	l := b.queueSnapshot().Playout.Recipient.Live
	if l == nil || l.Intervals != 30 || l.Cadence == nil || l.Cadence.RTP != 1 || *l.Cadence.Buffer != 25 || *l.Cadence.Decode != 4 {
		t.Fatal(l)
	}
	if x := flowValues(a.queueSnapshot(), true); x[flowLiveP95] != 66 {
		t.Fatal(x)
	}
}

func TestPictureClockIrregularCameraAndAudioDeadline(t *testing.T) {
	_, s, at := observedPair(t, true)
	var c PictureClock
	ts := uint32(0xffffd000)
	c.Commit(s, timedPicture(ts, at, true), at, 0)
	for _, step := range []uint32{3000, 1800, 4200, 3000, 900, 5100, 3000, 3000, 3000, 3000} {
		at = at.Add(33 * time.Millisecond)
		ts += step
		c.Commit(s, timedPicture(ts, at, false), at, 0)
	}
	tm := at.Add(10 * time.Millisecond)
	early := timedPicture(ts+3000, tm, false)
	if wait := c.Delay(s, early, tm); wait != 16*time.Millisecond {
		t.Fatal(wait)
	}
	s.pacing.audioDue.Store(tm.Add(16 * time.Millisecond).UnixNano())
	if wait := c.Delay(s, early, tm); wait != 13*time.Millisecond {
		t.Fatal(wait)
	}
	if wait := c.Delay(s, timedPicture(ts+3000, at.Add(34*time.Millisecond), false), at.Add(34*time.Millisecond)); wait != 0 {
		t.Fatal("late", wait)
	}
	c.Commit(s, timedPicture(ts+3000, at.Add(120*time.Millisecond), false), at.Add(120*time.Millisecond), 0)
	if c.periods.step(3000) != 0 {
		t.Fatal("gap")
	}
	for range 10 {
		c.periods.add(4500, 50*time.Millisecond)
	}
	if c.periods.step(4500) != 0 {
		t.Fatal("slow rate")
	}
}
