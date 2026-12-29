package session

import (
	"fmt"
	"hash/maphash"
	"sync/atomic"
	"time"
)

// A late incoming offer is useful even for a PBX that sends perfectly
// spaced video. Matching the dialled endpoint protects an ordinary direct
// call before its camera starts. Re-evaluate uniqueness on actual accept.
func (s *Session) NoteBridgeOffer(other *Session) {
	q := s.flow()
	if q == nil || other == nil || other == s || other.GetState() == StateEnded || s.IsSFUMode() || other.IsSFUMode() {
		return
	}
	out, from, dst, _ := s.GetCallInfo()
	in, caller, to, _ := other.GetCallInfo()
	if out != "outbound" || in != "inbound" || bridgedSIPUser(from) == "" || bridgedSIPUser(from) != bridgedSIPUser(caller) {
		return
	}
	_, _, _, _, user, _, _ := other.GetSIPAuthContext()
	if user == "" {
		user = bridgedSIPUser(to)
	}
	if user == "" {
		return
	}
	if bridgedSIPUser(dst) == bridgedSIPUser(user) {
		q.evidence.CompareAndSwap(flowUnclassified, flowDirect)
	} else if s.GetState() == StateActive && q.first.Load() != 0 {
		q.ringing.Store(true)
		q.evidence.CompareAndSwap(flowUnclassified, flowOffered)
	}
}

// Called after a successful accept and unique two-way pairing by
// FindBridgedGatewayPeer. A normal direct call rings before the outbound
// 200 OK. Queue PBXs can answer first and send a prompt for several seconds.
// This observation never changes the SIP request URI or bridges media.
func (s *Session) NoteBridgeAnswer(agent *Session, now time.Time) {
	q := s.flow()
	if q == nil || agent == nil || s == agent || s.GetState() == StateEnded || agent.GetState() != StateActive || s.IsSFUMode() || agent.IsSFUMode() {
		return
	}
	out, from, dst, _ := s.GetCallInfo()
	in, caller, to, _ := agent.GetCallInfo()
	if out != "outbound" || in != "inbound" || bridgedSIPUser(from) == "" || bridgedSIPUser(from) != bridgedSIPUser(caller) {
		return
	}
	_, _, _, _, recipient, _, _ := agent.GetSIPAuthContext()
	if recipient == "" {
		recipient = bridgedSIPUser(to)
	}
	first := q.first.Load()
	earlyMedia := first != 0 && now.UnixMilli()-first >= 300 && s.GetState() == StateActive
	sameTarget := recipient != "" && bridgedSIPUser(dst) == bridgedSIPUser(recipient)
	view := &queueTrace{peerView: q}
	if q.monitor {
		view.leg = &legTiming{offer: agent.offerTiming.Load()}
		view.leg.ok.Store(agent.insights.ok.Load())
		view.leg.accept = agent.insights.accept.Load()
	}
	if !agent.queueVideo.CompareAndSwap(nil, view) {
		return
	}
	if view.leg != nil {
		q.matched.Store(view.leg)
	}
	if sameTarget && (q.evidence.Load() == flowBurst || q.evidence.Load() == flowClock) && q.agent.Load() == 0 {
		q.evidence.CompareAndSwap(flowBurst, flowDirect)
		q.evidence.CompareAndSwap(flowClock, flowDirect)
	}
	if sameTarget || !earlyMedia {
		q.evidence.CompareAndSwap(flowUnclassified, flowDirect)
	} else {
		q.evidence.CompareAndSwap(flowUnclassified, flowPaired)
	}
	if q.evidence.Load() == flowDirect && sameTarget {
		if q.directAccepted.CompareAndSwap(0, now.UnixMilli()) && q.monitor && s.PathEnabled() {
			// Only measure the caller-to-recipient path for Direct. This
			// observation can never trigger a queue audio/video transition.
			q.opus.Store(&bridgeOpus{seed: maphash.MakeSeed(), until: now.Add(2 * time.Second), direct: true})
		}
	}
	if q.evidence.Load() < flowManual || !q.answer.CompareAndSwap(0, now.UnixMilli()) {
		return
	}
	fmt.Printf("[%s] queue_agent_answer peer=%s evidence=%s\n", s.ID, agent.ID, flowEvidence[q.evidence.Load()])
	if q.camera && earlyMedia && q.evidence.Load() > flowManual && q.fileCadence.Load() && q.agent.Load() == 0 &&
		!s.IsNonH264Video() && !agent.IsNonH264Video() {
		q.cue.Store(&firstPictureCue{ready: make(chan struct{}), done: s.Done()})
	}
	if q.evidence.Load() > flowManual && (q.monitor || q.paceAgent.Load() || q.cue.Load() != nil) {
		q.opus.Store(&bridgeOpus{seed: maphash.MakeSeed(), until: now.Add(2 * time.Second)})
	}
	if q.agent.Load() == 0 {
		q.cameraMatch.Store(&queueCameraMatch{seed: maphash.MakeSeed(), until: now.Add(4 * time.Second)})
	}
	if !q.camera || q.delivered.Load() != 0 {
		return
	}
	if q.agent.Load() == 0 {
		q.idrProof.Store(&queueIDRProof{seed: maphash.MakeSeed(), until: now.Add(queueIDRProofTTL)})
	}
	// One finite worker per confirmed handoff only. The normal startup
	// PLI may have landed before the PBX started forwarding the agent.
	wake := make(chan struct{}, 1)
	q.wake.Store(&wake)
	go s.refreshQueueCamera(agent, q, view, wake)
}

