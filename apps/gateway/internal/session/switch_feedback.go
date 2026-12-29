package session

import (
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/config"
)

type switchFeedbackAuthority struct {
	generation int
	mediaEpoch uint64
}

type sipFeedbackSnapshot struct {
	authorized    bool
	ready         bool
	kind          string
	conn          *net.UDPConn
	rtpConn       *net.UDPConn
	rtcpConn      *net.UDPConn
	targets       []videoFeedbackTarget
	senderSSRC    uint32
	mediaSSRC     uint32
	firSeq        uint8
	count         int
	trigger       string
	force         bool
	learnedSource string
}

type webRTCFeedbackSnapshot struct {
	reason     string
	authorized bool
	ready      bool
	throttled  bool
	kind       string
	pc         *webrtc.PeerConnection
	writeRTCP  func([]rtcp.Packet) error
	ssrc       uint32
	firSeq     uint8
	count      int
}

func (s *Session) feedbackAuthorityLocked(authority *switchFeedbackAuthority) bool {
	return authority == nil || (s.MediaEpoch == authority.mediaEpoch && s.SwitchGeneration == authority.generation)
}

func normalizedVideoFeedbackTransport(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case config.SIPVideoFeedbackTransportRTP, config.SIPVideoFeedbackTransportRTCP, config.SIPVideoFeedbackTransportDual:
		return mode
	default:
		return config.SIPVideoFeedbackTransportAuto
	}
}

func (s *Session) prepareSIPFeedbackLocked(kind string, force bool, trigger string, now time.Time, authority *switchFeedbackAuthority) sipFeedbackSnapshot {
	snapshot := sipFeedbackSnapshot{authorized: s.feedbackAuthorityLocked(authority), kind: kind, trigger: trigger, force: force}
	if !snapshot.authorized {
		return snapshot
	}

	destAddr := cloneUDPAddr(s.AsteriskVideoAddr)
	rtpConn := s.VideoRTPConn
	rtcpConn := s.VideoRTCPConn
	if rtcpConn == nil {
		rtcpConn = rtpConn
	}
	if rtpConn == nil {
		rtpConn = rtcpConn
	}
	conn := rtcpConn
	if conn == nil {
		conn = rtpConn
	}
	senderSSRC := s.VideoSSRC
	if senderSSRC == 0 {
		senderSSRC = 0x87654321
	}
	mediaSSRC := s.RemoteVideoSSRC
	snapshot.conn = conn
	snapshot.rtpConn = rtpConn
	snapshot.rtcpConn = rtcpConn
	snapshot.senderSSRC = senderSSRC
	snapshot.mediaSSRC = mediaSSRC

	if kind == "fir" {
		snapshot.firSeq = s.FIRSeq
		s.FIRSeq++
	}
	if destAddr == nil || conn == nil || mediaSSRC == 0 {
		return snapshot
	}

	if kind == "pli" {
		allowBypass := force && trigger == "watchdog-fir"
		if force && trigger == "switch" && s.isSwitchVideoRecoveryActiveLocked(now) && s.SwitchVideoRecoveryOneShotPLI {
			s.SwitchVideoRecoveryOneShotPLI = false
			allowBypass = true
		}
		minInterval := pliMinInterval
		if force {
			minInterval = pliForceMinInterval
		}
		if !allowBypass && ((!s.LastSipPLISent.IsZero() && now.Sub(s.LastSipPLISent) < minInterval) ||
			(!force && !s.LastKeyframe.IsZero() && now.Sub(s.LastKeyframe) <= pliKeyframeGrace)) {
			return snapshot
		}
	}
	if kind == "fir" {
		if !s.LastSipFIRSent.IsZero() && now.Sub(s.LastSipFIRSent) < sipFIRMinInterval {
			return snapshot
		}
	}

	learnedAddr := cloneUDPAddr(s.AsteriskVideoRTCPAddr)
	useFallback := now.Before(s.VideoRTCPFallbackUntil)
	snapshot.learnedSource = s.VideoRTCPSource
	snapshot.targets = buildVideoFeedbackTargets(s.feedbackModeLocked(), destAddr, learnedAddr, useFallback)
	if len(snapshot.targets) == 0 {
		return snapshot
	}

	s.PLISent++
	s.LastPLISent = now
	s.LastSipPLISent = now
	if kind == "fir" {
		s.LastSipFIRSent = now
	}
	snapshot.count = s.PLISent
	snapshot.ready = true
	return snapshot
}

