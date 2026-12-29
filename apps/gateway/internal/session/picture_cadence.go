package session

import "time"

// PictureCadence compares the SAME completed, successfully written pictures.
// First/last ingress are actual datagram times, including packets recovered
// by reordering. A long write interval is not a browser freeze.
type PictureCadence struct {
	InShort    uint32  `json:"inGaps60"`
	OutShort   uint32  `json:"outGaps60"`
	Aligned    uint32  `json:"sourcePaced"`
	Drain      uint32  `json:"keyBypass"`
	Intervals  uint32  `json:"intervals"`
	IDRs       uint32  `json:"idrs"`
	Paced      uint32  `json:"paced"`
	InGaps     uint32  `json:"inGaps100"`
	OutGaps    uint32  `json:"outGaps100"`
	IDRGaps    uint32  `json:"idrGaps100"`
	MaxIn      float64 `json:"maxInMs"`
	MaxOut     float64 `json:"maxOutMs"`
	MaxIDRSpan float64 `json:"maxIdrSpanMs"`
	MaxLocal   float64 `json:"maxLocalMs"`
	MaxHold    float64 `json:"maxHoldMs"`
	// Context of the largest write-to-write gap, not independent peaks.
	PeakIn    float64 `json:"peakInMs"`
	PeakStep  float64 `json:"peakStepMs"`
	PeakSpan  float64 `json:"peakSpanMs"`
	PeakLocal float64 `json:"peakLocalMs"`
	PeakIDR   bool    `json:"peakIdr"`
}

// Owned by the ordered H.264 writer. No per-packet allocations or history.
// A changed source or a new leg always starts on a complete IDR.
type PictureClock struct {
	view                        *queueTrace
	source, ts                  uint32
	generation                  int
	ingress, written, published time.Time
	periods                     sourcePeriods
	sample                      PictureCadence
	aligned, drain, afterKey    bool
}

func livePictureView(v *queueTrace) bool {
	if v == nil {
		return false
	}
	q := v
	if v.peerView != nil {
		q = v.peerView
	}
	switch e := q.evidence.Load(); {
	case e == flowDirect:
		return q.directAccepted.Load() > 0 && !q.signal.Load()
	case e > flowManual:
		return q.answer.Load() > 0 && (v != q || q.delivered.Load() > 0)
	}
	return false
}

func (c *PictureClock) follows(v *queueTrace, au NormalizedH264AccessUnit) bool {
	return v != nil && c.view == v && !c.written.IsZero() && len(au.Packets) > 0 && c.generation == au.Generation &&
		c.source == au.Packets[len(au.Packets)-1].SSRC
}

// Use a sliding mean of the last ten RTP steps. Chromium can emit an
// early/late pair around an otherwise steady camera period. Reset on a
// discontinuity and reject a slow average or repeated large steps. A full
// window costs 20 bytes of samples and O(1) work per complete picture.
type sourcePeriods struct {
	ticks        [10]uint16
	sum          uint32
	n, pos, wide uint8
}

func wideStep(ticks uint32) bool { return ticks < 1440 || ticks > 3960 }
func (p *sourcePeriods) add(ticks uint32, in time.Duration) {
	if ticks < 720 || ticks > 5850 || in <= 0 || in >= 100*time.Millisecond {
		*p = sourcePeriods{}
		return
	}
	if p.n == uint8(len(p.ticks)) {
		old := uint32(p.ticks[p.pos])
		p.sum -= old
		if wideStep(old) {
			p.wide--
		}
	} else {
		p.n++
	}
	if wideStep(ticks) {
		p.wide++
	}
	p.sum += ticks
	p.ticks[p.pos] = uint16(ticks)
	p.pos = (p.pos + 1) % uint8(len(p.ticks))
}
func (p *sourcePeriods) step(next uint32) time.Duration {
	if p.n < uint8(len(p.ticks)) || p.wide > 4 || next < 720 || next > 5850 {
		return 0
	}
	mean := p.sum / uint32(len(p.ticks))
	if wideStep(mean) {
		return 0
	}
	// Follow the source rate, including 24 and 60 fps. Limit compensation
	// for a short RTP step and don't stretch an unusually long one.
	ticks := min(next+900, mean+180)
	return time.Duration(ticks) * time.Second / 90000
}

const maxPictureLead = 16 * time.Millisecond

