package session

import (
	"bytes"
	"fmt"
	"net"
	"time"
)

// CloseMediaTransports closes all session RTP/RTCP sockets and clears transport pointers/ports.
// Socket closes are performed outside the session lock to keep lock hold time short.
func (s *Session) CloseMediaTransports() {
	s.DisableInboundGain()
	s.CloseAuxVideo("media-transports-closed")
	s.CloseSFUScreenUplink("media-transports-closed")
	s.CloseAllSFUParticipants("media-transports-closed")

	s.mu.Lock()
	audioRTP := s.RTPConn
	videoRTP := s.VideoRTPConn
	audioRTCP := s.AudioRTCPConn
	videoRTCP := s.VideoRTCPConn

	s.RTPConn = nil
	s.VideoRTPConn = nil
	s.AudioRTCPConn = nil
	s.VideoRTCPConn = nil
	s.mediaForwardReady = false

	s.RTPPort = 0
	s.VideoRTPPort = 0
	s.AudioRTCPPort = 0
	s.VideoRTCPPort = 0
	s.UpdatedAt = time.Now()
	s.mu.Unlock()

	if audioRTP != nil {
		if err := audioRTP.Close(); err != nil {
			fmt.Printf("[%s] ⚠️ Close audio RTP conn error: %v\n", s.ID, err)
		}
	}
	if videoRTP != nil {
		if err := videoRTP.Close(); err != nil {
			fmt.Printf("[%s] ⚠️ Close video RTP conn error: %v\n", s.ID, err)
		}
	}
	if audioRTCP != nil {
		if err := audioRTCP.Close(); err != nil {
			fmt.Printf("[%s] ⚠️ Close audio RTCP conn error: %v\n", s.ID, err)
		}
	}
	if videoRTCP != nil {
		if err := videoRTCP.Close(); err != nil {
			fmt.Printf("[%s] ⚠️ Close video RTCP conn error: %v\n", s.ID, err)
		}
	}
}

// SetRTPConnection sets the audio RTP connection for a session
func (s *Session) SetRTPConnection(conn *net.UDPConn, port int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.RTPConn = conn
	s.RTPPort = port
	s.UpdatedAt = time.Now()
}

// SetVideoRTPConnection sets the video RTP connection for a session
func (s *Session) SetVideoRTPConnection(conn *net.UDPConn, port int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.VideoRTPConn = conn
	s.VideoRTPPort = port
	s.UpdatedAt = time.Now()
}

// SetAudioRTCPConnection sets the audio RTCP connection for a session
func (s *Session) SetAudioRTCPConnection(conn *net.UDPConn, port int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.AudioRTCPConn = conn
	s.AudioRTCPPort = port
	s.UpdatedAt = time.Now()
}

// SetVideoRTCPConnection sets the video RTCP connection for a session
func (s *Session) SetVideoRTCPConnection(conn *net.UDPConn, port int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.VideoRTCPConn = conn
	s.VideoRTCPPort = port
	s.UpdatedAt = time.Now()
}

// SetAsteriskEndpoints sets the Asterisk RTP endpoints for forwarding WebRTC → Asterisk
func (s *Session) SetAsteriskEndpoints(audioAddr, videoAddr *net.UDPAddr) {
	s.mu.Lock()
	videoDestBecameReady := s.AsteriskVideoAddr == nil && videoAddr != nil
	s.AsteriskAudioAddr = audioAddr
	s.AsteriskVideoAddr = videoAddr
	s.wakeFirstVideoLocked()
	if videoDestBecameReady && s.sipVideoDestReadyAt.IsZero() {
		s.sipVideoDestReadyAt = time.Now()
	}
	s.UpdatedAt = time.Now()
	fmt.Printf("[%s] Asterisk endpoints set - Audio: %s, Video: %s\n", s.ID, audioAddr, videoAddr)
	s.mu.Unlock()
	if videoDestBecameReady {
		s.KickUplinkKeyframeForSIPDecoder("sip-video-dest-ready")
	}
}

