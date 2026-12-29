package session

import (
	"github.com/pion/rtp"
	"testing"
	"time"
)

func timedPicture(ts uint32, at time.Time, key bool) NormalizedH264AccessUnit {
	return NormalizedH264AccessUnit{IsIDR: key, ParameterSetsReady: key, SourceTimestamp: ts,
		FirstIngress: at.Add(-time.Millisecond), LastIngress: at, Packets: []*rtp.Packet{{Header: rtp.Header{SSRC: 123, Timestamp: ts}}}}
}

func TestTimedVideoReorderKeepsArrivalOfLateFragment(t *testing.T) {
	at := time.Now()
	var seen []NormalizedH264AccessUnit
	n := NewH264AccessUnitNormalizer(H264AccessUnitNormalizerConfig{}, func(au NormalizedH264AccessUnit) { seen = append(seen, au) })
	b := NewTimedVideoReorderBuffer("test", func(raw []byte, _ bool, arrival time.Time) {
		p := new(rtp.Packet)
		if err := p.Unmarshal(raw); err != nil {
			t.Error(err)
			return
		}
		n.PushAt(p, arrival)
	})
	defer b.Drain()
	for _, item := range []struct {
		seq  uint16
		flag byte
		ms   int
	}{{100, 0x85, 0}, {102, 0x45, 12}, {101, 0x05, 25}} {
		p := h264Packet(item.seq, 9000, item.seq == 102, []byte{0x7c, item.flag, 0x11})
		raw, _ := p.Marshal()
		b.PushAt(item.seq, raw, true, at.Add(time.Duration(item.ms)*time.Millisecond))
	}
	if len(seen) != 1 || !seen[0].IsIDR || seen[0].FirstIngress != at || seen[0].LastIngress != at.Add(25*time.Millisecond) {
		t.Fatal("used marker arrival or reorder time", seen)
	}
}

func TestPictureClockSmoothsOnlyEarlyLivePictures(t *testing.T) {
	_, s, at := observedPair(t, true)
	c := PictureClock{}
	ts := uint32(0xffffd100)
	for i := range 12 {
		pic := timedPicture(ts, at, i == 0)
		if wait := c.Delay(s, pic, at); wait != 0 {
			t.Fatal("startup or steady frame delayed")
		}
		c.Commit(s, pic, at, 0)
		ts += 3000
		at = at.Add(33 * time.Millisecond)
	}
	last := c.written
	early := last.Add(10 * time.Millisecond)
	pic := timedPicture(ts, early, false)
	if v := c.Delay(s, pic, early); v != maxPictureLead {
		t.Fatal("early packet not bounded", v)
	}
	if v := c.Delay(s, pic, early.Add(9*time.Millisecond)); v != 7*time.Millisecond {
		t.Fatal("did not debit assembly", v)
	}
	if v := c.Delay(s, pic, early.Add(20*time.Millisecond)); v != 0 {
		t.Fatal("stale")
	}
	key := timedPicture(ts, early, true)
	if c.Delay(s, key, early) != 0 {
		t.Fatal("delayed IDR")
	}
	for _, ticks := range []uint32{0, 100, 7000, 0xffffff00} {
		bad := timedPicture(c.ts+ticks, early, false)
		if c.Delay(s, bad, early) != 0 {
			t.Fatal("irregular step")
		}
	}
	s.pacing.rate.Store(250000)
	s.pacing.expires.Store(early.Add(time.Second).UnixNano())
	if c.Delay(s, pic, early) > 0 {
		t.Fatal("double pacing")
	}
	s.pacing.rate.Store(0)
	off := DefaultBandwidth()
	off.Pacing = false
	s.bandwidth.snapshot.Store(&off)
	if c.Delay(s, pic, early) > 0 {
		t.Fatal("disabled pacing")
	}
	s.bandwidth.snapshot.Store(nil)
	c.Commit(s, pic, early.Add(maxPictureLead), maxPictureLead)
	late := timedPicture(ts+3000, early.Add(134*time.Millisecond), true)
	late.FirstIngress = late.LastIngress.Add(-91 * time.Millisecond)
	c.Commit(s, late, late.LastIngress.Add(2*time.Millisecond), 0)
	v := s.queueVideo.Load().leg.snapshot().Pictures
	if v == nil || v.IDRs != 2 || v.InGaps != 1 || v.OutGaps != 1 || v.IDRGaps != 1 || !v.PeakIDR || v.PeakIn != 134 || v.MaxOut != 120 || v.MaxIDRSpan != 91 || v.PeakLocal != 2 || v.PeakStep != 33.333 || v.Paced != 1 || v.MaxHold != 16 {
		t.Fatal(v)
	}
	s.ResetMediaState()
	if c.Delay(s, pic, early) != 0 {
		t.Fatal("carried delay")
	}
}

func TestPictureClockExcludesQueuePromptAndUnconfirmedSources(t *testing.T) {
	a, _, at := observedPair(t, false)
	var c PictureClock
	push := func(seq int, key bool) {
		tm := at.Add(time.Duration(seq) * time.Second)
		c.Commit(a, timedPicture(uint32(seq*3000), tm, key), tm, 0)
	}
	push(0, true)
	push(1, false)
	a.NoteQueueSource("ssrc", at)
	push(2, true)
	a.NoteFlowGate(true, at)
	a.NoteFlowDelivery(at)
	push(3, false)
	if a.flow().leg.pictureCadence.Load() != nil {
		t.Fatal("recorded prompt or partial picture")
	}
	push(4, true)
	push(5, false)
	if p := a.flow().leg.pictureCadence.Load(); p == nil || p.Intervals != 1 || p.MaxOut != 1000 {
		t.Fatal(p)
	}
}
