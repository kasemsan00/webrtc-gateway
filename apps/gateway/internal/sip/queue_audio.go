package sip

import (
	"time"

	"github.com/pion/rtp"

	"webrtc-sip-gateway/internal/session"
)

// Inspect only the negotiated Opus PT before it is mapped to WebRTC PT 111.
// Direct audio and ordinarily spaced prompt packets take the normal path.
// Allocate the fixed ring only for a delayed file start or an observed burst.
type audioProbe struct {
	firstSeen  bool
	last       time.Time
	source, ts uint32
	seq        uint16
	early      int
}

// A PBX may start Opus in the same UDP burst as the first H.264 SPS.
// Only a low-origin file clock after a long, already-answered silent leg
// qualifies for a one-packet decision window. Use the existing UDP deadline.
// A matched direct call, a live camera, or a normal call startup never waits.
const audioDecision = 18 * time.Millisecond

func (a *audioProbe) first(s *session.Session, p *rtp.Packet, negotiated bool, now time.Time) *promptAudio {
	if a.firstSeen {
		return nil
	}
	a.firstSeen = true
	if !negotiated || !singleOpus20(p.Payload) || len(p.Payload) > 1400 || s.QueueDirectPeer() || s.QueueAnswered() || s.QueueSourceChanged() {
		return nil
	}
	confirmed := s.QueueFileEvidence()
	if !confirmed {
		if !s.QueueAudioProbeAllowed() || p.Timestamp > maxPromptStart || s.GetState() != session.StateActive {
			return nil
		}
		at := s.AnsweredAt()
		if at.IsZero() || now.Sub(at) < 500*time.Millisecond {
			return nil
		}
	}
	r := &promptRing{source: p.SSRC, started: now, firstTS: p.Timestamp, reserve: true,
		lastTS: p.Timestamp - opusStep, lastSeq: p.SequenceNumber - 1, nextTS: p.Timestamp, nextSeq: p.SequenceNumber,
		due: now.Add(promptLead)}
	if !confirmed {
		r.due = now.Add(audioDecision)
	}
	return &promptAudio{ring: r, auto: s, deciding: !confirmed}
}

// Called only on the UDP reader. Restore the exact first packet on
// insufficient evidence. A late detector can still handle a later burst.
func (a *promptAudio) decide() bool {
	r := a.ring
	a.deciding = false
	if !a.auto.QueueFileEvidence() {
		a.trialEnded = true
		return false
	}
	r.due = r.started.Add(promptLead)
	a.timing.Buffer(promptLead, r.size)
	return true
}

func (a *audioProbe) observe(s *session.Session, p *rtp.Packet, negotiated bool, now time.Time) *promptAudio {
	if !negotiated || !s.QueueWaiting() || s.QueueAnswered() || !singleOpus20(p.Payload) || len(p.Payload) > 1400 {
		a.last = time.Time{}
		a.early = 0
		return nil
	}
	step := int32(p.Timestamp - a.ts)
	gap := now.Sub(a.last)
	sequential := !a.last.IsZero() && p.SSRC == a.source && p.SequenceNumber == a.seq+1
	// An isolated short inter-arrival interval with correctly advancing
	// timestamps is network jitter. A compressed media clock is stronger.
	compact := step >= 0 && step < opusStep/2
	if sequential && gap >= 0 && gap < 10*time.Millisecond && (step == opusStep || compact) {
		a.early++
		if compact || a.early >= 2 {
			r := &promptRing{started: now, hold: true, firstTS: p.Timestamp, source: p.SSRC,
				lastTS: a.ts, lastSeq: a.seq, nextTS: a.ts + opusStep, nextSeq: p.SequenceNumber, due: a.last.Add(opusPeriod)}
			return &promptAudio{ring: r, auto: s}
		}
	} else {
		a.early = 0
	}
	a.source, a.ts, a.seq, a.last = p.SSRC, p.Timestamp, p.SequenceNumber, now
	return nil
}