// Short-lived correlation for a relay rewriting SSRC, sequence and clock.
// Store only process-local fingerprints of recent camera slices, never
// common SPS/PPS, audio, or the compressed payload itself.
type queueCameraMatch struct {
	seed   maphash.Seed
	until  time.Time
	pos    atomic.Uint32
	recent [32]atomic.Uint64
}

func (m *queueCameraMatch) signature(payload []byte) uint64 {
	if len(payload) < 32 {
		return 0
	}
	nal := payload[0] & 31
	if nal == 28 {
		nal = payload[1] & 31
	}
	if nal != 1 && nal != 5 {
		return 0
	}
	return maphash.Bytes(m.seed, payload)
}
func (s *Session) noteQueueCameraSlice(payload []byte) {
	view := s.queueVideo.Load()
	if view == nil || view.peerView == nil {
		return
	}
	q := view.peerView
	if m := q.cameraMatch.Load(); m != nil {
		if q.agent.Load() != 0 || time.Now().After(m.until) {
			q.cameraMatch.CompareAndSwap(m, nil)
			return
		}
		if sig := m.signature(payload); sig != 0 {
			m.recent[m.pos.Add(1)%uint32(len(m.recent))].Store(sig)
		}
	}
}
func (s *Session) MatchesQueueCamera(payload []byte, at time.Time) bool {
	q := s.flow()
	if q == nil || q.agent.Load() != 0 {
		return false
	}
	m := q.cameraMatch.Load()
	if m == nil || at.After(m.until) || at.UnixMilli() < q.answer.Load() {
		return false
	}
	sig := m.signature(payload)
	if sig == 0 {
		return false
	}
	for i := range m.recent {
		if m.recent[i].Load() == sig {
			return true
		}
	}
	return false
}

const (
	// Audio can reach the switch ahead of the first video burst.
	// Avoid an audio-only speculative PLI while that burst is in flight.
	queueOpusRefreshMinAge = 50 * time.Millisecond
	queueCameraFallback    = 220 * time.Millisecond
	queueCameraRetry       = 150 * time.Millisecond
	// A paired agent can already be sending IDRs while the PBX still
	// forwards only the prompt. Keep a bounded refresh for the live path.
	queueBridgeDeadline = 600 * time.Millisecond
	// Keep the second of the same two PLIs for late source transitions.
	// Other feedback resumes on the old deadline even while we wait.
	queueBridgeRescue = 1600 * time.Millisecond
)

func (s *Session) reserveQueueCameraFeedback(now time.Time) bool {
	view := s.queueVideo.Load()
	if view == nil || view.peerView == nil {
		return false
	}
	q := view.peerView
	if !q.camera || q.wake.Load() == nil || q.delivered.Load() != 0 {
		return false
	}
	age := now.UnixMilli() - q.answer.Load()
	if age < 0 || age > (queueBridgeDeadline+queueCameraRetry).Milliseconds() {
		return false
	}
	if q.monitor {
		q.deferred.Add(1)
	}
	return true
}

// Caller holds s.mu. Preserve priming for SDP and every early media target.
// On a confirmed direct call with both parameter sets, requesting another
// picture before a destination exists wastes the encoder's refresh window.
// SetAsteriskEndpoints will kick the decoder as soon as the port is usable.
func (s *Session) reserveDirectCameraFeedbackLocked() bool {
	q := s.flow()
	if q == nil || !q.camera || q.evidence.Load() != flowDirect || s.Direction != "outbound" ||
		(s.State != StateConnecting && s.State != StateRinging) || !s.mediaForwardReady ||
		s.AsteriskVideoAddr != nil || !s.sipVideoDestReadyAt.IsZero() || len(s.CachedSPS) == 0 || len(s.CachedPPS) == 0 ||
		(s.SIPVideoCodec != "" && s.SIPVideoCodec != VideoCodecH264) {
		return false
	}
	if q.monitor {
		q.deferred.Add(1)
	}
	return true
}

