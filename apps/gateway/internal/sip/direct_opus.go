package sip

import (
	"github.com/pion/rtp"
	"time"
	"webrtc-sip-gateway/internal/session"
)

// Paired live Opus can arrive in alternating 30/10 ms pairs despite successive
// 960-tick timestamps. Smooth only the early packets. A single owned packet
// and the existing UDP read deadline are sufficient. No additional reader,
// timer worker, RTP rewriting, audio synthesis or unbounded queue.
const liveOpusLead = 12 * time.Millisecond

type liveOpus struct {
	policy                             *session.OpusPolicy
	due, anchor                        time.Time
	pending                            []byte
	seq                                uint16
	ts, ssrc                           uint32
	have, started, adjacent, scheduled bool
	arrival                            time.Time
	samples                            opusSpacing
}

// The original calling endpoint often starts with a 30 ms interval while
// its decoder has only a single 20 ms packet. Give it one bounded head start.
// Keep the answering endpoint's first audio immediate. The playout clock
// follows actual arrivals on a late packet and never accumulates a debt.
func (p *liveOpus) delay(pkt *rtp.Packet, now time.Time) time.Duration {
	gap := now.Sub(p.arrival)
	p.adjacent = p.have && p.ssrc == pkt.SSRC && pkt.SequenceNumber == p.seq+1 && pkt.Timestamp-p.ts == opusStep && gap >= 0
	var wait time.Duration
	switch {
	case !p.started && p.policy.Caller && !p.policy.Queue:
		wait = liveOpusLead
	case p.adjacent && gap >= 3*time.Millisecond && gap <= 36*time.Millisecond:
		wait = p.anchor.Add(opusPeriod).Sub(now)
		// Recover unnecessary reserve on a steady source; keep the earlier
		// phase of a 10/30 ms pair without building up scheduler drift.
		if gap >= 18*time.Millisecond && gap <= 22*time.Millisecond {
			wait -= time.Millisecond
		}
	}
	if !p.policy.Pace || wait < time.Millisecond {
		wait = 0
	}
	wait = min(liveOpusLead, wait)
	p.seq, p.ts, p.ssrc = pkt.SequenceNumber, pkt.Timestamp, pkt.SSRC
	p.started, p.have = true, true
	p.arrival, p.anchor = now, now.Add(wait)
	return wait
}

// A second packet before the deadline releases the older one first.
// Never alias the socket buffer across a read.
func (p *liveOpus) forward(raw []byte, pkt *rtp.Packet, now time.Time, send func([]byte) bool) bool {
	if !p.flush(send) {
		return false
	}
	if p.delay(pkt, now) == 0 {
		return send(raw)
	}
	p.due = p.anchor
	p.pending = append(p.pending[:0], raw...)
	p.scheduled = true
	return true
}

func (p *liveOpus) flush(send func([]byte) bool) bool {
	if p.due.IsZero() {
		return true
	}
	p.due = time.Time{}
	ok := send(p.pending)
	p.pending = p.pending[:0]
	p.scheduled = false
	return ok
}

// A discontinuity is a new time base. In particular, DTMF, a translated
// packet, an isolated comfort-noise packet and a codec switch must not seed
// the next scheduled write.
func (p *liveOpus) bypass(send func([]byte) bool) bool {
	if !p.flush(send) {
		return false
	}
	p.have = false
	p.samples.previous = time.Time{}
	return true
}

type opusSpacing struct {
	firstHold, in2, out2   time.Duration
	last, previous         time.Time
	inSum, outSum, holdSum time.Duration
	n, scheduled, total    int
	missedSecond           bool
}

func durationMS(d time.Duration) float64 {
	return float64(d.Round(time.Microsecond).Microseconds()) / 1000
}

// The one UDP reader measures successful writes only. The first ten
// seconds cover startup while bounding all sample and publication work.
func (p *liveOpus) written(at time.Time) {
	m := &p.samples
	if p.policy == nil || !p.policy.Monitor || !p.have || m.total >= 501 || at.Before(p.arrival) {
		return
	}
	hold := at.Sub(p.arrival)
	m.holdSum += hold
	m.total++
	if p.scheduled {
		m.scheduled++
	}
	if m.total == 1 {
		m.firstHold = hold
	}
	if m.total == 2 && (!p.adjacent || m.previous.IsZero()) {
		m.missedSecond = true
	}
	if p.adjacent && !m.previous.IsZero() {
		a, b := p.arrival.Sub(m.last), at.Sub(m.previous)
		if m.total == 2 {
			m.in2, m.out2 = a, b
		}
		if a >= 0 && b >= 0 && a < time.Second && b < time.Second {
			m.inSum += (a - opusPeriod).Abs()
			m.outSum += (b - opusPeriod).Abs()
			m.n++
		}
	}
	m.last, m.previous = p.arrival, at
	if m.n == 0 || (m.total != 2 && m.total != 11 && (m.total-1)%50 != 0) {
		return
	}
	row := session.OpusCadence{
		Intervals: m.n, FirstHold: durationMS(m.firstHold), Input: durationMS(m.inSum / time.Duration(m.n)), Output: durationMS(m.outSum / time.Duration(m.n)),
		MeanHold: durationMS(m.holdSum / time.Duration(m.total)), Paced: m.scheduled,
	}
	if !m.missedSecond {
		row.SecondIn = durationMS(m.in2)
		row.SecondOut = durationMS(m.out2)
		row.Paired = true
	}
	p.policy.Record(row)
}
