package sip

import (
	"encoding/binary"
	"net/netip"
	"time"

	"github.com/pion/rtp"

	"webrtc-sip-gateway/internal/session"
)

// Owned by videoQueue.mu. Observe the start of an H.264 stream in place.
// Until the cadence is implausible for a live camera no timer is armed
// and no frame, including the first keyframe, waits for another packet.
type autoPrompt struct {
	sess                  *session.Session
	key, pacing, disabled bool
	steps                 int
	seq                   uint16
}

func (q *videoQueue) observeAutomatic(p videoUDPIngress, key frameKey, group bool) {
	v := q.prompt
	a := v.auto
	if !group || a.sess.QueueDirectPeer() {
		q.prompt = nil
		return
	}
	if !session.ValidVideoRTP(p.data) {
		return
	}
	seq := binary.BigEndian.Uint16(p.data[2:])
	if v.started.IsZero() {
		v.started, v.source, v.last = p.arrived, key.source, key.ts
		a.seq = seq
	}
	delta := int32(key.ts - v.last)
	elapsed := p.arrived.Sub(v.started)
	if key.source != v.source || delta >= 3*promptClock || delta <= -3*promptClock || a.sess.QueueSourceChanged() ||
		(a.sess.QueueAnswered() && (p.arrived.Sub(v.timing.prevAt) > 250*time.Millisecond || promptSPS(p.data))) {
		if !a.pacing {
			q.prompt = nil
			return
		}
		q.endPrompt()
		return
	}
	if !a.pacing && elapsed > introWindow {
		q.prompt = nil
		return
	}
	if !a.key && elapsed <= 250*time.Millisecond {
		// Cameras can start with SEI or an AUD, and SPS/PPS can be in SDP.
		// A valid IDR start is sufficient alongside strong burst evidence.
		var header rtp.Header
		if n, err := header.Unmarshal(p.data); err == nil && n < len(p.data) {
			b := p.data[n:]
			a.key = promptSPS(p.data) || b[0]&31 == 5 || (len(b) > 1 && b[0]&31 == 28 && b[1]&0x9f == 0x85)
		}
	}
	if int16(seq-a.seq) > 0 {
		if delta > 0 {
			if delta <= 9000 && a.seq+1 == seq {
				a.steps++
			} else {
				a.steps = 0
			}
			v.last = key.ts
		}
		a.seq = seq
	}
	c := &v.timing
	v.observeTime(p, key.ts)
	if !a.pacing {
		// No single timestamp jump, IDR burst (one timestamp), reorder, or
		// random initial clock can qualify as a file. Count distinct frames.
		burst := a.steps >= 4 && c.early >= 120 && elapsed <= 150*time.Millisecond
		badClock := c.hz != 0 && !c.restored
		if a.key && (burst || badClock) && a.sess.DetectQueuePrompt(badClock) && !a.disabled {
			a.pacing = true
			c.report = a.sess.NoteQueueClock
			c.report(c.hz, c.early, c.late)
		} else if c.hz != 0 {
			binary.BigEndian.PutUint32(p.data[4:], key.ts)
		}
	}
}

// The RTP consumer makes the same decision for reset, gate, graph and
// keyframe recovery. Endpoint-only NAT rebinding and brief reordering
// cannot turn ordinary video into an agent handoff.
type queueSource struct {
	addr    netip.AddrPort
	at      time.Time
	firstTS uint32
	steps   int
}

// A remote agent may not have a local session at all. A low-origin file
// clock, multiple frames, silence and a new unrelated clock together can
// still identify a prompt. A pause with an advancing clock is insufficient.
func (v queueSource) promptReset(prev, next uint32, at time.Time) bool {
	if v.firstTS > promptClock || v.steps < 5 || v.at.IsZero() {
		return false
	}
	gap := at.Sub(v.at)
	if gap < 700*time.Millisecond || gap > 2*time.Minute {
		return false
	}
	delta := int64(int32(next - prev))
	if delta <= 3*promptClock && delta >= -3*promptClock {
		return false
	}
	skew := delta - int64(gap)*promptClock/int64(time.Second)
	return skew > 3*promptClock || skew < -3*promptClock
}

func (v queueSource) change(sess *session.Session, p *rtp.Packet, addr netip.AddrPort, at time.Time,
	lastSeq uint16, lastTS uint32, haveLast bool) string {
	if sess.QueueSignalled() {
		return "switch-signal"
	}
	if !sess.QueueWaiting() || sess.QueuePeerRinging() {
		return ""
	}
	if haveLast {
		delta := int32(p.Timestamp - lastTS)
		seq := int16(p.SequenceNumber - lastSeq)
		moved := v.addr.IsValid() && addr.IsValid() && v.addr != addr
		gap := !v.at.IsZero() && at.Sub(v.at) > 300*time.Millisecond
		if delta > 3*promptClock || delta < -3*promptClock {
			if seq > 0 || seq < -64 || gap || moved {
				return "timestamp-jump"
			}
		}
		if (seq < -64 || seq > 2048) && (moved || delta > promptClock/2 || delta < -promptClock/2 || (gap && sess.QueueAnswered())) {
			return "sequence-restart"
		}
		if moved && sess.QueueAnswered() && (gap || seq != 1 && (delta > 9000 || delta < -9000)) {
			return "rtp-source"
		}
	}
	if sess.MatchesQueueCamera(p.Payload, at) {
		return "paired-camera"
	}
	return ""
}