// UpdateAsteriskEndpointsFromOffer moves the SIP media destinations when a
// mid-call offer names a different address or port. An unspecified address
// (hold) or audio port 0 is ignored; video port 0 keeps the current video
// destination. It reports whether anything changed.
func (s *Session) UpdateAsteriskEndpointsFromOffer(ip net.IP, audioPort, videoPort int) bool {
	if ip == nil || ip.IsUnspecified() || audioPort <= 0 {
		return false
	}
	s.mu.RLock()
	audio := cloneUDPAddr(s.AsteriskAudioAddr)
	video := cloneUDPAddr(s.AsteriskVideoAddr)
	s.mu.RUnlock()

	newAudio := &net.UDPAddr{IP: ip, Port: audioPort}
	newVideo := video
	if videoPort > 0 {
		newVideo = &net.UDPAddr{IP: ip, Port: videoPort}
	}
	if sameUDPAddr(audio, newAudio) && sameUDPAddr(video, newVideo) {
		return false
	}
	s.SetAsteriskEndpoints(newAudio, newVideo)
	if !sameUDPAddr(video, newVideo) {
		// The learned video RTCP address belongs to the old endpoint, and
		// RTCP/RTP learning only follows a new IP inside the trust window.
		// Forget it and reopen the window so SIP-leg PLI/FIR reach the new one.
		s.mu.Lock()
		s.AsteriskVideoRTCPAddr = nil
		s.VideoRTCPLearnedAt = time.Time{}
		s.VideoRTCPSource = "unknown"
		s.SymmetricRTPTrustUntil = time.Now().Add(symmetricRTPTrustWindow)
		s.mu.Unlock()
	}
	return true
}

func sameUDPAddr(a, b *net.UDPAddr) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Port == b.Port && a.IP.Equal(b.IP)
}

func cloneUDPAddr(addr *net.UDPAddr) *net.UDPAddr {
	if addr == nil {
		return nil
	}
	ip := make(net.IP, len(addr.IP))
	copy(ip, addr.IP)
	return &net.UDPAddr{IP: ip, Port: addr.Port, Zone: addr.Zone}
}

func (s *Session) inSymmetricRTPTrustWindow(now time.Time) bool {
	return !s.SymmetricRTPTrustUntil.IsZero() && now.Before(s.SymmetricRTPTrustUntil)
}

// UpdateAsteriskVideoEndpointFromRTP updates the video endpoint based on actual RTP source (symmetric RTP)
// This handles cases where the actual RTP source port differs from SDP (NAT, symmetric RTP, etc.)
func (s *Session) UpdateAsteriskVideoEndpointFromRTP(remoteAddr *net.UDPAddr) {
	kickUplink := false
	s.mu.Lock()
	now := time.Now()

	// Only update if session is still active
	if s.State == StateEnded {
		s.mu.Unlock()
		return
	}
	if remoteAddr == nil || remoteAddr.IP == nil {
		s.mu.Unlock()
		return
	}

	trustWindow := s.inSymmetricRTPTrustWindow(now)
	updatedVideoEndpoint := false

	// If no endpoint set yet, set it directly
	if s.AsteriskVideoAddr == nil {
		s.AsteriskVideoAddr = cloneUDPAddr(remoteAddr)
		s.wakeFirstVideoLocked()
		s.UpdatedAt = now
		updatedVideoEndpoint = true
		kickUplink = true
		if s.sipVideoDestReadyAt.IsZero() {
			s.sipVideoDestReadyAt = now
		}
		fmt.Printf("[%s] 🔄 Symmetric RTP: Set video endpoint from RTP source: %s\n", s.ID, remoteAddr)
	} else {
		// Check if IP matches (or original IP is 0.0.0.0/nil)
		ipMatches := s.AsteriskVideoAddr.IP.Equal(remoteAddr.IP) || s.AsteriskVideoAddr.IP.IsUnspecified()

		// Update port if IP matches and port differs
		if ipMatches && s.AsteriskVideoAddr.Port != remoteAddr.Port {
			oldAddr := s.AsteriskVideoAddr.String()
			s.AsteriskVideoAddr = cloneUDPAddr(remoteAddr)
			s.UpdatedAt = now
			updatedVideoEndpoint = true
			fmt.Printf("[%s] 🔄 Symmetric RTP: Updated video endpoint port %s → %s (IP: %s)\n",
				s.ID, oldAddr, remoteAddr, remoteAddr.IP)
		} else if !ipMatches && s.AsteriskVideoAddr.IP.IsUnspecified() {
			oldAddr := s.AsteriskVideoAddr.String()
			s.AsteriskVideoAddr = cloneUDPAddr(remoteAddr)
			s.UpdatedAt = now
			updatedVideoEndpoint = true
			fmt.Printf("[%s] 🔄 Symmetric RTP: Updated video endpoint IP %s → %s\n",
				s.ID, oldAddr, remoteAddr)
		} else if !ipMatches && trustWindow {
			fmt.Printf("[%s] 🔍 Symmetric RTP: observed video source %s but keeping negotiated endpoint %s\n",
				s.ID, remoteAddr, s.AsteriskVideoAddr)
		}
	}

	seedRTCP := false
	if s.AsteriskVideoRTCPAddr == nil || s.AsteriskVideoRTCPAddr.IP.IsUnspecified() {
		seedRTCP = true
	} else if trustWindow && (!s.AsteriskVideoRTCPAddr.IP.Equal(remoteAddr.IP) || s.AsteriskVideoRTCPAddr.Port != remoteAddr.Port) {
		seedRTCP = true
	}

	if seedRTCP {
		s.AsteriskVideoRTCPAddr = cloneUDPAddr(remoteAddr)
		s.VideoRTCPLearnedAt = now
		s.VideoRTCPSource = "rtp-learn"
		fmt.Printf("[%s] 📍 Seeded SIP Video RTCP addr from RTP source: %s\n", s.ID, s.AsteriskVideoRTCPAddr)
	}

	if updatedVideoEndpoint || seedRTCP {
		fallbackUntil := now.Add(maxFallbackDuration)
		if fallbackUntil.After(s.VideoRTCPFallbackUntil) {
			s.VideoRTCPFallbackUntil = fallbackUntil
			fmt.Printf("[%s] 🔄 RTCP fallback window refreshed (rtp-source-update) until %s\n", s.ID, s.VideoRTCPFallbackUntil.Format(time.RFC3339Nano))
		}
	}
	s.mu.Unlock()
	if kickUplink {
		s.KickUplinkKeyframeForSIPDecoder("sip-video-rtp-learn")
	}
}