func sendPreparedSIPFeedback(id string, snapshot sipFeedbackSnapshot) {
	if !snapshot.ready {
		return
	}
	rr := &rtcp.ReceiverReport{SSRC: snapshot.senderSSRC}
	var feedback rtcp.Packet
	if snapshot.kind == "fir" {
		feedback = &rtcp.FullIntraRequest{
			SenderSSRC: snapshot.senderSSRC, MediaSSRC: snapshot.mediaSSRC,
			FIR: []rtcp.FIREntry{{SSRC: snapshot.mediaSSRC, SequenceNumber: snapshot.firSeq}},
		}
	} else {
		feedback = &rtcp.PictureLossIndication{SenderSSRC: snapshot.senderSSRC, MediaSSRC: snapshot.mediaSSRC}
	}
	out, err := rtcp.Marshal([]rtcp.Packet{rr, feedback})
	if err != nil {
		fmt.Printf("[%s] error marshalling switch %s: %v\n", id, snapshot.kind, err)
		return
	}
	for _, target := range snapshot.targets {
		conn := feedbackConnForTarget(target, snapshot.rtpConn, snapshot.rtcpConn)
		if conn == nil {
			conn = snapshot.conn
		}
		if conn == nil {
			continue
		}
		if _, err := conn.WriteToUDP(out, target.Addr); err != nil {
			fmt.Printf("[%s] error sending %s to %s %s: %v\n", id, snapshot.kind, target.Kind, target.Addr, err)
			continue
		}
		fmt.Printf("[%s] 📡 Sent %s to %s %s (%s)\n", id, strings.ToUpper(snapshot.kind), target.Kind, target.Addr, target.Label)
	}
}

func (s *Session) prepareWebRTCFeedbackLocked(kind string, force bool, authority *switchFeedbackAuthority) webRTCFeedbackSnapshot {
	return s.prepareWebRTCFeedbackLockedWithBypass(kind, force, false, authority)
}

func (s *Session) prepareWebRTCFeedbackLockedWithBypass(kind string, force, bypassThrottle bool, authority *switchFeedbackAuthority) webRTCFeedbackSnapshot {
	shot := s.prepareCameraFeedbackLocked(kind, force, bypassThrottle, authority)
	// Multiple independent startup, loss and SIP refresh requests often
	// arrive before the PBX can forward the first IDR. Let the queue worker
	// own that short interval. Never postpone RTP or consume a throttle slot.
	if shot.ready && authority == nil && (s.reserveQueueCameraFeedback(time.Now()) || s.reserveDirectCameraFeedbackLocked()) {
		shot.ready = false
		shot.throttled = true
	}
	return shot
}

func (s *Session) prepareCameraFeedbackLocked(kind string, force, bypassThrottle bool, authority *switchFeedbackAuthority) webRTCFeedbackSnapshot {
	snapshot := webRTCFeedbackSnapshot{authorized: s.feedbackAuthorityLocked(authority), kind: kind}
	if !snapshot.authorized {
		return snapshot
	}
	pc := s.PeerConnection
	writeRTCP := s.writeWebRTCRTCP
	if pc == nil && writeRTCP == nil {
		return snapshot
	}
	now := time.Now()
	if !bypassThrottle {
		if kind == "pli" && webrtcPLIThrottled(force, s.LastWebRTCPLISent, now) {
			snapshot.throttled = true
			return snapshot
		}
		if !force && kind == "fir" && !s.LastWebRTCFIRSent.IsZero() && now.Sub(s.LastWebRTCFIRSent) < webrtcFIRMinInterval {
			snapshot.throttled = true
			return snapshot
		}
	}
	if pc != nil {
		for _, receiver := range pc.GetReceivers() {
			track := receiver.Track()
			if track == nil || track.Kind() != webrtc.RTPCodecTypeVideo {
				continue
			}
			snapshot.pc = pc
			if writeRTCP != nil {
				snapshot.writeRTCP = writeRTCP
			} else {
				snapshot.writeRTCP = pc.WriteRTCP
			}
			snapshot.ssrc = uint32(track.SSRC())
			snapshot.ready = true
			if kind == "fir" {
				snapshot.firSeq = s.FIRSeq
				snapshot.count = s.PLISent + 1
			}
			break
		}
	} else if writeRTCP != nil {
		// Test-only path when a custom RTCP writer is injected without a live PeerConnection.
		snapshot.writeRTCP = writeRTCP
		snapshot.ssrc = s.VideoSSRC
		if snapshot.ssrc == 0 {
			snapshot.ssrc = 1
		}
		snapshot.ready = true
		if kind == "fir" {
			snapshot.firSeq = s.FIRSeq
			snapshot.count = s.PLISent + 1
		}
	}
	return snapshot
}

