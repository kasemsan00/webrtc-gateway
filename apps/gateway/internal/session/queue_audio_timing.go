package session

import (
	"encoding/binary"
	"sync/atomic"
	"time"
)

// One SIP audio reader owns the running clocks. Diagnostics only read the
// bounded counters. No audio, packet history or per-packet log events.
type QueueAudioTiming struct {
	bridge     opusBridgeClock
	q          *queueTrace
	rx, tx     queueAudioClock
	lead, peak atomic.Uint32
	reserve    atomic.Uint64
}

type queueAudioClock struct {
	last                           time.Time
	source, ts                     uint32
	seq                            uint16
	first                          atomic.Int64
	secondGap                      atomic.Uint32
	packets, fast, gaps, clockStep atomic.Uint32
	// High word is the maximum interval, low word is its time from first RTP.
	worst atomic.Uint64
}

type PromptClockSnapshot struct {
	Packets   uint32  `json:"packets"`
	SecondGap *uint32 `json:"secondGapMs,omitempty"`
	First     int64   `json:"firstMs"`
	PeakGap   uint32  `json:"peakGapMs"`
	GapAt     uint32  `json:"gapAtMs"`
	PeakStep  uint32  `json:"peakStepMs"`
	Fast      uint32  `json:"fastPackets"`
	Gaps      uint32  `json:"gaps"`
}

type QueueAudioSnapshot struct {
	In      PromptClockSnapshot `json:"in"`
	Out     PromptClockSnapshot `json:"out"`
	Lead    uint32              `json:"leadMs"`
	Peak    uint32              `json:"peakPackets"`
	Bridge  *OpusBridge         `json:"bridge,omitempty"`
	Reserve *ReserveSnapshot    `json:"reserve,omitempty"`
}

// Only the outbound SIP reader owns these counters. Capture the first
// packet too, since its arrival may precede video evidence by a few ms.
func (s *Session) NewQueueAudioTiming() *QueueAudioTiming {
	q := s.flow()
	if q == nil || !q.monitor || !s.PathEnabled() || s.QueueDirectPeer() {
		return nil
	}
	a := &QueueAudioTiming{q: q}
	q.audioTiming.Store(a)
	return a
}

func (a *QueueAudioTiming) Finished(now time.Time) bool {
	if a == nil {
		return true
	}
	q := a.q
	if q.evidence.Load() == flowDirect {
		return true
	}
	// Include the boundary, plus the first few live packets. An answer
	// alone need not coincide with the first audio from the new source.
	if at := q.agent.Load(); at != 0 {
		return now.UnixMilli()-at > 500
	}
	if at := q.answer.Load(); at != 0 {
		return now.UnixMilli()-at > 2000
	}
	if q.signal.Load() {
		return true
	}
	start := a.rx.first.Load()
	// Stop measuring an ordinary unpaired camera after the detection window.
	return start != 0 && q.evidence.Load() == flowUnclassified && now.UnixMilli()-start > 1800
}

func (c *queueAudioClock) note(now time.Time, seq uint16, ts, source uint32) {
	if c.last.IsZero() {
		c.first.Store(now.UnixMilli())
	} else if c.source == source && seq == c.seq+1 && !now.Before(c.last) {
		gap := uint32(min(now.Sub(c.last).Round(time.Millisecond)/time.Millisecond, 3600000))
		if c.packets.Load() == 1 {
			c.secondGap.Store(gap + 1)
		}
		if gap < 10 {
			c.fast.Add(1)
		}
		if gap > 35 {
			c.gaps.Add(1)
		}
		if gap > uint32(c.worst.Load()>>32) {
			offset := uint32(max(int64(0), now.UnixMilli()-c.first.Load()))
			c.worst.Store(uint64(gap)<<32 | uint64(offset))
		}
		// A source restart or backward step is not an Opus gap.
		if step := int32(ts - c.ts); step > 0 && step <= 12000 {
			ms := uint32(step+24) / 48
			if ms > c.clockStep.Load() {
				c.clockStep.Store(ms)
			}
		}
	}
	c.last, c.seq, c.ts, c.source = now, seq, ts, source
	c.packets.Add(1)
}
func (a *QueueAudioTiming) Input(now time.Time, seq uint16, ts, ssrc uint32) {
	a.bridge.observe(true, &a.rx, now, seq, ts, ssrc)
	a.rx.note(now, seq, ts, ssrc)
}
func (a *QueueAudioTiming) Output(now time.Time, raw []byte) {
	if len(raw) < 12 || raw[1]&0x7f != 111 {
		return
	}
	seq, ts, source := binary.BigEndian.Uint16(raw[2:]), binary.BigEndian.Uint32(raw[4:]), binary.BigEndian.Uint32(raw[8:])
	a.bridge.observe(false, &a.tx, now, seq, ts, source)
	a.tx.note(now, seq, ts, source)
}
func (a *QueueAudioTiming) Buffer(lead time.Duration, depth int) {
	if a == nil {
		return
	}
	if lead > 0 {
		a.lead.Store(uint32(lead.Milliseconds()))
	}
	if uint32(depth) > a.peak.Load() {
		a.peak.Store(uint32(depth))
	}
}

func (c *queueAudioClock) snapshot() PromptClockSnapshot {
	gap := c.worst.Load()
	var second *uint32
	if n := c.secondGap.Load(); n != 0 {
		v := n - 1
		second = &v
	}
	return PromptClockSnapshot{SecondGap: second, Packets: c.packets.Load(), First: c.first.Load(), PeakGap: uint32(gap >> 32),
		GapAt: uint32(gap), PeakStep: c.clockStep.Load(), Fast: c.fast.Load(), Gaps: c.gaps.Load()}
}

type ReserveSnapshot struct {
	Target uint32 `json:"targetMs"`
	Depth  uint32 `json:"depthMs"`
	Excess uint32 `json:"lateMs"`
}

// One packed atomic keeps the three estimates from the same arrival.
func (a *QueueAudioTiming) Reserve(target, depth, late time.Duration) {
	ms := func(d time.Duration) uint64 {
		return uint64(min(max(0, d.Round(time.Millisecond).Milliseconds()), 65535))
	}
	a.reserve.Store(1<<48 | ms(target)<<32 | ms(depth)<<16 | ms(late))
}

func (a *QueueAudioTiming) snapshot() *QueueAudioSnapshot {
	if a == nil || a.rx.packets.Load() == 0 {
		return nil
	}
	v := &QueueAudioSnapshot{Bridge: a.bridge.snapshot.Load(), In: a.rx.snapshot(), Out: a.tx.snapshot(), Lead: a.lead.Load(), Peak: a.peak.Load()}
	if b := a.reserve.Load(); b != 0 {
		v.Reserve = &ReserveSnapshot{Target: uint32(b>>32) & 65535, Depth: uint32(b>>16) & 65535, Excess: uint32(b) & 65535}
	}
	return v
}