// UpdateSIPVideoRTPSource records the observed SIP video RTP source for
// switch generation and sustained disorder diagnostics.
func (s *Session) UpdateSIPVideoRTPSource(remoteAddr *net.UDPAddr) bool {
	if remoteAddr == nil {
		return false
	}
	source := remoteAddr.String()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.SIPVideoRTPSource == source {
		return false
	}
	previous := s.SIPVideoRTPSource
	s.SIPVideoRTPSource = source
	fmt.Printf("[%s] 📈 sip_video_rtp_source_changed source=%s previous=%s switchGeneration=%d\n",
		s.ID, source, previous, s.SwitchGeneration)
	return true
}

// UpdateAsteriskVideoRTCPFromRTCP learns the RTCP address based on real RTCP traffic.
func (s *Session) UpdateAsteriskVideoRTCPFromRTCP(remoteAddr *net.UDPAddr, source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()

	if s.State == StateEnded {
		return
	}
	if remoteAddr == nil || remoteAddr.IP == nil {
		return
	}
	trustWindow := s.inSymmetricRTPTrustWindow(now)

	if s.AsteriskVideoRTCPAddr == nil {
		s.AsteriskVideoRTCPAddr = cloneUDPAddr(remoteAddr)
		s.VideoRTCPLearnedAt = now
		s.VideoRTCPSource = source
		s.UpdatedAt = now
		fmt.Printf("[%s] 📍 Learned SIP Video RTCP addr: %s (source=%s)\n", s.ID, remoteAddr, source)
		return
	}

	ipMatches := s.AsteriskVideoRTCPAddr.IP.Equal(remoteAddr.IP) || s.AsteriskVideoRTCPAddr.IP.IsUnspecified()
	if ipMatches && s.AsteriskVideoRTCPAddr.Port != remoteAddr.Port {
		oldAddr := s.AsteriskVideoRTCPAddr.String()
		s.AsteriskVideoRTCPAddr = cloneUDPAddr(remoteAddr)
		s.VideoRTCPLearnedAt = now
		s.VideoRTCPSource = source
		s.UpdatedAt = now
		fmt.Printf("[%s] 📍 Updated SIP Video RTCP addr %s → %s (source=%s)\n", s.ID, oldAddr, remoteAddr, source)
	} else if !ipMatches && (s.AsteriskVideoRTCPAddr.IP.IsUnspecified() || trustWindow) {
		oldAddr := s.AsteriskVideoRTCPAddr.String()
		s.AsteriskVideoRTCPAddr = cloneUDPAddr(remoteAddr)
		s.VideoRTCPLearnedAt = now
		s.VideoRTCPSource = source
		s.UpdatedAt = now
		fmt.Printf("[%s] 📍 Updated SIP Video RTCP IP %s → %s (source=%s, trustWindow=%v)\n", s.ID, oldAddr, remoteAddr, source, trustWindow)
	}
}

// StartVideoRTCPFallbackWindow enables dual-port RTCP sending for a short window.
func (s *Session) StartVideoRTCPFallbackWindow(duration time.Duration, reason string) {
	if duration <= 0 || duration > maxFallbackDuration {
		duration = maxFallbackDuration
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	until := time.Now().Add(duration)
	if until.After(s.VideoRTCPFallbackUntil) {
		s.VideoRTCPFallbackUntil = until
	}
	fmt.Printf("[%s] 🔄 RTCP fallback window enabled (%s) until %s\n", s.ID, reason, s.VideoRTCPFallbackUntil.Format(time.RFC3339Nano))
}

// ShouldUseVideoRTCPFallback returns true if dual-port sending should be used.
func (s *Session) ShouldUseVideoRTCPFallback() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return time.Now().Before(s.VideoRTCPFallbackUntil)
}