// Advance just the existing first retry for a newly answered direct
// peer still waiting for the first SIP picture. Do not create a second
// burst or change steady-state switch/queue recovery.
func (s *Session) firstDirectPicturePending(now time.Time) bool {
	q := s.flow()
	if q == nil || !q.camera || q.evidence.Load() != flowDirect {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	age := now.Sub(s.bridgedPeerAnsweredAt)
	return s.Direction == "outbound" && !s.bridgedPeerAnsweredAt.IsZero() && age >= 0 && age <= 500*time.Millisecond &&
		s.AsteriskVideoAddr != nil && s.LastUplinkKeyframe.IsZero() && !s.uplinkIDRInFlight &&
		(s.SIPVideoCodec == "" || s.SIPVideoCodec == VideoCodecH264)
}

// A marker here is a successful SIP write on the agent leg, not proof
// that the PBX delivered a decodable picture on the other leg.
func (s *Session) noteQueueCameraIDR(now time.Time) {
	s.observeCameraWrite(now)
	view := s.queueVideo.Load()
	if view == nil || view.peerView == nil {
		return
	}
	q := view.peerView
	if (!q.monitor && !q.camera) || q.answer.Load() == 0 || q.delivered.Load() != 0 {
		return
	}
	ms := now.UnixMilli()
	q.firstCameraIDR.CompareAndSwap(0, ms)
	if source := q.agent.Load(); source != 0 && ms >= source {
		q.nextCameraIDR.CompareAndSwap(0, ms)
	}
}

func (s *Session) refreshQueueCamera(agent *Session, q, view *queueTrace, wake <-chan struct{}) {
	defer q.wake.Store(nil)
	callerDone, agentDone := s.Done(), agent.Done()
	timer := time.NewTimer(queueCameraFallback)
	defer timer.Stop()
	if q.agent.Load() == 0 {
		select {
		case <-callerDone:
			return
		case <-agentDone:
			return
		case <-wake:
		case <-timer.C:
		}
	}
	// At most two attempts, tied to both call lifetimes and a single
	// accepted peer. Never hold a session lock across an RTCP write.
	for attempt := 1; attempt <= 2; attempt++ {
		// The first camera IDR has already left the agent leg. Another PLI
		// cannot help while that leg is still outside the caller's bridge.
		// A real source transition wakes us immediately. With no IDR at all,
		// leave the normal 220 ms fallback alone to start a silent encoder.
		// An exact live Opus match may advance only the first request.
		// Keep the retry for evidence from video or the rescue deadline.
		if q.agent.Load() == 0 && q.firstCameraIDR.Load() != 0 && !(attempt == 1 && q.audioBridge.Load()) {
			deadline := queueBridgeDeadline
			if attempt == 2 {
				deadline = queueBridgeRescue
			}
			left := time.Until(time.UnixMilli(q.answer.Load()).Add(deadline))
			if left > 0 {
				timer.Reset(min(left, deadline))
			waitForBridge:
				for {
					select {
					case <-callerDone:
						return
					case <-agentDone:
						return
					case <-wake:
						if attempt == 1 || q.agent.Load() != 0 {
							break waitForBridge
						}
					case <-timer.C:
						break waitForBridge
					}
				}
			}
		}
		// The first packet of an aligned IDR wakes the ordinary switch
		// worker before the marker reaches the gate. Give this burst a
		// short chance to complete. Never extend an unproven transition.
		if c := q.cue.Load(); attempt == 1 && c != nil && c.used.Load() && c.reason.Load() == cueAudio &&
			q.agent.Load() != 0 && q.ready.Load() == 0 && q.rejected.Load() == 0 {
			timer.Reset(10 * time.Millisecond)
			select {
			case <-callerDone:
				return
			case <-agentDone:
				return
			case <-timer.C:
			}
		}
		// A paced replacement IDR is already arriving. Give its fragments
		// one bounded chance to finish before spending the last request.
		if until := q.assemblingUntil.Load(); attempt == 2 && until > 0 && q.ready.Load() == 0 {
			if left := time.Until(time.UnixMilli(until)); left > 0 {
				timer.Reset(min(left, queueCameraRetry))
				select {
				case <-callerDone:
					return
				case <-agentDone:
					return
				case <-timer.C:
				}
			}
		}
		if q.delivered.Load() != 0 || q.ready.Load() != 0 || s.queueVideo.Load() != q || s.GetState() != StateActive {
			return
		}
		agent.mu.Lock()
		if agent.queueVideo.Load() != view || agent.State != StateActive {
			agent.mu.Unlock()
			return
		}
		shot := agent.prepareCameraFeedbackLocked("pli", true, true, nil)
		agent.mu.Unlock()
		if shot.ready && q.delivered.Load() == 0 && sendPreparedWebRTCFeedback(agent.ID, shot) {
			shot.reason = "queue-answer"
			sent := time.Now()
			agent.recordWebRTCFeedbackSent(shot, sent, true)
			q.firstRequest.CompareAndSwap(0, sent.UnixMilli())
			q.requests.Add(1)
			fmt.Printf("[%s] queue_agent_camera_pli peer=%s attempt=%d\n", s.ID, agent.ID, attempt)
		}
		if attempt == 2 {
			return
		}
		timer.Reset(queueCameraRetry)
		select {
		case <-callerDone:
			return
		case <-agentDone:
			return
		case <-timer.C:
		}
	}
}