// recordWebRTCFeedbackSent updates PLI/FIR timestamps and counters only after
// WriteRTCP succeeds so failed pre-DTLS kicks do not burn throttle windows.
func (s *Session) recordWebRTCFeedbackSent(snapshot webRTCFeedbackSnapshot, sentAt time.Time, recordBrowserIDRRequest bool) {
	if s == nil || !snapshot.ready {
		return
	}
	s.mu.Lock()
	reason := snapshot.reason
	if reason == "" {
		reason = "generic"
	}
	s.insights.feedback(snapshot.kind+"/"+reason, sentAt)
	if snapshot.kind == "pli" {
		s.LastWebRTCPLISent = sentAt
	}
	if snapshot.kind == "fir" {
		s.FIRSeq++
		s.PLISent++
		s.LastPLISent = sentAt
		s.LastWebRTCFIRSent = sentAt
	}
	if recordBrowserIDRRequest {
		s.lastBrowserIDRRequest = sentAt
	}
	s.mu.Unlock()
}

func sendPreparedWebRTCFeedback(id string, snapshot webRTCFeedbackSnapshot) bool {
	if !snapshot.ready {
		return false
	}
	writeFn := snapshot.writeRTCP
	if writeFn == nil && snapshot.pc != nil {
		writeFn = snapshot.pc.WriteRTCP
	}
	if writeFn == nil {
		return false
	}
	var packet rtcp.Packet
	if snapshot.kind == "fir" {
		packet = &rtcp.FullIntraRequest{
			SenderSSRC: snapshot.ssrc, MediaSSRC: snapshot.ssrc,
			FIR: []rtcp.FIREntry{{SSRC: snapshot.ssrc, SequenceNumber: snapshot.firSeq}},
		}
	} else {
		packet = &rtcp.PictureLossIndication{MediaSSRC: snapshot.ssrc}
	}
	if err := writeFn([]rtcp.Packet{packet}); err != nil {
		if !strings.Contains(err.Error(), "DTLS transport has not started yet") &&
			!strings.Contains(err.Error(), "read/write on closed pipe") {
			fmt.Printf("[%s] error sending switch %s to WebRTC: %v\n", id, snapshot.kind, err)
		}
		return false
	}
	return true
}

func (s *Session) sendSIPFeedback(kind string, force bool, trigger string, authority *switchFeedbackAuthority) bool {
	now := time.Now()
	if strings.TrimSpace(trigger) == "" {
		trigger = kind
	}
	if aux := s.AuxVideo(); aux != nil && aux.IsPrimaryVideo() && aux.HasDownlink() {
		return aux.RequestKeyframeFromSIP(trigger)
	}
	s.mu.Lock()
	decision := DecideSIPKeyframeFeedback(s.sipKeyframeFeedbackInputLocked(kind, now))
	if decision.PendingRTCP {
		s.queuePendingSIPRTCPLocked(kind, trigger, force, authority)
	}
	id := s.ID
	s.mu.Unlock()

	if decision.SendINFO {
		s.requestSIPKeyframeINFO(trigger)
	}
	if !decision.SendRTCP {
		if decision.Reason != "" {
			if decision.Escalated {
				fmt.Printf("[%s] sip_rtcp_fb_skipped kind=%s trigger=%s reason=%s escalated=return-recovery\n", id, kind, trigger, decision.Reason)
			} else {
				fmt.Printf("[%s] sip_rtcp_fb_skipped kind=%s trigger=%s reason=%s\n", id, kind, trigger, decision.Reason)
			}
		}
		return true
	}

	s.mu.Lock()
	snapshot := s.prepareSIPFeedbackLocked(kind, force, trigger, now, authority)
	s.mu.Unlock()
	if !snapshot.authorized {
		return false
	}
	if decision.Escalated {
		fmt.Printf("[%s] sip_rtcp_fb_escalated kind=%s trigger=%s reason=return-recovery\n", id, kind, trigger)
	}
	sendPreparedSIPFeedback(id, snapshot)
	return true
}