// GetLearnedVideoRTCPAddr returns the learned RTCP address (if any).
func (s *Session) GetLearnedVideoRTCPAddr() (*net.UDPAddr, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.AsteriskVideoRTCPAddr, s.VideoRTCPSource
}

// MediaEndpointStatus captures current SIP/media endpoint readiness for resume diagnostics.
type MediaEndpointStatus struct {
	AudioRTPReady    bool
	VideoRTPReady    bool
	AudioRTCPReady   bool
	VideoRTCPReady   bool
	HasAsteriskAudio bool
	HasAsteriskVideo bool
	AudioRTPPort     int
	VideoRTPPort     int
	AudioRTCPPort    int
	VideoRTCPPort    int
}

// GetMediaEndpointStatus returns a thread-safe snapshot of endpoint readiness.
func (s *Session) GetMediaEndpointStatus() MediaEndpointStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return MediaEndpointStatus{
		AudioRTPReady:    s.RTPConn != nil,
		VideoRTPReady:    s.VideoRTPConn != nil,
		AudioRTCPReady:   s.AudioRTCPConn != nil,
		VideoRTCPReady:   s.VideoRTCPConn != nil,
		HasAsteriskAudio: s.AsteriskAudioAddr != nil,
		HasAsteriskVideo: s.AsteriskVideoAddr != nil,
		AudioRTPPort:     s.RTPPort,
		VideoRTPPort:     s.VideoRTPPort,
		AudioRTCPPort:    s.AudioRTCPPort,
		VideoRTCPPort:    s.VideoRTCPPort,
	}
}

// UpdateAsteriskAudioEndpointFromRTP updates the audio endpoint based on actual RTP source (symmetric RTP)
func (s *Session) UpdateAsteriskAudioEndpointFromRTP(remoteAddr *net.UDPAddr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()

	// Only update if session is still active
	if s.State == StateEnded {
		return
	}
	if remoteAddr == nil || remoteAddr.IP == nil {
		return
	}

	// If no endpoint set yet, set it directly
	if s.AsteriskAudioAddr == nil {
		s.AsteriskAudioAddr = cloneUDPAddr(remoteAddr)
		s.UpdatedAt = now
		fmt.Printf("[%s] 🔄 Symmetric RTP: Set audio endpoint from RTP source: %s\n", s.ID, remoteAddr)
		return
	}

	// Check if IP matches (or original IP is 0.0.0.0/nil)
	ipMatches := s.AsteriskAudioAddr.IP.Equal(remoteAddr.IP) || s.AsteriskAudioAddr.IP.IsUnspecified()

	// Update port if IP matches and port differs
	if ipMatches && s.AsteriskAudioAddr.Port != remoteAddr.Port {
		oldAddr := s.AsteriskAudioAddr.String()
		s.AsteriskAudioAddr = cloneUDPAddr(remoteAddr)
		s.UpdatedAt = now
		fmt.Printf("[%s] 🔄 Symmetric RTP: Updated audio endpoint port %s → %s (IP: %s)\n",
			s.ID, oldAddr, remoteAddr, remoteAddr.IP)
	} else if !ipMatches && s.AsteriskAudioAddr.IP.IsUnspecified() {
		// If original IP was unspecified, update to actual IP
		oldAddr := s.AsteriskAudioAddr.String()
		s.AsteriskAudioAddr = cloneUDPAddr(remoteAddr)
		s.UpdatedAt = now
		fmt.Printf("[%s] 🔄 Symmetric RTP: Updated audio endpoint IP %s → %s\n",
			s.ID, oldAddr, remoteAddr)
	} else if !ipMatches {
		fmt.Printf("[%s] 🔍 Symmetric RTP: observed audio source %s but keeping negotiated endpoint %s\n",
			s.ID, remoteAddr, s.AsteriskAudioAddr)
	}
}

// SetRemoteAudioSSRC sets the remote audio SSRC
func (s *Session) SetRemoteAudioSSRC(ssrc uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.RemoteAudioSSRC = ssrc
}

// SetRemoteVideoSSRC sets the remote video SSRC.
// The first transition from 0 records when the SIP decoder's SSRC was learned.
func (s *Session) SetRemoteVideoSSRC(ssrc uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.RemoteVideoSSRC == 0 && ssrc != 0 && s.remoteVideoSSRCLearnedAt.IsZero() {
		s.remoteVideoSSRCLearnedAt = time.Now()
	}
	s.RemoteVideoSSRC = ssrc
}

