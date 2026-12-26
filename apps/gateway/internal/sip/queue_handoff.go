package sip

import (
	"encoding/binary"
	"time"

	"github.com/pion/rtp"
)

type queueHandoffOptions struct {
	paceAudio, stretchVideo, continuous bool
}

// A call retains these options even if the admin updates the policy.
func (s *Server) queueHandoffFor(destination string) queueHandoffOptions {
	if p := s.queueNumbers.Load(); p != nil {
		return p.rules[destination]
	}
	return queueHandoffOptions{}
}

const (
	// Cover the gap from the end of file playback to the first MOH packet.
	promptLead  = 80 * time.Millisecond
	promptClock = 90000
)

// Accessed under videoQueue.mu. Asterisk sends the last clip frame before
// it starts ringing the agent. Spread the existing, silent-tail clip over
// that interval, with no replay, transcoding or delay on a new live source.
type promptVideo struct {
	timing     promptTiming
	continuous bool
	last       uint32
	started    time.Time
	source     uint32
	timer      *time.Timer
	armed      time.Time
}

func promptTimestamp(ts uint32) uint32 { return ts + ts/4 }

// Observe only validated RTP header lengths. No extra queue or reader.
// Discard only unstarted prompt frames when live video arrives ahead of
// schedule. A frame already handed to the reorder buffer must finish.
func (q *videoQueue) observePrompt(p videoUDPIngress, key frameKey, group bool) {
	v := q.prompt
	if v.started.IsZero() {
		// A standard RTP sender can randomize its initial timestamp.
		// Keep the legacy one-shot path restricted to the known prompt.
		if !group || !promptSPS(p.data) || (!v.continuous && (key.ts != 0 || p.data[0] != 0x80 || p.data[12]&31 != 7)) {
			q.prompt = nil
			return
		}
		v.started, v.source, v.last = p.arrived, key.source, key.ts
	}
	// Compare signed deltas so ordinary RTP timestamp wrap stays continuous.
	step := int32(key.ts - v.last)
	if v.continuous && group && key.source == v.source &&
		step < 3*promptClock && step > -3*promptClock &&
		(v.timing.live == nil || !v.timing.live()) {
		v.observeTime(p, key.ts)
		v.last = key.ts
		return
	}
	if !v.continuous && group && key.source == v.source && key.ts <= promptClock && p.arrived.Sub(v.started) < 1500*time.Millisecond {
		// The queue groups on the original frameKey. Map every fragment alike,
		// including the tail of an in-flight frame when a switch races with pop.
		binary.BigEndian.PutUint32(p.data[4:], promptTimestamp(key.ts))
		return
	}
	if v.timer != nil {
		v.timer.Stop()
	}
	q.prompt = nil
	for i := len(q.frames) - 1; i >= 0; i-- {
		f := q.frames[i]
		if f.media && !f.started && f.key.source == v.source {
			q.remove(i)
		}
	}
}

// No sleep while holding queue/reorder locks. The timer callback only
// signals the existing reader and never touches the playout state.
func (q *videoQueue) promptReady(key frameKey, now time.Time) bool {
	v := q.prompt
	ts := promptTimestamp(key.ts)
	due := v.started.Add(promptLead + time.Duration(ts)*time.Second/promptClock)
	if v.continuous {
		due = v.rollingDue(q.frames[0].packets[0])
	}
	if now.Before(due) {
		if !v.armed.Equal(due) {
			v.armed = due
			if v.timer == nil {
				v.timer = time.AfterFunc(due.Sub(now), q.signal)
			} else {
				v.timer.Reset(due.Sub(now))
			}
		}
		return false
	}
	return true
}

// Use the existing UDP reader's deadline as the playout clock. Asterisk can
// send an initial burst of MOH packets with timestamps only 1 ms apart,
// although each packet contains 20 ms of Opus. Keep a fixed-size buffer
// only for this short initial stream. Do not introduce a worker per call.
const (
	opusStep         = 960
	opusPeriod       = 20 * time.Millisecond
	maxPromptPackets = 12
	// File playback can mark a talkspurt and start at a fractional
	// packet (e.g. 192 ticks), or begin at a full 960 ticks. Bound the
	// initial clock check without treating its value as the frame size.
	maxPromptStart = 2 * opusStep
)

type promptRing struct {
	data                   [maxPromptPackets][]byte
	head, size, sent       int
	firstTS                uint32
	hold                   bool
	started, due           time.Time
	source, lastTS, nextTS uint32
	lastSeq, nextSeq       uint16
}

