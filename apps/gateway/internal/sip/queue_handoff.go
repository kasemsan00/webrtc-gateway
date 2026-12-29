package sip

import (
	"encoding/binary"
	"time"

	"github.com/pion/rtp"
	"webrtc-sip-gateway/internal/session"
)

type queueHandoffOptions struct {
	paceAudio, stretchVideo, continuous        bool
	automatic, noTiming, noKeyframe, noMonitor bool
}

// A call retains these options even if the admin updates the policy.
func (s *Server) queueHandoffFor(destination string) queueHandoffOptions {
	if p := s.queueNumbers.Load(); p != nil {
		switch c := p.controls; c.Detection {
		case "automatic":
			return queueHandoffOptions{automatic: true, paceAudio: c.AdaptiveAudio, noTiming: !c.VideoTiming, noKeyframe: !c.AgentKeyframe, noMonitor: !c.Monitor}
		case "manual":
			return p.rules[destination]
		}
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
	auto       *autoPrompt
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
	if v.auto != nil {
		q.observeAutomatic(p, key, group)
		return
	}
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
	q.endPrompt()
}

func (q *videoQueue) endPrompt() {
	v := q.prompt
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
	if v.auto != nil && !v.auto.pacing {
		return true
	}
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
	estimator              reserveEstimator
	primer                 time.Duration
	data                   [maxPromptPackets][]byte
	head, size, sent       int
	firstTS                uint32
	hold, reserve          bool
	started, due           time.Time
	source, lastTS, nextTS uint32
	lastSeq, nextSeq       uint16
}

type promptAudio struct {
	agentOpus  bool
	auto       *session.Session
	timing     *session.QueueAudioTiming
	deciding   bool
	trialEnded bool
	ring       *promptRing
	seqOffset  uint16
	tsOffset   uint32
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
	if a.deciding {
		if a.decide() {
			if now.Before(r.due) {
				return nil
			}
		} else {
			b := r.data[r.head]
			a.ring = nil
			return b
		}
	}
	b := r.data[r.head]
	r.head = (r.head + 1) % len(r.data)
	r.size--
	r.sent++
	if a.auto != nil {
		a.auto.NoteFlowAudio()
	}
	// Keep a single 48 kHz timeline, not the discontinuous MOH clock.
	binary.BigEndian.PutUint16(b[2:], r.nextSeq)
	binary.BigEndian.PutUint32(b[4:], r.nextTS)
	r.nextSeq++
	r.nextTS += opusStep
	period := opusPeriod
	// Only the first waiting packet is held back. Packet two and
	// every subsequent packet keep their original absolute deadline.
	if r.sent == 1 {
		period -= r.primer
	}
	// Slew by at most one millisecond per packet. Keep manual and
	// unconfirmed clocks on their original pacing rules.
	if a.auto != nil && (r.reserve || r.hold) {
		period += r.estimator.trim
	} else if r.reserve && !r.hold && r.due.Sub(r.started) >= 1600*time.Millisecond {
		period -= time.Millisecond
	}
	r.due = r.due.Add(period)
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

// The first verified live Opus packet starts a new source even when a
// forward sequence jump ends the music. Do not flush buffered music in
// front of it. A reordered/duplicate packet or video cue alone cannot
// authorize skipping a sequence gap. Preserve all subsequent live losses.
func (a *promptAudio) liveBoundary(p *rtp.Packet, valid bool) bool {
	if a.auto == nil || !valid || a.ring == nil {
		return false
	}
	step := uint16(p.SequenceNumber - a.ring.lastSeq)
	if a.agentOpus {
		// A confirmed bridge may restart both RTP counters but retain its
		// SSRC. Avoid flushing the prompt in front of that first packet.
		// A small reordering, duplicate or video cue cannot prove a restart.
		ticks := int32(p.Timestamp - a.ring.lastTS)
		reset := int16(step) < -maxPromptPackets && (ticks > 12000 || ticks < -12000)
		return a.ring.source != p.SSRC || (step > 0 && step < 0x8000) || reset
	}
	return step == 1 && a.auto.QueueSourceChanged()
}

// forward runs on the RTP reader. Returning false stops the reader.
func (a *promptAudio) forward(b []byte, p *rtp.Packet, now time.Time, send func([]byte) bool) bool {
	return a.forwardOpus(b, p, p.PayloadType == 111, now, send)
}

func (a *promptAudio) forwardOpus(b []byte, p *rtp.Packet, negotiated bool, now time.Time, send func([]byte) bool) bool {
	r := a.ring
	if r == nil || len(b) < 12 {
		return send(b)
	}
	if a.deciding && r.size > 0 && !a.decide() {
		a.ring = nil
		return send(r.data[r.head]) && send(b)
	}
	valid := negotiated && singleOpus20(p.Payload) && len(b) <= 1500
	switch {
	case r.started.IsZero():
		r.firstTS = p.Timestamp
		if !valid || p.Timestamp > maxPromptStart {
			a.ring = nil
			return send(b)
		}
		r.source, r.started, r.due = p.SSRC, now, now.Add(promptLead)
		r.nextTS, r.nextSeq = p.Timestamp, p.SequenceNumber
	case r.switched(p) || a.liveBoundary(p, valid):
		// First live packet takes priority over pending music on hold.
		if a.auto != nil && a.timing != nil && valid {
			a.timing.BeginBridge(now, r.size, a.agentOpus, p.SSRC != r.source, int16(p.SequenceNumber-r.lastSeq), int32(p.Timestamp-r.lastTS))
		}
		a.seqOffset = r.nextSeq - p.SequenceNumber
		a.tsOffset = r.nextTS - p.Timestamp
		a.ring = nil
		a.mapLive(b, p)
		return send(b)
	case !valid || p.SequenceNumber != r.lastSeq+1 || r.size == len(r.data) ||
		(a.auto != nil && a.auto.QueueDirectPeer()) ||
		(!r.hold && ((!r.reserve && now.Sub(r.started) >= 2*time.Second) ||
			(r.reserve && r.size == 0 && r.estimator.target == 0 && now.Sub(r.started) >= 1600*time.Millisecond && !now.Before(r.due)))):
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
	if !r.hold && (r.reserve || now.Sub(r.started) >= 800*time.Millisecond) && p.Timestamp-r.lastTS < opusStep/2 {
		r.hold = true
	}
	if r.size == 0 && now.After(r.due) {
		// Do not catch up in a burst following a gap with an empty ring.
		r.due = now
	}
	if a.auto != nil && (r.reserve || r.hold) {
		e := &r.estimator
		e.observe(now, r, p.Timestamp-r.lastTS == opusStep)
		if !a.deciding && a.timing != nil {
			a.timing.Reserve(e.target, e.depth, max(e.peak, e.previous))
		}
	}
	i := (r.head + r.size) % len(r.data)
	r.data[i] = append(r.data[i][:0], b...)
	r.size++
	// The receiver can start consuming audio as soon as the first packet
	// arrives. Put packet two within its first 10 ms pull, but only when
	// both complete 20 ms frames are already buffered on the same clock.
	if a.auto != nil && r.reserve && !a.deciding && r.sent == 0 && r.size == 2 && p.Timestamp-r.lastTS == opusStep && r.due.Equal(r.started.Add(promptLead)) && now.Before(r.due) {
		r.primer = primeOpusLead
		r.due = r.due.Add(r.primer)
	}
	if !a.deciding && a.timing != nil {
		lead := time.Duration(0)
		if r.size == 1 && r.sent == 0 && r.due.Equal(r.started.Add(promptLead)) {
			lead = promptLead
		}
		a.timing.Buffer(lead, r.size)
	}
	r.lastTS, r.lastSeq = p.Timestamp, p.SequenceNumber
	return true
}