// ResetMediaState resets both audio and video RTP state for a new call
// This ensures PLI requests are sent again and SSRC/Seq are reset
// IMPORTANT: Call this when starting a new call on an existing session
func (s *Session) ResetMediaState() {
	s.queueVideo.Store(nil)
	s.path.asteriskSDP.Store(nil)
	s.path.route.Store(0)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.MediaEpoch != ^uint64(0) {
		s.MediaEpoch++
	}

	// Reset audio RTP state
	s.AudioSeq = 0
	s.AudioSSRC = 0
	s.RemoteAudioSSRC = 0
	s.remoteAudioReadyNotified = false

	// Reset video RTP state
	s.VideoSeq = 0
	s.VideoSSRC = 0
	s.uplinkTSRebaser = uplinkVideoTSRebaser{}
	s.RemoteVideoSSRC = 0
	s.remoteVideoReadyNotified = false
	s.uplinkKeyframeKickOnRemoteJoinDone = false
	s.uplinkKeyframeKickOnFirstSIPRTCP = false
	s.remoteVideoSSRCLearnedAt = time.Time{}
	s.sipFarEndVideoSeenUnixNano.Store(0)
	s.wakeFirstVideoLocked()
	s.sipVideoDestReadyAt = time.Time{}
	s.bridgedPeerAnsweredAt = time.Time{}
	s.videoInfo = videoInfoState{}
	s.PendingBrowserKeyframeRequest = false
	s.PendingBrowserKeyframeRequestAt = time.Time{}
	s.PendingBrowserKeyframeRequestEpoch = 0
	s.LastUplinkKeyframe = time.Time{}
	s.uplinkIDRAccepted = false
	s.uplinkIDRInFlight = false
	s.uplinkIDRCompleteAt = time.Time{}
	s.uplinkVideoPackets = 0
	s.uplinkVideoWindowStart = time.Time{}
	s.uplinkVideoLastIDR = time.Time{}
	s.uplinkVideoLastIDRTimestamp = 0
	s.uplinkVideoIDRTimestampSeen = false
	s.lastUplinkPacketsPerSec = 0
	s.LastWebRTCPLISent = time.Time{}
	s.LastWebRTCFIRSent = time.Time{}
	s.switchUplinkKeyframeKickAt = time.Time{}
	s.postSwitchSIPKeyframePending = false
	s.openedVideoSSRC = 0
	s.openedVideoSource = ""
	s.bridgedKeyframeAt = time.Time{}
	s.switchVideoInfoFIRAt = time.Time{}
	s.returnRecoveryUplinkKickAt = time.Time{}
	s.returnRecoveryUplinkKicks = 0
	s.lastClientKeyframeRequestAt = time.Time{}
	s.clientKeyframeEpisodeAt = time.Time{}
	s.returnPathKickArmed = false
	s.uplinkVideoPacketSeen = false
	s.lastUplinkPacketMarker = false
	s.lastUplinkPacketAt = time.Time{}
	s.pendingSIPRTCPKind = ""
	s.pendingSIPRTCPTrigger = ""
	s.pendingSIPRTCPForce = false
	s.pendingSIPRTCPHasAuthority = false
	s.pendingSIPRTCPGeneration = 0
	s.pendingSIPRTCPMediaEpoch = 0
	s.SwitchFeedbackBurstSatisfied = false

	// Reset learned RTCP routing info
	s.AsteriskVideoRTCPAddr = nil
	s.VideoRTCPLearnedAt = time.Time{}
	s.VideoRTCPSource = "unknown"
	s.VideoRTCPFallbackUntil = time.Time{}
	s.SwitchVideoRecoveryStartedAt = time.Time{}
	s.SwitchVideoRecoveryUntil = time.Time{}
	s.SwitchVideoRecoveryFirstKeyframeAt = time.Time{}
	s.SwitchVideoRecoveryOneShotPLI = false
	s.SwitchVideoRecoverySummary = VideoRecoverySummary{}
	s.SwitchVideoRecoveryRTPBaseline = VideoRecoverySummary{}
	s.SwitchVideoRecoveryRTPBaselineAt = time.Time{}
	s.SwitchVideoRecoveryLastUnstableLog = time.Time{}
	s.SwitchVideoRecoveryUnstableCount = 0
	s.sipOfferIncludeVideo = nil
	s.SwitchTargetQueue = ""
	s.SwitchTargetAgent = ""
	s.SwitchTargetReceivedAt = time.Time{}
	s.SwitchGeneration = 0
	s.SwitchMediaSSRC = 0
	s.SwitchMediaSource = ""
	s.SwitchDuplicateCount = 0
	s.SIPVideoRTPSource = ""
	s.clearSIPVideoParameterSetsLocked()
	s.clearSIPVideoIDRCacheLocked()
	s.resetSwitchVideoGateLocked()
	s.VideoRTPDisorderLastSummary = VideoRecoverySummary{}
	s.VideoRTPDisorderLastSummaryAt = time.Time{}
	s.VideoRTPDisorderConsecutiveBad = 0
	s.VideoRTPDisorderLastLogAt = time.Time{}
	s.VideoRTPDisorderContainmentUntil = time.Time{}
	s.VideoRTPDisorderContainmentStartedAt = time.Time{}
	s.VideoRTPDisorderContainmentReason = ""
	s.VideoRTPDisorderContainmentSummary = VideoRecoverySummary{}
	s.sipVideoRTPUnixNano.Store(0)
	s.sipVideoRequireHealthyIDR.Store(false)
	s.sipVideoHealthyIDR.Store(false)
	s.SwitchVideoBlackoutStarted = time.Time{}
	s.SwitchVideoBlackoutUntil = time.Time{}
	s.SwitchVideoBlackoutMaxWait = time.Time{}
	s.SwitchVideoFirstKeyframeAt = time.Time{}
	s.SymmetricRTPTrustUntil = time.Now().Add(symmetricRTPTrustWindow)

	// Reset negotiated SIP media endpoints so a new call cannot reuse stale addresses.
	s.AsteriskAudioAddr = nil
	s.AsteriskVideoAddr = nil

	// NOTE: Do NOT clear CachedSPS/CachedPPS here.
	// We keep Offer/SDP-derived SPS/PPS as a fallback so SIP SDP can include sprop-parameter-sets
	// even before RTP starts flowing. Early RTP parsing will still overwrite within the first packets.
	s.uplinkSPSPPSTimestamp = 0
	s.uplinkSPSPPSTimestampSet = false
	s.uplinkParameterObservation = uplinkParameterObservation{}
	s.uplinkInBandTimestamp = 0
	s.uplinkInBandTimestampSet = false
	s.uplinkInBandSPS = false
	s.uplinkInBandPPS = false
	s.uplinkSPSWidth = 0
	s.uplinkSPSHeight = 0
	s.uplinkSPSDimensionBlocked = false
	s.uplinkSPSDimensionLogged = false
	s.uplinkPictureSizeIDRPending = false
	s.uplinkPictureSizeChangedAt = time.Time{}
	s.uplinkPictureSizeHeld = 0
	s.uplinkPictureSizePLIAt = time.Time{}
	s.uplinkPictureSizePLIs = 0
	s.allowNextUplinkPictureSize = false
	s.switchKeyframeRequestedAt = time.Time{}
	s.switchKeyframeIDRPending = false
	s.switchKeyframeBurstGen++
	s.switchEpochAt = time.Time{}
	s.sipInfoFIRAt = time.Time{}
	s.sipAnswerSDP = nil
	s.RemoteAudioDirection = ""
	s.RemoteVideoDirection = ""
	s.MidCallHasActiveVideo = false
	s.midCallMediaSeeded = false
	s.sipMediaLayout = nil
	s.sdpSessionID = 0
	s.sdpSessionVersion = 0
	s.lastWireSIPAnswer = nil
	s.sipMediaNegotiated = false
	s.sipNegotiatedMedia = SIPNegotiatedMedia{}
	s.lastBrowserPLIReason = ""
	s.mode0NeedsIDR = false
	s.mode0PLIAt = time.Time{}
	s.uplinkStallSince = time.Time{}
	s.uplinkStallReason = ""
	s.uplinkStallLogAt = time.Time{}
	s.lastBrowserIDRRequest = time.Time{}
	s.sipInfoFIRRetryGen++
	s.sipInfoFIRRetryActive = false
	s.firIDRSliceLog = false
	s.firIDRSliceTS = 0
	s.firIDRSliceTSSet = false
	s.uplinkPictureMu.Lock()
	s.uplinkPicture = uplinkPictureHold{}
	s.uplinkPictureMu.Unlock()

	s.mediaForwardReady = false
	s.UpdatedAt = time.Now()
	fmt.Printf("[%s] 🔄 Media state reset (Audio + Video) for new call\n", s.ID)
}

