package sip

import (
	"github.com/pion/rtp"
	"time"
	"webrtc-sip-gateway/internal/session"
)

// Give NetEQ a head start on packet two, without inserting silence,
// changing the payload, clock or sequence, or delaying the whole stream.
// Never wait longer than the first packet's deadline. No per-call worker.
const primeOpusLead = 16 * time.Millisecond

type agentPrime struct {
	attempted bool
	stage     *session.AgentAudioStart
	due       time.Time
	pending   []byte
	seq       uint16
	ts, ssrc  uint32
}

func (p *agentPrime) flush(send func([]byte) bool) bool {
	if p.pending == nil {
		return true
	}
	b := p.pending
	p.pending = nil
	p.due = time.Time{}
	if !send(b) {
		return false
	}
	p.stage.Written(time.Now())
	return true
}
func (p *agentPrime) forward(s *session.Session, raw []byte, pkt *rtp.Packet, opus bool, now time.Time, send func([]byte) bool) bool {
	valid := opus && len(raw) <= 1500 && singleOpus20(pkt.Payload)
	if !p.attempted {
		p.attempted = true
		if valid {
			p.stage = s.BeginQueueAgentAudio(now)
		}
		if p.stage == nil {
			return send(raw)
		}
		p.seq, p.ts, p.ssrc = pkt.SequenceNumber, pkt.Timestamp, pkt.SSRC
		if p.stage.Enabled() {
			p.pending = append([]byte(nil), raw...)
			p.due = now.Add(primeOpusLead)
			return true
		}
		if !send(raw) {
			return false
		}
		p.stage.Written(time.Now())
		return true
	}
	if !p.flush(send) || !send(raw) {
		return false
	}
	if p.stage != nil {
		p.stage.Second(now, time.Now(), valid && pkt.SSRC == p.ssrc && pkt.SequenceNumber == p.seq+1 && pkt.Timestamp-p.ts == opusStep)
		p.stage = nil
	}
	return true
}
