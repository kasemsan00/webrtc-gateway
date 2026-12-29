package session

import (
	"encoding/binary"
	"time"
)

// CameraCadence observes the sender's H.264 markers at the WebRTC reader,
// before queue assembly, marker rewriting or any SIP socket. Packet spans
// include encoder pacing and the uplink. They do not isolate network delay.
type CameraCadence struct {
	Widest        *CameraIDR `json:"widestIdr,omitempty"`
	Short         uint32     `json:"gaps60,omitempty"`
	KeyGaps       uint32     `json:"idrGaps100,omitempty"`
	Pictures      uint32     `json:"pictures"`
	Intervals     uint32     `json:"intervals"`
	IDRs          uint32     `json:"idrs"`
	CloseIDRs     uint32     `json:"closeIdrs"`
	Gaps          uint32     `json:"gaps100"`
	Skipped       uint32     `json:"skipped"`
	MaxGap        float64    `json:"maxGapMs"`
	MaxIDRSpan    float64    `json:"maxIdrSpanMs"`
	FirstIDRSpan  float64    `json:"firstIdrSpanMs"`
	MaxIDRPackets uint32     `json:"maxIdrPackets"`
}

// One reader, one rolling picture. Gaps across a missing marker, sequence
// hole, reordered fragment, restart or source switch are not measured.
// No payload copy, lock, timer, database call or allocation per datagram.
type cameraClock struct {
	view                                   *queueTrace
	periods                                sourcePeriods
	bytes, pauses, previousTS              uint32
	previousPacket                         time.Time
	pause                                  time.Duration
	fuType                                 byte
	ssrc, ts                               uint32
	seq                                    uint16
	first, last, lastIDR, published        time.Time
	packets                                uint32
	key, invalid, ended, fragmented, slice bool
	sample                                 CameraCadence
}

func (c *cameraClock) observe(v *queueTrace, b []byte, at time.Time) {
	c.track(v, b, at, true)
}

func (c *cameraClock) track(v *queueTrace, b []byte, at time.Time, monitor bool) {
	if !livePictureView(v) {
		if c.view != nil {
			c.clearPulse()
			*c = cameraClock{}
		}
		return
	}
	// The owning reader already validated the full envelope and padding.
	if len(b) < 13 {
		return
	}
	if b[0]&0x20 != 0 {
		pad := int(b[len(b)-1])
		if pad == 0 || pad >= len(b)-12 {
			return
		}
		b = b[:len(b)-pad]
	}
	seq, ts, src := binary.BigEndian.Uint16(b[2:]), binary.BigEndian.Uint32(b[4:]), binary.BigEndian.Uint32(b[8:])
	if c.view != v || c.ssrc != src {
		*c = cameraClock{view: v, ssrc: src}
		c.clearPulse()
	}
	m := &c.sample
	first := c.packets == 0
	if !first && int16(seq-c.seq) <= 0 {
		// Also handles a late repair on a track with downstream de-duplication.
		if at.Sub(c.first) < 2*time.Second {
			return
		}
		*c = cameraClock{view: v, ssrc: src}
		c.clearPulse()
		first = true
	}
	hole := !first && seq != c.seq+1
	if first || ts != c.ts || c.ended {
		if !first && !c.ended {
			m.Skipped++
			c.clearPulse()
		}
		if !first && (ts == c.ts || ts-c.ts > 90000*60) {
			c.clearPulse()
			c.lastIDR = time.Time{}
		}
		c.first, c.ts, c.packets = at, ts, 0
		c.bytes, c.pauses, c.pause = 0, 0, 0
		c.key, c.ended, c.invalid, c.fragmented, c.slice = false, false, false, false, false
	}
	if c.packets > 0 {
		gap := at.Sub(c.previousPacket)
		if gap < 0 {
			c.invalid = true
		}
		c.pause = max(c.pause, gap)
		if gap >= 4*time.Millisecond {
			c.pauses++
		}
	}
	c.previousPacket = at
	wasKey := c.key
	c.packets++
	c.seq = seq
	c.invalid = c.invalid || hole || at.Before(c.first) || c.packets > 4096
	p := rtpPayload(b)
	c.bytes += uint32(len(p))
	if len(p) < 2 || p[0]&128 != 0 {
		c.invalid = true
	} else {
		typ := p[0] & 31
		if typ != 28 && c.fragmented {
			c.invalid = true
		}
		switch typ {
		case 1, 5:
			c.key, c.slice = c.key || typ == 5, true
		case 24:
			_, _, idr, ok := inspectSTAPA(p)
			c.invalid = c.invalid || !ok
			c.key, c.slice = c.key || idr, c.slice || idr
			if ok && !c.slice {
				for buf := p[1:]; len(buf) >= 3; {
					n := int(binary.BigEndian.Uint16(buf))
					if n == 0 || n > len(buf)-2 {
						break
					}
					if buf[2]&31 == 1 {
						c.slice = true
						break
					}
					buf = buf[2+n:]
				}
			}
		case 28:
			start, end, inner := p[1]&128 != 0, p[1]&64 != 0, p[1]&31
			c.invalid = c.invalid || len(p) < 3 || start == c.fragmented || (start && end)
			if start {
				c.fuType = inner
			}
			c.invalid = c.invalid || inner != c.fuType || inner == 0 || inner >= 24 || p[1]&32 != 0
			c.fragmented = !end
			c.key = c.key || inner == 5
			c.slice = c.slice || inner == 1 || inner == 5
		case 6, 7, 8, 9, 12:
		default:
			c.invalid = true
		}
	}
	if b[1]&128 == 0 {
		if c.key && !wasKey && !c.invalid {
			v.pulse(true).put(at, cameraBuilding)
		}
		return
	}
	c.ended = true
	if c.invalid || c.fragmented || !c.slice {
		m.Skipped++
		c.clearPulse()
		return
	}
	c.publishPulse(at)
	if !monitor || v.leg == nil {
		c.last = at
		return
	}
	m.Pictures++
	peak := false
	if c.key {
		span := pictureMS(at.Sub(c.first))
		if m.IDRs == 0 {
			m.FirstIDRSpan = span
		}
		if !c.lastIDR.IsZero() && !at.Before(c.lastIDR) && at.Sub(c.lastIDR) < 1500*time.Millisecond {
			m.CloseIDRs++
		}
		c.lastIDR = at
		m.IDRs++
		if m.Widest == nil || span > m.MaxIDRSpan {
			m.Widest = c.idrContext(at)
		}
		m.MaxIDRSpan = max(m.MaxIDRSpan, span)
		m.MaxIDRPackets = max(m.MaxIDRPackets, c.packets)
	}
	if !c.last.IsZero() && !at.Before(c.last) {
		gap := at.Sub(c.last)
		m.Intervals++
		if gap >= 100*time.Millisecond {
			m.Gaps++
			if c.key {
				m.KeyGaps++
			}
		} else if gap >= 60*time.Millisecond {
			m.Short++
		}
		if ms := pictureMS(gap); ms > m.MaxGap {
			m.MaxGap = ms
			peak = true
		}
	}
	c.last = at
	if peak || c.key || at.Sub(c.published) >= time.Second {
		row := *m
		v.leg.camera.Store(&row)
		c.published = at
	}
}