// MarkMediaForwardReady allows WebRTC→SIP RTP forwarding after RTP sockets exist.
func (s *Session) MarkMediaForwardReady() {
	s.mu.Lock()
	s.mediaForwardReady = true
	s.mu.Unlock()
	fmt.Printf("[%s] media_forward_ready\n", s.ID)
}

// IsMediaForwardReady reports whether uplink RTP may bind SSRC and send.
func (s *Session) IsMediaForwardReady() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mediaForwardReady
}

// GetAudioRTPInfo returns the audio RTP connection details for DTMF transmission
// Returns: conn, destAddr, ssrc
func (s *Session) GetAudioRTPInfo() (*net.UDPConn, *net.UDPAddr, uint32) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.RTPConn, s.AsteriskAudioAddr, s.AudioSSRC
}

// SetAudioSSRC sets the audio SSRC (used when initializing DTMF)
func (s *Session) SetAudioSSRC(ssrc uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.AudioSSRC = ssrc
}

// GetAndIncrementAudioSeq returns the current audio sequence number and increments it
func (s *Session) GetAndIncrementAudioSeq(count uint16) (baseSeq uint16) {
	s.mu.Lock()
	defer s.mu.Unlock()
	baseSeq = s.AudioSeq
	s.AudioSeq += count
	return baseSeq
}

