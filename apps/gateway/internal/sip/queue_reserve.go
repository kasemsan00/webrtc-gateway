package sip

import "time"

// One UDP reader owns this estimator. Keep the conservative file-start
// reserve through the Playback/MOH transition, then size it from the last
// two half-second windows. Ignore the deliberately compressed file clock.
type reserveEstimator struct {
	last                time.Time
	seen                int
	peak, previous      time.Duration
	target, depth, trim time.Duration
}

func (e *reserveEstimator) observe(now time.Time, r *promptRing, continuous bool) {
	e.trim = 0
	// Time until the new packet, after those already buffered, would be sent.
	e.depth = max(0, r.due.Add(time.Duration(r.size)*opusPeriod).Sub(now))
	if !e.last.IsZero() && continuous && now.After(e.last) {
		// Late arrivals consume reserve. Early arrivals already add to depth.
		late := min(100*time.Millisecond, now.Sub(e.last)-opusPeriod)
		e.peak = max(e.peak, late)
		e.seen++
		if e.seen >= 25 {
			e.previous, e.peak, e.seen = e.peak, 0, 0
		}
	}
	e.last = now
	e.target = promptLead
	if now.Sub(r.started) < 1600*time.Millisecond {
		return
	}
	jitter := max(e.peak, e.previous)
	// Smooth clocks without a compressed transition can return to passthrough.
	// For confirmed MOH, leave two packets of headroom at minimum.
	e.target = 0
	if r.hold || jitter >= 10*time.Millisecond {
		e.target = min(100*time.Millisecond, (1+(jitter+opusPeriod-1)/opusPeriod)*opusPeriod)
		if r.hold {
			e.target = max(e.target, 40*time.Millisecond)
		}
	}
	switch {
	case e.target == 0 || e.depth > e.target+10*time.Millisecond:
		e.trim = -time.Millisecond
	case e.depth+10*time.Millisecond < e.target && r.size < maxPromptPackets-2:
		e.trim = time.Millisecond
	}
}
