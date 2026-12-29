package session

import (
	"sync/atomic"
	"time"
)

// One slot per sending camera on a confirmed pair. A receiver reads ONLY
// the opposite slot. No Session pointer crosses goroutines. A single word
// carries observation time, source cadence and keyframe state together.
// This is a short scheduling hint, never a cue to identify or open a leg.
type cameraPulse struct{ word atomic.Uint64 }

const (
	cameraBuilding   = 1 << 15
	cameraDraining   = 1 << 14
	cameraPeriodMask = cameraDraining - 1
)

func (v *queueTrace) pulse(outbound bool) *cameraPulse {
	q := v
	slot := 0
	if v.peerView != nil {
		q = v.peerView
		slot = 1
	}
	if !outbound {
		slot = 1 - slot
	}
	return &q.rhythm[slot]
}

func (p *cameraPulse) put(at time.Time, value uint32) {
	p.word.Store(uint64(at.UnixMilli())<<16 | uint64(value&65535))
}

func (p *cameraPulse) get(now time.Time) uint32 {
	v := p.word.Load()
	if delta := now.UnixMilli() - int64(v>>16); delta < 0 || delta > 90 {
		return 0
	}
	return uint32(v & 65535)
}

func (c *cameraClock) clearPulse() {
	c.periods = sourcePeriods{}
	c.previousTS = 0
	c.last = time.Time{}
	c.view.pulse(true).word.Store(0)
}

// Advance only on verified markers, with a separate RTP delta for the
// sender (the SIP bridge can change timestamps). A long keyframe does
// not by itself change camera FPS. Mark its first follow-up as recovery.
func (c *cameraClock) publishPulse(at time.Time) {
	if !c.last.IsZero() {
		in := at.Sub(c.last)
		if c.key && in >= 100*time.Millisecond && in <= 300*time.Millisecond && at.Sub(c.first) >= 60*time.Millisecond {
			in = at.Sub(c.first)
		}
		c.periods.add(c.ts-c.previousTS, in)
	}
	c.previousTS = c.ts
	var hint uint32
	if c.periods.n == uint8(len(c.periods.ticks)) && c.periods.wide <= 4 {
		if mean := c.periods.sum / uint32(len(c.periods.ticks)); !wideStep(mean) {
			hint = mean
		}
	}
	if c.key && at.Sub(c.first) >= 60*time.Millisecond {
		hint |= cameraDraining
	}
	c.view.pulse(true).put(at, hint)
}

// First and largest keyframe are measured at WebRTC ingress. The longest
// span, packet count, payload bytes and largest interarrival below all
// describe the same picture, not independent maxima.
type CameraIDR struct {
	Packets  uint32   `json:"packets"`
	Payload  uint32   `json:"payloadBytes"`
	Pauses   uint32   `json:"pauses4"`
	MaxPause float64  `json:"maxPauseMs"`
	Span     float64  `json:"spanMs"`
	Before   *float64 `json:"beforeMs,omitempty"`
}

func (c *cameraClock) idrContext(at time.Time) *CameraIDR {
	p := &CameraIDR{Packets: c.packets, Payload: c.bytes, Pauses: c.pauses, MaxPause: pictureMS(c.pause), Span: pictureMS(at.Sub(c.first))}
	if !c.last.IsZero() && !c.first.Before(c.last) {
		ms := pictureMS(c.first.Sub(c.last))
		p.Before = &ms
	}
	return p
}