// GetAudioTimestamp returns an approximate audio timestamp based on current time
func (s *Session) GetAudioTimestamp() uint32 {
	// Use current time to generate timestamp (8000 Hz clock rate)
	// This creates a reasonable approximation for DTMF events
	return uint32(time.Now().UnixNano() / 125000) // 125000 ns = 1 sample at 8kHz
}

// RecordKeyframe records a keyframe reception and returns (isPLIResponse, responseTime, pliSent, pliResponse)
func (s *Session) RecordKeyframe() (bool, time.Duration, int, int) {
	now := time.Now()
	var responseTime time.Duration
	var pliSent int
	var pliResponse int

	s.mu.Lock()
	previousKeyframe := s.LastKeyframe
	s.LastKeyframe = now
	elapsed := now.Sub(s.LastSipPLISent)
	// An unsolicited/late IDR has no measured PLI response latency. Returning
	// time since the last (possibly zero) request made this grow for the call's
	// lifetime and falsely suggested a slow repair on the opposite media leg.
	// Browser-directed FIR also updates LastPLISent. Only a SIP-directed
	// request can be answered by this inbound SIP keyframe, once per request.
	isPLIResponse := !s.LastSipPLISent.IsZero() && previousKeyframe.Before(s.LastSipPLISent) && elapsed >= 0 && elapsed < 2*time.Second && s.PLISent > 0

	if isPLIResponse {
		s.PLIResponse++
		responseTime = elapsed
	}
	pliSent = s.PLISent
	pliResponse = s.PLIResponse
	s.mu.Unlock()

	return isPLIResponse, responseTime, pliSent, pliResponse
}

// NoteSIPVideoRTP records that a SIP video RTP packet arrived. The watchdog
// uses this to distinguish a long GOP from an actual media stall.
func (s *Session) NoteSIPVideoRTP(now time.Time) {
	if now.IsZero() {
		return
	}
	s.sipVideoRTPUnixNano.Store(now.UnixNano())
	s.NoteSIPFarEndVideoSeen(now)
}

// NoteSIPFarEndVideoSeen records the first SIP video RTP packet or RTCP
// SR/RR from the far end. Later calls keep the original timestamp.
func (s *Session) NoteSIPFarEndVideoSeen(now time.Time) {
	if s == nil || now.IsZero() {
		return
	}
	s.sipFarEndVideoSeenUnixNano.CompareAndSwap(0, now.UnixNano())
}

func (s *Session) sipFarEndVideoSeenAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	n := s.sipFarEndVideoSeenUnixNano.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// LastSIPVideoRTPAt returns the last SIP video RTP arrival time.
func (s *Session) LastSIPVideoRTPAt() time.Time {
	n := s.sipVideoRTPUnixNano.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// MarkSIPVideoIDRSize records whether the last delivered SIP→WebRTC IDR was a
// full GOP. After @switch the watchdog must keep requesting keyframes until one
// of these lands; RTP flowing alone is not enough (Al8uLPjnbirH still-IDR).
func (s *Session) MarkSIPVideoIDRSize(packets int) {
	minPackets := MinSwitchVideoGateIDRPackets
	if s.SwitchVideoGateMinIDRPackets > 0 {
		minPackets = s.SwitchVideoGateMinIDRPackets
	}
	if packets >= minPackets {
		s.sipVideoHealthyIDR.Store(true)
	}
}

// HasHealthySIPVideoIDR reports whether rtp-flowing watchdog skips are allowed.
// Before the first @switch this is true so a long queue GOP is not treated as a
// stall. After @switch it stays false until a full camera GOP is delivered.
func (s *Session) HasHealthySIPVideoIDR() bool {
	if !s.sipVideoRequireHealthyIDR.Load() {
		return true
	}
	return s.sipVideoHealthyIDR.Load()
}

// GetKeyframeTimes returns last keyframe and last PLI/FIR send time (thread-safe)
func (s *Session) GetKeyframeTimes() (time.Time, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.LastKeyframe, s.LastPLISent
}

// GetSIPRecoveryTimes returns last SIP keyframe request times (thread-safe).
func (s *Session) GetSIPRecoveryTimes() (time.Time, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.LastSipPLISent, s.LastSipFIRSent
}

// GetRemoteVideoSSRC returns the learned remote video SSRC (thread-safe)
func (s *Session) GetRemoteVideoSSRC() uint32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.RemoteVideoSSRC
}

