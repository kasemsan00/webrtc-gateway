package sip

import (
	"encoding/binary"
	"time"
)

// H.264 over RTP always uses 90 kHz. Do not infer a PBX scheduler rate
// from its name, version or SIP profile. Look at independent frame times
// and arrival times of a provisioned queue prompt only.
const (
	rollingLead = 55 * time.Millisecond
	introWindow = 1200 * time.Millisecond
	latePrompt  = 270 * time.Millisecond
)

// Access under videoQueue.mu. All fragments of a frame get the same
// timestamp. The grouping key and ingress counters use the original header.
type promptTiming struct {
	origin, mapped, previous uint32
	hz                       uint32
	scaleStart, scaleEnd     uint32
	restored                 bool
	steps, votes1, votes8    int
	prevAt                   time.Time
	early, late              int
	report                   func(hz uint32, early, late int)
	live                     func() bool
}

// Deal with CSRCs, header extensions and padding without a packet copy.
// Never take ownership of an arbitrary live IDR or non-video payload.
func promptSPS(b []byte) bool {
	if len(b) < 12 || b[0]>>6 != 2 {
		return false
	}
	pos := 12 + 4*int(b[0]&15)
	if b[0]&16 != 0 {
		if len(b) < pos+4 {
			return false
		}
		pos += 4 + 4*int(binary.BigEndian.Uint16(b[pos+2:]))
	}
	end := len(b)
	if b[0]&32 != 0 {
		if b[end-1] == 0 {
			return false
		}
		end -= int(b[end-1])
	}
	if pos+4 > end || b[pos]&128 != 0 {
		return false
	}
	switch b[pos] & 31 {
	case 7:
		return true
	case 24: // STAP-A can start with an access unit delimiter or SEI.
		pos++
		for i := 0; i < 8 && pos+3 <= end; i++ {
			size := int(binary.BigEndian.Uint16(b[pos:]))
			pos += 2
			if size < 1 || pos+size > end || b[pos]&128 != 0 {
				return false
			}
			switch b[pos] & 31 {
			case 7:
				return size >= 4
			case 9, 6:
				pos += size
			default:
				return false
			}
		}
	case 28:
		return b[pos+1]&0xdf == 0x87 // start of an SPS FU-A
	}
	return false
}

// Map relative to the last unchanged timestamp. This avoids accumulating
// rounded 90/8 ticks at fractional frame rates. A delayed fragment must
// retain its original frame's timestamp even across both scale changes.
func (c *promptTiming) timestamp(ts uint32) uint32 {
	if c.hz == 0 || int32(ts-c.scaleStart) <= 0 {
		return ts
	}
	end := ts
	if c.restored && int32(ts-c.scaleEnd) > 0 {
		end = c.scaleEnd
	}
	return c.scaleStart + uint32(uint64(end-c.scaleStart)*promptClock/uint64(c.hz)) + (ts - end)
}

func (v *promptVideo) observeTime(p videoUDPIngress, ts uint32) {
	c := &v.timing
	if c.prevAt.IsZero() {
		c.origin, c.mapped, c.previous, c.prevAt = ts, ts, ts, p.arrived
		return
	}
	step := int32(ts - c.previous)
	if step == 0 {
		if c.hz != 0 {
			binary.BigEndian.PutUint32(p.data[4:], c.mapped)
		}
		return
	}
	if step < 0 {
		// Preserve the mapping on late fragments, without using their arrival
		// time as a new anchor or voting again for a clock.
		if c.hz != 0 {
			binary.BigEndian.PutUint32(p.data[4:], c.timestamp(ts))
		}
		return
	}
	elapsed := p.arrived.Sub(v.started)
	interval := p.arrived.Sub(c.prevAt)
	previous := c.previous
	c.prevAt, c.previous = p.arrived, ts
	if c.hz == 0 && elapsed > 0 && elapsed <= introWindow {
		// Small, consistently spaced deltas can identify an upstream writer
		// accidentally copying millisecond or 8 kHz sample counts into RTP.
		// Never rescale based on one packet, a network burst or a stalled PBX.
		c.steps++
		if c.steps == 5 && c.report != nil {
			c.report(c.hz, c.early, c.late)
		}
		if step <= 1000 && interval >= 10*time.Millisecond && interval <= 220*time.Millisecond {
			hz := int64(step) * int64(time.Second) / int64(interval)
			if hz >= 720 && hz <= 1320 {
				c.votes1++
			}
			if interval <= 110*time.Millisecond && hz >= 5700 && hz <= 10400 {
				c.votes8++
			}
		}
		if c.steps >= 5 && elapsed >= 150*time.Millisecond {
			rate := int64(ts-c.origin) * int64(time.Second) / int64(elapsed)
			if c.votes1*5 >= c.steps*4 && rate >= 850 && rate <= 1150 {
				c.hz = 1000
			}
			if c.votes8*5 >= c.steps*4 && rate >= 6800 && rate <= 9200 {
				c.hz = 8000
			}
			if c.hz != 0 {
				c.scaleStart = previous
				if c.report != nil {
					c.report(c.hz, c.early, c.late)
				}
			}
		}
	}
	if c.hz != 0 {
		// A new player may reuse the SSRC. A normal 50/60 fps RTP
		// step is only 225/187.5 ms at 8 kHz. Detect it by its arrival
		// cadence too. A real gap in an 8 kHz stream advances both
		// clocks together and should keep its original scale.
		if !c.restored {
			backToRTP := step >= 1200 && interval >= 0 && interval <= 2*time.Duration(step)*time.Second/promptClock
			if backToRTP || (int64(step)*10 > 3*int64(c.hz) && interval < 200*time.Millisecond) {
				c.restored, c.scaleEnd = true, previous
			}
		}
		// Keep a continuous 90 kHz timeline, with wrap, after confirmation.
		c.mapped = c.timestamp(ts)
		binary.BigEndian.PutUint32(p.data[4:], c.mapped)
	} else {
		c.mapped = ts
	}
	if elapsed < 0 || elapsed > 2*time.Second {
		return
	}
	span := time.Duration(uint32(c.mapped-c.origin)) * time.Second / promptClock
	if span > introWindow {
		return
	}
	skew := int((span - elapsed) / time.Millisecond)
	early := skew >= 100 && skew > c.early
	late := -skew >= int(latePrompt/time.Millisecond) && -skew > c.late && c.hz == 0 && step >= 1200
	if early || late {
		c.early = max(c.early, skew)
		if late {
			c.late = max(c.late, -skew)
		}
		if c.report != nil && !c.restored {
			c.report(c.hz, c.early, c.late)
		}
	}
}

// Follow valid RTP time if a file was emitted in a burst. Never invent a
// missing frame. Do not accumulate delay across a long queue or a restart.
func (v *promptVideo) rollingDue(p videoUDPIngress) time.Time {
	elapsed := p.arrived.Sub(v.started)
	if elapsed >= 0 && elapsed <= 2*time.Second {
		ts := binary.BigEndian.Uint32(p.data[4:])
		span := time.Duration(ts-v.timing.origin) * time.Second / promptClock
		if span <= introWindow {
			if elapsed-span >= latePrompt {
				return p.arrived
			}
			if span > elapsed {
				return v.started.Add(span + rollingLead)
			}
		}
	}
	return p.arrived.Add(rollingLead)
}