type promptAudio struct {
	ring      *promptRing
	seqOffset uint16
	tsOffset  uint32
}

func newPromptAudio() *promptAudio { return &promptAudio{ring: &promptRing{}} }

// Only support single-frame 20 ms Opus packets, identified by their TOC.
// Leave other negotiated packet times and multi-frame encodings alone.
func singleOpus20(payload []byte) bool {
	if len(payload) == 0 || payload[0]&3 != 0 {
		return false
	}
	config := payload[0] >> 3
	switch {
	case config < 12:
		return config%4 == 1
	case config < 16:
		return config%2 == 1
	default:
		return config%4 == 3
	}
}

func (a *promptAudio) deadline() time.Time {
	if a.ring != nil && a.ring.size > 0 {
		return a.ring.due
	}
	return time.Time{}
}

func (a *promptAudio) pop(now time.Time) []byte {
	r := a.ring
	if r == nil || r.size == 0 || now.Before(r.due) {
		return nil
	}
	b := r.data[r.head]
	r.head = (r.head + 1) % len(r.data)
	r.size--
	r.sent++
	// Keep a single 48 kHz timeline, not the discontinuous MOH clock.
	binary.BigEndian.PutUint16(b[2:], r.nextSeq)
	binary.BigEndian.PutUint32(b[4:], r.nextTS)
	r.nextSeq++
	r.nextTS += opusStep
	r.due = r.due.Add(opusPeriod)
	return b
}

// After the switch use only constant offsets. Preserve legitimate losses,
// reordering, DTX intervals and clock wrap on the new stream.
func (a *promptAudio) mapLive(b []byte, p *rtp.Packet) {
	if a.seqOffset != 0 || a.tsOffset != 0 {
		binary.BigEndian.PutUint16(b[2:], p.SequenceNumber+a.seqOffset)
		binary.BigEndian.PutUint32(b[4:], p.Timestamp+a.tsOffset)
	}
}

// A timestamp discontinuity with continuous sequence numbers can also
// be a bridge which kept the PBX SSRC. Only infer a new clock for a
// large step, never for a normal sequence gap or a reordered packet.
func (r *promptRing) switched(p *rtp.Packet) bool {
	step := int32(p.Timestamp - r.lastTS)
	return p.SSRC != r.source || (p.SequenceNumber == r.lastSeq+1 && (step > 12000 || step < -12000))
}

// forward runs on the RTP reader. Returning false stops the reader.
func (a *promptAudio) forward(b []byte, p *rtp.Packet, now time.Time, send func([]byte) bool) bool {
	r := a.ring
	if r == nil || len(b) < 12 {
		return send(b)
	}
	valid := p.PayloadType == 111 && singleOpus20(p.Payload) && len(b) <= 1500
	switch {
	case r.started.IsZero():
		r.firstTS = p.Timestamp
		if !valid || p.Timestamp > maxPromptStart {
			a.ring = nil
			return send(b)
		}
		r.source, r.started, r.due = p.SSRC, now, now.Add(promptLead)
		r.nextTS, r.nextSeq = p.Timestamp, p.SequenceNumber
	case r.switched(p):
		// First live packet takes priority over pending music on hold.
		a.seqOffset = r.nextSeq - p.SequenceNumber
		a.tsOffset = r.nextTS - p.Timestamp
		a.ring = nil
		a.mapLive(b, p)
		return send(b)
	case !valid || p.SequenceNumber != r.lastSeq+1 || r.size == len(r.data) || (!r.hold && now.Sub(r.started) >= 2*time.Second):
		// Unexpected format, genuine loss, or longer wait. Release held
		// packets in order and retain source deltas for this stream.
		for r.size > 0 {
			if !send(a.pop(r.due)) {
				return false
			}
		}
		a.tsOffset = r.nextTS - opusStep - r.lastTS
		a.ring = nil
		a.mapLive(b, p)
		return send(b)
	}
	// Asterisk's music-on-hold burst confirms this is a queue. Keep
	// pacing until the bridge changes source if the agent answers late.
	// Otherwise the initial detection window expires after two seconds.
	if !r.hold && now.Sub(r.started) >= 800*time.Millisecond && p.Timestamp-r.lastTS < opusStep/2 {
		r.hold = true
	}
	if r.size == 0 && now.After(r.due) {
		// Do not catch up in a burst following a gap with an empty ring.
		r.due = now
	}
	i := (r.head + r.size) % len(r.data)
	r.data[i] = append(r.data[i][:0], b...)
	r.size++
	r.lastTS, r.lastSeq = p.Timestamp, p.SequenceNumber
	return true
}