// CacheSIPSPS caches a SPS NAL unit received from the SIP-side RTP stream.
// Used for SIP→WebRTC keyframe recovery injection (thread-safe).
func (s *Session) CacheSIPSPS(sps []byte) {
	if len(sps) <= 1 {
		return
	}
	s.mu.Lock()
	s.SIPCachedSPS = make([]byte, len(sps))
	copy(s.SIPCachedSPS, sps)
	s.sipSPSPPSFromRTP = true
	seeder, seedSPS, seedPPS := s.maybeSeedH264AUNormalizerFromSIPCacheLocked()
	s.mu.Unlock()
	if seeder != nil {
		seeder(seedSPS, seedPPS)
	}
}

// CacheSIPPPS caches a PPS NAL unit received from the SIP-side RTP stream.
// Used for SIP→WebRTC keyframe recovery injection (thread-safe).
func (s *Session) CacheSIPPPS(pps []byte) {
	if len(pps) <= 1 {
		return
	}
	s.mu.Lock()
	s.SIPCachedPPS = make([]byte, len(pps))
	copy(s.SIPCachedPPS, pps)
	s.sipSPSPPSFromRTP = true
	seeder, seedSPS, seedPPS := s.maybeSeedH264AUNormalizerFromSIPCacheLocked()
	s.mu.Unlock()
	if seeder != nil {
		seeder(seedSPS, seedPPS)
	}
}

// SeedSIPCachedSPSPPSFromSDP seeds SIP-side cached SPS/PPS from remote SIP SDP
// (INVITE, 183, or 200 OK) when live SIP RTP has not yet populated parameter
// sets. A later SDP (e.g. 200 OK after 183 early media) may overwrite an
// earlier SDP-seeded pair, but live RTP-learned SPS/PPS are never overwritten.
// Also seeds any bound H264AccessUnitNormalizer so the first IDR can decode
// immediately even if the SIP peer omits in-band SPS/PPS.
func (s *Session) SeedSIPCachedSPSPPSFromSDP(sps, pps []byte, source string) bool {
	if s == nil || len(sps) <= 1 || len(pps) <= 1 {
		return false
	}
	s.mu.Lock()
	if s.sipSPSPPSFromRTP {
		s.mu.Unlock()
		return false
	}
	if bytes.Equal(s.SIPCachedSPS, sps) && bytes.Equal(s.SIPCachedPPS, pps) {
		s.mu.Unlock()
		return false
	}
	s.SIPCachedSPS = append([]byte(nil), sps...)
	s.SIPCachedPPS = append([]byte(nil), pps...)
	seeder := s.h264AUParameterSetSeeder
	var seedSPS, seedPPS []byte
	if seeder != nil {
		seedSPS = append([]byte(nil), s.SIPCachedSPS...)
		seedPPS = append([]byte(nil), s.SIPCachedPPS...)
	}
	id := s.ID
	s.mu.Unlock()
	if seeder != nil {
		seeder(seedSPS, seedPPS)
	}
	fmt.Printf("[%s] 💾 Seeded SIP SPS/PPS from SDP (%s) (SPS=%d bytes, PPS=%d bytes)\n", id, source, len(sps), len(pps))
	return true
}

// ClearSIPVideoParameterSets clears parameter sets learned from SIP-side RTP
// without affecting the WebRTC-to-SIP SDP/RTP fallback cache.
func (s *Session) ClearSIPVideoParameterSets() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearSIPVideoParameterSetsLocked()
}

func (s *Session) clearSIPVideoParameterSetsLocked() {
	s.SIPCachedSPS = nil
	s.SIPCachedPPS = nil
	s.sipSPSPPSFromRTP = false
}

// GetSIPCachedSPSPPS returns copies of SIP-side cached SPS/PPS (thread-safe).
// Returns (sps, pps, ok) where ok indicates if both are available.
func (s *Session) GetSIPCachedSPSPPS() ([]byte, []byte, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.SIPCachedSPS) == 0 || len(s.SIPCachedPPS) == 0 {
		return nil, nil, false
	}
	sps := make([]byte, len(s.SIPCachedSPS))
	pps := make([]byte, len(s.SIPCachedPPS))
	copy(sps, s.SIPCachedSPS)
	copy(pps, s.SIPCachedPPS)
	return sps, pps, true
}