// Only smooth early, complete, regular live delta pictures. Use the source
// H.264 90 kHz RTP step, independent of the file clock. Do not smooth a
// recovery, unconfirmed source, slow camera or already packet-paced link.
// Any prior delay decays on a steady stream. Never queue another picture.
func (c *PictureClock) Delay(s *Session, au NormalizedH264AccessUnit, now time.Time) time.Duration {
	c.aligned, c.drain = false, false
	if au.IsIDR || au.LastIngress.IsZero() || now.Before(au.LastIngress) || !au.LastIngress.After(c.ingress) || now.Before(c.written) {
		return 0
	}
	v := s.queueVideo.Load()
	if !c.follows(v, au) || !livePictureView(v) {
		return 0
	}
	ticks := au.SourceTimestamp - c.ts
	if ticks < 720 || ticks > 5850 || au.LastIngress.Sub(c.ingress) >= 100*time.Millisecond {
		return 0
	}
	step := c.periods.step(ticks)
	hint := v.pulse(false).get(now)
	if c.afterKey || hint&(cameraBuilding|cameraDraining) != 0 {
		c.drain = true
		return 0
	}
	lead := maxPictureLead
	if source := hint & cameraPeriodMask; !wideStep(source) {
		// A confirmed peer's measured cadence puts a ceiling on the SIP
		// target. Never stretch a slow camera, override a discontinuity or
		// double-pace an adapted stream. Fast cameras get a smaller budget.
		if step > 0 {
			nominal := time.Duration(source) * time.Second / 90000
			step = min(step, nominal+time.Millisecond)
			lead = min(lead, nominal/2)
			c.aligned = true
		}
	}
	if step == 0 {
		return 0
	}
	wait := min(step-3*time.Millisecond-now.Sub(c.written), lead-now.Sub(au.LastIngress))
	if wait < 4*time.Millisecond || (s.pacing.rate.Load() > 0 && now.UnixNano() < s.pacing.expires.Load()) ||
		!s.bandwidth.load().Pacing || s.GetState() != StateActive || s.IsSFUMode() || s.IsSwitchVideoGateActive() {
		return 0
	}
	// Do not move a burst of video into the predicted Opus deadline.
	if due := s.pacing.audioDue.Load(); due != 0 {
		until := time.Duration(due - now.UnixNano())
		if until >= wait-time.Millisecond && until <= wait+3*time.Millisecond {
			if until+time.Millisecond <= lead-now.Sub(au.LastIngress) {
				wait = until + time.Millisecond
			} else {
				wait = until - 3*time.Millisecond
				if wait < 4*time.Millisecond {
					return 0
				}
			}
		}
	}
	return wait
}

func pictureMS(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Commit is only called after all writes and gate release succeeded. A
// snapshot is published on a new worst gap, a long gap, IDR or once per s.
func (c *PictureClock) Commit(s *Session, au NormalizedH264AccessUnit, written time.Time, hold time.Duration) {
	v := s.queueVideo.Load()
	if !livePictureView(v) || len(au.Packets) == 0 || au.FirstIngress.IsZero() || au.LastIngress.Before(au.FirstIngress) || written.Before(au.LastIngress) {
		*c = PictureClock{}
		return
	}
	if !c.follows(v, au) {
		*c = PictureClock{}
		if !au.IsIDR || !au.ParameterSetsReady || s.IsSFUMode() {
			return
		}
		c.view, c.generation, c.source = v, au.Generation, au.Packets[len(au.Packets)-1].SSRC
	}
	step := au.SourceTimestamp - c.ts
	first := c.written.IsZero()
	in, out := au.LastIngress.Sub(c.ingress), written.Sub(c.written)
	if !first {
		span := au.LastIngress.Sub(au.FirstIngress)
		if au.IsIDR && span >= 60*time.Millisecond && in >= 100*time.Millisecond && in <= 300*time.Millisecond {
			// A long assembly span is not a change of camera rate.
			// Preserve the window only with fresh evidence from the peer.
			if v.pulse(false).get(written)&cameraDraining != 0 && in > span {
				c.periods.add(step, in-span)
			} else {
				c.periods.add(step, in)
			}
		} else {
			c.periods.add(step, in)
		}
	}
	c.afterKey = au.IsIDR && au.LastIngress.Sub(au.FirstIngress) >= 60*time.Millisecond
	c.ts, c.ingress, c.written = au.SourceTimestamp, au.LastIngress, written
	if v.leg == nil || !s.PathEnabled() {
		return
	}
	span, local := pictureMS(au.LastIngress.Sub(au.FirstIngress)), pictureMS(written.Sub(au.LastIngress))
	m := &c.sample
	if au.IsIDR {
		m.IDRs++
		m.MaxIDRSpan = max(m.MaxIDRSpan, span)
	}
	m.MaxLocal = max(m.MaxLocal, local)
	if first || step == 0 || step > 90000*60 || in < 0 || out < 0 {
		return
	}
	m.Intervals++
	if c.drain {
		m.Drain++
	}
	if hold > 0 {
		if c.aligned {
			m.Aligned++
		}
		m.Paced++
		m.MaxHold = max(m.MaxHold, pictureMS(hold))
	}
	m.MaxIn = max(m.MaxIn, pictureMS(in))
	if in >= 100*time.Millisecond {
		m.InGaps++
	} else if in >= 60*time.Millisecond {
		m.InShort++
	}
	if out >= 100*time.Millisecond {
		m.OutGaps++
		if au.IsIDR {
			m.IDRGaps++
		}
	} else if out >= 60*time.Millisecond {
		m.OutShort++
	}
	peak := pictureMS(out) > m.MaxOut
	if peak {
		m.MaxOut, m.PeakIn, m.PeakStep = pictureMS(out), pictureMS(in), float64(uint64(step)*1000/90)/1000
		m.PeakIDR, m.PeakSpan, m.PeakLocal = au.IsIDR, span, local
	}
	if peak || au.IsIDR || in >= 100*time.Millisecond || out >= 100*time.Millisecond || written.Sub(c.published) >= time.Second {
		row := *m
		v.leg.pictureCadence.Store(&row)
		c.published = written
	}
}