func (s *Session) sendWebRTCFeedback(kind string, authority *switchFeedbackAuthority) bool {
	return s.sendWebRTCFeedbackWithForce(kind, false, authority)
}

func (s *Session) sendWebRTCFeedbackWithForce(kind string, force bool, authority *switchFeedbackAuthority) bool {
	s.mu.Lock()
	snapshot := s.prepareWebRTCFeedbackLocked(kind, force, authority)
	id := s.ID
	s.mu.Unlock()
	if !snapshot.authorized {
		return false
	}
	if snapshot.throttled {
		fmt.Printf("[%s] webrtc_%s_throttled force=%v\n", id, kind, force)
		return true
	}
	if sendPreparedWebRTCFeedback(id, snapshot) {
		s.recordWebRTCFeedbackSent(snapshot, time.Now(), false)
	}
	return true
}

// webrtcPLIThrottled reports whether a browser PLI must be dropped.
// Forced sends, including the proactive schedule, skip the 400ms generic
// window and use the 1s overall cap. Unforced sends, including a real SIP
// PLI/FIR forwarded to the browser, keep the 400ms window.
func webrtcPLIThrottled(force bool, lastSent, now time.Time) bool {
	if lastSent.IsZero() {
		return false
	}
	age := now.Sub(lastSent)
	if force {
		return age < webrtcPLIOverallMinInterval
	}
	return age < webrtcPLIMinInterval
}

func (s *Session) SendSwitchFIRToAsterisk(generation int, mediaEpoch uint64) bool {
	return s.sendSIPFeedback("fir", false, "switch", &switchFeedbackAuthority{generation, mediaEpoch})
}

func (s *Session) SendSwitchPLIToAsteriskForced(generation int, mediaEpoch uint64, trigger string) bool {
	return s.sendSIPFeedback("pli", true, trigger, &switchFeedbackAuthority{generation, mediaEpoch})
}

func (s *Session) SendSwitchFIRToWebRTC(generation int, mediaEpoch uint64) bool {
	return s.sendWebRTCFeedbackWithForce("fir", true, &switchFeedbackAuthority{generation, mediaEpoch})
}

func (s *Session) SendSwitchPLIToWebRTC(generation int, mediaEpoch uint64) bool {
	return s.sendWebRTCFeedbackWithForce("pli", true, &switchFeedbackAuthority{generation, mediaEpoch})
}

// FlushPendingBrowserKeyframeRequestForSwitch atomically claims only a pending
// request from the switch token's call epoch, then sends token-bound recovery.
func (s *Session) FlushPendingBrowserKeyframeRequestForSwitch(generation int, mediaEpoch uint64, reason string) bool {
	s.mu.Lock()
	if !s.feedbackAuthorityLocked(&switchFeedbackAuthority{generation, mediaEpoch}) {
		s.mu.Unlock()
		return false
	}
	if !s.PendingBrowserKeyframeRequest || s.PendingBrowserKeyframeRequestEpoch != mediaEpoch {
		s.mu.Unlock()
		return true
	}
	s.clearPendingBrowserKeyframeRequestLocked()
	s.mu.Unlock()

	s.sendSIPFeedback("pli", true, "ws-request_keyframe", &switchFeedbackAuthority{generation, mediaEpoch})
	fmt.Printf("[%s] request_keyframe_flushed reason=%s tokenGeneration=%d mediaEpoch=%d\n", s.ID, reason, generation, mediaEpoch)
	return true
}
