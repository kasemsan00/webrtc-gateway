package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/pion/webrtc/v4"

	"webrtc-sip-gateway/internal/logstore"
	"webrtc-sip-gateway/internal/session"
	"webrtc-sip-gateway/internal/sip"
)

type trunkOutboundValidation struct {
	trunk    *sip.Trunk
	notFound bool
	reason   string
}

type outboundTrunkValidatorClaimer interface {
	ValidateAndClaimTrunkForOutboundCall(ctx context.Context, trunkID int64, instanceID string, claimUsername *string) (trunk *sip.Trunk, notFound bool, notReadyReason string, err error)
}

// handleWSoffer handles WebSocket offer messages
func (s *Server) handleWSoffer(client *WSClient, msg WSMessage) {
	// Create or get session
	var sess *session.Session
	var err error

	if msg.SessionID != "" {
		var ok bool
		sess, ok = s.sessionMgr.GetSession(msg.SessionID)
		if !ok {
			s.sendWSError(client, msg.SessionID, "Session not found")
			return
		}
		if sess.GetState() == session.StateIncoming && !sess.TryClaimIncoming(wsClientClaimID(client)) {
			log.Printf("⚠️ [Offer] Incoming session %s already claimed; ignoring later offer", sess.ID)
			s.sendIncomingAnsweredElsewhere(client, sess.ID)
			return
		}
		if err := sess.EnsurePeerConnection(); err != nil {
			s.sendWSError(client, sess.ID, fmt.Sprintf("Failed to initialize peer connection: %v", err))
			return
		}
	} else {
		sess, err = s.sessionMgr.CreateSession(s.turnConfig)
		if err != nil {
			s.sendWSError(client, "", fmt.Sprintf("Failed to create session: %v", err))
			return
		}
	}

	sess.VideoStage("offer")
	started := time.Now()
	ctx := context.Background()
	s.storePayloadAndLogEvent(ctx, &logstore.PayloadRecord{
		SessionID:   sess.ID,
		Timestamp:   time.Now(),
		Kind:        "webrtc_sdp_offer",
		ContentType: "application/sdp",
		BodyText:    msg.SDP,
	}, &logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "ws_offer_received",
	})

	queued := time.Now()
	// Associate client with session
	s.bindClientSession(client, sess.ID)
	bound := time.Now()
	s.notifyWSClientChanged("updated", client)
	notified := time.Now()

	// Best-effort: cache H.264 SPS/PPS from Offer SDP (if present) so SIP SDP can include sprop-parameter-sets.
	if sps, pps, ok := session.ExtractH264SpropParameterSets(msg.SDP); ok {
		sess.SetCachedSPSPPS(sps, pps, "ws-offer")
	}

	// Parse and set offer
	offer := webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  msg.SDP,
	}

	setting := time.Now()
	if err := sess.PeerConnection.SetRemoteDescription(offer); err != nil {
		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: sess.ID,
			Category:  "ws",
			Name:      "webrtc_set_remote_description_err",
			Data:      map[string]interface{}{"error": err.Error()},
		})
		s.sendWSError(client, sess.ID, fmt.Sprintf("Failed to set offer: %v", err))
		return
	}
	applied := time.Now()
	if flushed := sess.FlushPendingRemoteICE(); flushed > 0 {
		log.Printf("[%s] 🧊 Flushed %d queued remote ICE candidates after offer SetRemoteDescription", sess.ID, flushed)
	}

	remoteReady := time.Now()
	s.logEvent(&logstore.Event{
		Timestamp: remoteReady,
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "webrtc_set_remote_description_ok",
	})

	videoPacketizationMode := sess.GetSIPVideoPacketizationMode()
	effectiveVideoMode, err := session.PreferWebRTCH264PacketizationModeForSession(sess, sess.PeerConnection, msg.SDP, videoPacketizationMode)
	if err != nil {
		s.sendWSError(client, sess.ID, fmt.Sprintf("Failed to select WebRTC video codec: %v", err))
		return
	}
	if sess.IsNonH264Video() {
		fmt.Printf("[%s] 🎬 WebRTC video answer selected codec=%s\n", sess.ID, sess.GetSIPVideoCodec())
	} else if effectiveVideoMode != videoPacketizationMode {
		fmt.Printf("[%s] 🎬 WebRTC H264 answer fell back from mode=%d to packetization-mode=%d (forwarding FU-A directly)\n", sess.ID, videoPacketizationMode, effectiveVideoMode)
	} else {
		fmt.Printf("[%s] 🎬 WebRTC H264 answer restricted to packetization-mode=%d (SIP leg)\n", sess.ID, effectiveVideoMode)
	}

	// Create answer
	answer, err := sess.PeerConnection.CreateAnswer(nil)
	if err != nil {
		s.sendWSError(client, sess.ID, fmt.Sprintf("Failed to create answer: %v", err))
		return
	}

	s.mu.RLock()
	mobileRecovery := client.screenRecoveryLocked()
	s.mu.RUnlock()
	sess.MobileScreenRecovery.Store(mobileRecovery)
	fast := s.fastOffer(client, msg)
	var candidates <-chan webrtc.ICECandidateInit
	if fast {
		candidates = sess.PrepareFastDial(msg.Destination)
	}

	var pickup *session.AnswerICE
	if !fast && s.canTrickleAnswer(client, msg) {
		pickup = sess.PrepareAnswerICE(sess.PeerConnection, client.clientID)
	}
	// Set local description
	if err := sess.PeerConnection.SetLocalDescription(answer); err != nil {
		if pickup != nil {
			sess.EndAnswerICE(pickup)
		}
		s.sendWSError(client, sess.ID, fmt.Sprintf("Failed to set local description: %v", err))
		return
	}

	localReady := time.Now()
	// Wait for ICE gathering with deployment-aware early return and bounded timeout.
	if !fast {
		gatherTimeout := s.effectiveOfferICEGatherTimeout()
		if !session.WaitForOfferICEGatheringComplete(ctx, sess.PeerConnection, s.effectiveOfferICEHasNAT1To1(), s.effectiveOfferICEHasTURN(), gatherTimeout, pickup) {
			log.Printf("[%s] ⏱️ [WS Offer] ICE gathering wait reached %s; sending answer with candidates gathered so far", sess.ID, gatherTimeout)
		}
	}
	gathered := time.Now()
	// Use the pre-gather SDP when trickling, to avoid duplicating candidates.
	answerSDP := answer.SDP
	if !fast {
		answerSDP = sess.PeerConnection.LocalDescription().SDP
	}
	early := sess.ArmAnswerICE(pickup, answerSDP)
	// Send answer with video configuration
	response := WSMessage{
		Type:       "answer",
		SessionID:  sess.ID,
		SDP:        answerSDP,
		FastDialV1: fast,
	}
	s.sendWSMessage(client, response)
	if fast {
		go s.sendInitialICE(client, sess, candidates)
	}

	// Reuse the existing signaling event for slow offers. These monotonic
	// durations contain no SDP or endpoint data, and add no log records.
	sent := time.Now()
	var timings map[string]interface{}
	incoming := msg.SessionID != "" && sess.GetState() == session.StateIncoming
	if incoming {
		sess.NoteIncomingOffer(sent.Sub(started), applied.Sub(setting), gathered.Sub(localReady), early)
	}
	if (incoming || sent.Sub(started) >= 20*time.Millisecond) && sess.PathEnabled() {
		timings = map[string]interface{}{
			"payloadUs":   queued.Sub(started).Microseconds(),
			"bindUs":      bound.Sub(queued).Microseconds(),
			"notifyUs":    notified.Sub(bound).Microseconds(),
			"inspectUs":   setting.Sub(notified).Microseconds(),
			"setRemoteUs": applied.Sub(setting).Microseconds(),
			"flushUs":     remoteReady.Sub(applied).Microseconds(),
			"answerUs":    localReady.Sub(remoteReady).Microseconds(),
			"gatherUs":    gathered.Sub(localReady).Microseconds(),
			"earlyAnswer": early, "trickleOptIn": pickup != nil,
			"enqueueUs": sent.Sub(gathered).Microseconds(),
		}
	}
	s.storePayloadAndLogEvent(ctx, &logstore.PayloadRecord{
		SessionID:   sess.ID,
		Timestamp:   sent,
		Kind:        "webrtc_sdp_answer",
		ContentType: "application/sdp",
		BodyText:    response.SDP,
	}, &logstore.Event{
		Timestamp: sent,
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "ws_answer_sent",
		Data:      timings,
	})

	// An incoming session may be negotiated in place by a multi-call client. Keep
	// it in StateIncoming until the explicit accept command wins the SIP race.
	resultState := sess.GetState()
	if resultState != session.StateIncoming {
		sess.UpdateState(session.StateConnecting)
		resultState = session.StateConnecting
	}
	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "session_state_changed",
		State:     string(resultState),
	})
	s.logSessionSnapshot(ctx, sess, "")
}

// handleWSIce handles trickle ICE candidates from WebRTC clients.
func (s *Server) handleWSIce(client *WSClient, msg WSMessage) {
	if len(msg.Candidate) == 0 || string(msg.Candidate) == "null" {
		return
	}

	sessionID := msg.SessionID
	if sessionID == "" {
		sessionID = client.sessionID
	}
	if sessionID == "" {
		s.sendWSError(client, "", "Session ID required for ICE candidate")
		return
	}

	sess, ok := s.sessionMgr.GetSession(sessionID)
	if !ok {
		s.sendWSError(client, sessionID, "Session not found")
		return
	}
	if s.incomingClaimedByOther(sess, client) {
		return
	}
	if !sess.HasPeerConnection() {
		s.sendWSError(client, sessionID, "PeerConnection not available")
		return
	}

	var candidate webrtc.ICECandidateInit
	if err := json.Unmarshal(msg.Candidate, &candidate); err != nil {
		s.sendWSError(client, sessionID, fmt.Sprintf("Invalid ICE candidate: %v", err))
		return
	}
	if strings.TrimSpace(candidate.Candidate) == "" {
		return
	}
	queued, err := sess.AddRemoteICECandidate(candidate)
	if err != nil {
		s.sendWSError(client, sessionID, fmt.Sprintf("Failed to add ICE candidate: %v", err))
		return
	}
	candidateType := "unknown"
	parts := strings.Fields(candidate.Candidate)
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "typ" {
			candidateType = parts[i+1]
			break
		}
	}
	count, elapsed := sess.RecordRemoteICECandidate()
	if queued {
		log.Printf("[%s] 🧊 Remote ICE candidate queued type=%s count=%d elapsed=%s", sessionID, candidateType, count, elapsed)
	} else {
		log.Printf("[%s] 🧊 Remote ICE candidate added type=%s count=%d elapsed=%s", sessionID, candidateType, count, elapsed)
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sessionID,
		Category:  "ice",
		Name:      "ws_ice_candidate_added",
		Data: map[string]interface{}{
			"candidateType":  candidateType,
			"candidateCount": count,
			"elapsedMs":      elapsed.Milliseconds(),
			"queued":         queued,
		},
	})
}

func (s *Server) validateAndClaimTrunkForOutboundCall(ctx context.Context, trunkID int64, claimUsername *string) (trunkOutboundValidation, bool) {
	if s.trunkManager == nil {
		return trunkOutboundValidation{reason: "Trunk manager not available"}, false
	}
	if vc, ok := s.trunkManager.(outboundTrunkValidatorClaimer); ok {
		trunk, notFound, notReadyReason, err := vc.ValidateAndClaimTrunkForOutboundCall(ctx, trunkID, s.gatewayConfig.InstanceID, claimUsername)
		if err != nil {
			if notFound {
				reason := notReadyReason
				if reason == "" {
					reason = fmt.Sprintf("Trunk %d not found", trunkID)
				}
				return trunkOutboundValidation{notFound: true, reason: reason}, false
			}
			return trunkOutboundValidation{reason: err.Error()}, false
		}
		if notFound {
			reason := notReadyReason
			if reason == "" {
				reason = fmt.Sprintf("Trunk %d not found", trunkID)
			}
			return trunkOutboundValidation{notFound: true, reason: reason}, false
		}
		if notReadyReason != "" {
			return trunkOutboundValidation{reason: notReadyReason}, false
		}
		return trunkOutboundValidation{trunk: trunk}, claimUsername != nil
	}
	return s.validateTrunkReadyForOutboundCall(ctx, trunkID), false
}

func (s *Server) validateTrunkReadyForOutboundCall(ctx context.Context, trunkID int64) trunkOutboundValidation {
	if s.trunkManager == nil {
		return trunkOutboundValidation{reason: "Trunk manager not available"}
	}

	trunk, err := s.trunkManager.GetTrunkByIDFromDB(ctx, trunkID)
	if err != nil || trunk == nil {
		return trunkOutboundValidation{
			notFound: true,
			reason:   fmt.Sprintf("Trunk %d not found", trunkID),
		}
	}

	if trunk.LeaseOwner == nil || strings.TrimSpace(*trunk.LeaseOwner) == "" || trunk.LeaseUntil == nil || trunk.LeaseUntil.Before(time.Now()) {
		return trunkOutboundValidation{reason: "Trunk lease not active"}
	}

	leaseOwner := strings.TrimSpace(*trunk.LeaseOwner)
	if leaseOwner != s.gatewayConfig.InstanceID {
		return trunkOutboundValidation{
			reason: fmt.Sprintf("Trunk is owned by another gateway instance (%s)", leaseOwner),
		}
	}

	return trunkOutboundValidation{trunk: trunk}
}

// handleWSCall handles WebSocket call messages
func (s *Server) handleWSCall(client *WSClient, msg WSMessage) {
	if msg.SessionID == "" {
		s.sendWSError(client, "", "Session ID required")
		return
	}

	sess, ok := s.sessionMgr.GetSession(msg.SessionID)
	if !ok {
		s.sendWSError(client, msg.SessionID, "Session not found")
		return
	}

	if msg.Destination == "" {
		s.sendWSError(client, msg.SessionID, "Destination required")
		return
	}

	if !sess.ConfirmDial(msg.Destination) {
		s.sendWSError(client, msg.SessionID, "Unexpected or duplicate dial confirmation")
		return
	}
	ctx := context.Background()

	// Determine SIP auth mode: public vs trunk
	var authMode string
	var accountKey string
	var trunkID int64
	var trunkPublicID string
	useResolvedConnectionTrunk := msg.TrunkID == 0 &&
		strings.TrimSpace(msg.TrunkPublicID) == "" &&
		strings.TrimSpace(msg.SIPDomain) == "" &&
		strings.TrimSpace(msg.SIPUsername) == "" &&
		strings.TrimSpace(msg.SIPPassword) == "" &&
		client != nil &&
		client.trunkResolved &&
		client.resolvedTrunkID > 0

	if client != nil && client.publicOnly {
		if msg.TrunkID > 0 || strings.TrimSpace(msg.TrunkPublicID) != "" || useResolvedConnectionTrunk {
			s.sendWSError(client, msg.SessionID, "Trunk calls require authenticated WebSocket")
			return
		}
		if strings.TrimSpace(msg.SIPDomain) == "" ||
			strings.TrimSpace(msg.SIPUsername) == "" ||
			strings.TrimSpace(msg.SIPPassword) == "" {
			s.sendWSError(client, msg.SessionID, "Public SIP credentials required on public WebSocket")
			return
		}
	}

	if msg.TrunkID > 0 || msg.TrunkPublicID != "" || useResolvedConnectionTrunk {
		// Trunk mode: use trunk from DB
		authMode = "trunk"
		if s.trunkManager == nil {
			s.sendWSError(client, msg.SessionID, "Trunk manager not available")
			return
		}
		if useResolvedConnectionTrunk {
			trunkID = client.resolvedTrunkID
		} else if msg.TrunkID > 0 {
			trunkID = msg.TrunkID
		} else {
			normalized, ok := sip.NormalizeTrunkPublicID(msg.TrunkPublicID)
			if !ok {
				s.sendWSError(client, msg.SessionID, "Invalid trunkPublicId")
				return
			}
			trunkPublicID = normalized
			resolvedID, found := s.trunkManager.GetTrunkIDByPublicID(trunkPublicID)
			if !found {
				s.sendWSError(client, msg.SessionID, fmt.Sprintf("Trunk %s not found", trunkPublicID))
				return
			}
			trunkID = resolvedID
		}

		if !client.trunkResolved || client.resolvedTrunkID != trunkID {
			s.sendWSError(client, msg.SessionID, "Trunk must be resolved before placing call")
			return
		}

		var claimUsername *string
		if client.authClaims != nil {
			username := client.authClaims.PreferredUsername
			claimUsername = &username
		}

		validation, claimed := s.validateAndClaimTrunkForOutboundCall(ctx, trunkID, claimUsername)
		if validation.notFound {
			s.sendWSError(client, msg.SessionID, validation.reason)
			return
		}
		if validation.reason != "" {
			s.mu.Lock()
			client.trunkResolved = false
			client.resolvedTrunkID = 0
			s.mu.Unlock()
			s.notifyWSClientChanged("updated", client)
			s.sendWSMessage(client, WSMessage{Type: "trunk_not_ready", Reason: validation.reason})
			s.sendWSError(client, msg.SessionID, fmt.Sprintf("Trunk not ready: %s", validation.reason))
			return
		}
		if validation.trunk != nil {
			trunkPublicID = validation.trunk.PublicID
		}

		// Set trunk auth context in session
		sess.SetSIPAuthContext("trunk", "", trunkID, "", "", "", 0)

		// Trunk selection requires a verified JWT when auth is enabled.
		// /ws-agent may omit the token when the call uses the SIP account
		// bound by agent_register (Electron local user/pass). That account
		// is already limited to the trunk this socket registered. Explicit
		// trunk use on /ws and /ws-agent-device still requires claims.
		// Public sipDomain/sipUsername/sipPassword calls do not enter here.
		if s.tokenVerifier != nil && client.authClaims == nil && !(client != nil && client.agentOnly) {
			s.sendWSError(client, msg.SessionID, "Token authentication required to use trunk")
			return
		}

		// Fallback when trunkManager does not support atomic validate+claim.
		if claimUsername != nil && !claimed && s.trunkManager != nil {
			if err := s.trunkManager.SetTrunkInUseBy(ctx, trunkID, claimUsername); err != nil {
				log.Printf("⚠️ [WS Call] Failed to set in_use_by for trunk %d: %v", trunkID, err)
			}
		}

		log.Printf(
			"📞 [WS Call] Session %s using trunk mode (trunkId=%d, trunkPublicId=%s)",
			sess.ID, trunkID, trunkPublicID,
		)

	} else if msg.SIPDomain != "" && msg.SIPUsername != "" && msg.SIPPassword != "" {
		// Public mode: bind credentials synchronously and perform blocking SIP
		// REGISTER/DNS SRV asynchronously in runWSCall so the WS read pump stays responsive.
		authMode = "public"

		// Use port as-is from client (0 means "not specified" for hostname domains)
		// This allows DNS SRV resolution for hostnames without explicit port
		port := msg.SIPPort

		// Guard against identity switches on an existing public session.
		// Public username/domain changes require a new offer/session.
		existingMode, _, _, existingDomain, existingUsername, _, _ := sess.GetSIPAuthContext()
		if existingMode == "public" && (existingUsername != "" || existingDomain != "") {
			if existingUsername != msg.SIPUsername || !strings.EqualFold(existingDomain, msg.SIPDomain) {
				const errMsg = "Public SIP identity changed (username/domain). Send a new offer to create a new session."
				s.logEvent(&logstore.Event{
					Timestamp: time.Now(),
					SessionID: sess.ID,
					Category:  "ws",
					Name:      "ws_call_rejected_identity_change",
					Data: map[string]interface{}{
						"existingSipUsername": existingUsername,
						"existingSipDomain":   existingDomain,
						"newSipUsername":      msg.SIPUsername,
						"newSipDomain":        msg.SIPDomain,
					},
				})
				s.sendWSError(client, msg.SessionID, errMsg)
				return
			}
		}

		// Set public auth context in session immediately (accountKey populated in runWSCall once registered)
		sess.SetSIPAuthContext("public", "", 0, msg.SIPDomain, msg.SIPUsername, msg.SIPPassword, port)

		log.Printf("📞 [WS Call] Session %s using public mode (domain=%s, user=%s, port=%d)", sess.ID, msg.SIPDomain, msg.SIPUsername, port)

	} else {
		// Legacy mode: use global/dynamic SIP credentials (backward compatibility)
		authMode = ""
		log.Printf("📞 [WS Call] Session %s using legacy mode (global credentials)", sess.ID)
	}

	// Set call info
	sess.SetCallInfo("outbound", msg.From, msg.Destination, "")

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "ws_call_request",
		Data: map[string]interface{}{
			"destination":   msg.Destination,
			"from":          msg.From,
			"authMode":      authMode,
			"accountKey":    accountKey,
			"trunkId":       trunkID,
			"trunkPublicId": trunkPublicID,
		},
	})
	s.logSessionSnapshot(ctx, sess, "")

	// Upsert session directory entry (non-blocking when AsyncLogStore is available)
	s.upsertSessionDirectory(ctx, sess.ID)

	// Bind and acknowledge before starting the asynchronous SIP path. A cold
	// ICE failure can cancel MakeCall immediately; starting it first could drop
	// the terminal reason and then incorrectly send a late connecting ack.
	s.bindClientSession(client, sess.ID)
	s.notifyWSClientChanged("updated", client)

	// Acknowledge dialing progress explicitly. Do not echo an ICE-promoted
	// active snapshot — active means SIP answered.
	ackState := session.OutboundCallAckState(sess.GetState())
	if ackState == session.StateConnecting {
		sess.UpdateState(session.StateConnecting)
	}
	if sess.TakeProgressNotify(ackState) {
		s.NotifySessionStateWithReason(sess.ID, ackState, "ws-call-ack")
	}

	// Make SIP call asynchronously so the read loop can process hangup/ice while
	// public SIP REGISTER or the outbound INVITE is still pending.
	if s.sipMaker != nil || (authMode == "public" && s.publicRegistry != nil) {
		go s.runWSCall(client, msg, sess, authMode, accountKey)
	}
}

func (s *Server) runWSCall(client *WSClient, msg WSMessage, sess *session.Session, authMode, accountKey string) {
	if authMode == "public" && s.publicRegistry != nil && accountKey == "" {
		if sess.IsPendingCancelRequested() || sess.GetState() == session.StateEnded || sess.GetTerminalAction() != "" {
			log.Printf("[%s] Skipping public SIP REGISTER after local CANCEL/end", sess.ID)
			return
		}
		if s.sessionMgr != nil {
			if _, ok := s.sessionMgr.GetSession(sess.ID); !ok {
				log.Printf("[%s] Skipping public SIP REGISTER after session cleanup", sess.ID)
				return
			}
		}

		regCtx, cancelReg := context.WithCancel(context.Background())
		go func() {
			select {
			case <-sess.Done():
				cancelReg()
			case <-regCtx.Done():
			}
		}()
		registeredKey, err := s.publicRegistry.AcquireAndRegister(regCtx, msg.SIPDomain, msg.SIPUsername, msg.SIPPassword, msg.SIPPort)
		cancelReg()
		if err != nil {
			if sess.IsPendingCancelRequested() || sess.GetState() == session.StateEnded || sess.GetTerminalAction() != "" {
				log.Printf("[%s] Suppressing public SIP REGISTER error after local CANCEL/end: %v", sess.ID, err)
				return
			}
			if s.sessionMgr != nil {
				if _, ok := s.sessionMgr.GetSession(sess.ID); !ok {
					log.Printf("[%s] Suppressing public SIP REGISTER error after session cleanup: %v", sess.ID, err)
					return
				}
			}
			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: sess.ID,
				Category:  "ws",
				Name:      "ws_public_register_failed",
				Data:      map[string]interface{}{"error": err.Error()},
			})
			s.sendWSError(client, msg.SessionID, fmt.Sprintf("Failed to register SIP account: %v", err))
			return
		}

		if s.sipMaker == nil {
			return
		}
		if sess.IsPendingCancelRequested() || sess.GetState() == session.StateEnded || sess.GetTerminalAction() != "" {
			log.Printf("[%s] Skipping MakeCall after public SIP REGISTER due to local CANCEL/end", sess.ID)
			return
		}
		if s.sessionMgr != nil {
			if _, ok := s.sessionMgr.GetSession(sess.ID); !ok {
				log.Printf("[%s] Skipping MakeCall after public SIP REGISTER due to session cleanup", sess.ID)
				return
			}
		}

		// Increment refcount before publishing ownership on the session so a
		// concurrent hangup/cleanup cannot run DecrementRefCount before
		// IncrementRefCount (PublicAccountRegistry clamps DecrementRefCount at 0).
		// If the session became inactive concurrently, release immediately.
		s.publicRegistry.IncrementRefCount(registeredKey)
		if !sess.BindPublicAccountKeyIfActive(registeredKey) {
			s.publicRegistry.DecrementRefCount(registeredKey)
			log.Printf("[%s] Skipping MakeCall after public SIP REGISTER due to concurrent cancel/end", sess.ID)
			return
		}
		if s.sessionMgr != nil {
			if _, ok := s.sessionMgr.GetSession(sess.ID); !ok {
				s.releasePublicAccountRef(sess)
				log.Printf("[%s] Skipping MakeCall after public SIP REGISTER due to concurrent session cleanup", sess.ID)
				return
			}
		}
		log.Printf("📞 [WS Call] Session %s registered public account=%s port=%d", sess.ID, registeredKey, msg.SIPPort)
	}

	if s.sipMaker == nil {
		return
	}

	if err := s.sipMaker.MakeCall(msg.Destination, msg.From, sess); err != nil {
		s.releasePublicAccountRef(sess)

		if sess.IsPendingCancelRequested() {
			log.Printf("[%s] Suppressing MakeCall error after local CANCEL: %v", sess.ID, err)
			return
		}
		if s.sessionMgr != nil {
			if _, ok := s.sessionMgr.GetSession(sess.ID); !ok {
				log.Printf("[%s] Suppressing MakeCall error after session cleanup: %v", sess.ID, err)
				return
			}
		}

		if sess.GetTerminalReason() == "ice_failed" && !sess.HasOutboundInviteStarted() {
			const reason = "ice_failed_pre_sip"
			localCandidates, remoteCandidates := sess.ICECandidateCounts()
			s.logEvent(&logstore.Event{
				Timestamp: time.Now(),
				SessionID: sess.ID,
				Category:  "ice",
				Name:      reason,
				State:     string(session.StateEnded),
				Data: map[string]interface{}{
					"error":                 err.Error(),
					"localCandidateCount":   localCandidates,
					"remoteCandidateCount":  remoteCandidates,
					"outboundInviteStarted": false,
				},
			})
			s.NotifySessionStateWithReason(sess.ID, session.StateEnded, reason)
			return
		}

		s.logEvent(&logstore.Event{
			Timestamp: time.Now(),
			SessionID: sess.ID,
			Category:  "ws",
			Name:      "ws_call_failed",
			Data:      map[string]interface{}{"error": err.Error()},
		})
		s.sendWSError(client, msg.SessionID, fmt.Sprintf("Failed to make call: %v", err))
	}
}

// handleWSHangup handles WebSocket hangup messages
func (s *Server) handleWSHangup(client *WSClient, msg WSMessage) {
	if msg.SessionID == "" {
		s.sendWSError(client, "", "Session ID required")
		return
	}

	sess, ok := s.sessionMgr.GetSession(msg.SessionID)
	if !ok {
		s.sendWSError(client, msg.SessionID, "Session not found")
		return
	}
	if s.incomingClaimedByOther(sess, client) {
		s.sendIncomingAnsweredElsewhere(client, msg.SessionID)
		return
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "ws_hangup_request",
	})

	// Send state=ended to browser IMMEDIATELY so the frontend knows the
	// call is ending. This must happen BEFORE Hangup() because Hangup()
	// blocks waiting for the SIP BYE response (up to 10 s timeout).
	response := WSMessage{
		Type:      "state",
		SessionID: msg.SessionID,
		State:     string(session.StateEnded),
	}
	s.sendWSMessage(client, response)

	state := sess.GetState()
	hasDialog := sess.HasDialogState()
	action := "end"
	switch {
	case state == session.StateIncoming:
		action = "reject"
	case hasDialog || state == session.StateActive:
		action = "bye"
	case state == session.StateConnecting || state == session.StateRinging:
		action = "cancel"
	}
	if !sess.TryBeginTerminalAction(action) {
		log.Printf("[%s] Duplicate hangup ignored (requested=%s winner=%s)", msg.SessionID, action, sess.GetTerminalAction())
		return
	}
	s.logTerminalAction(sess, action, 0, msg.Reason, "client")

	// Send the SIP method appropriate for the current signaling state.
	if s.sipMaker != nil {
		switch {
		case state == session.StateIncoming:
			if err := s.sipMaker.RejectCall(sess, "busy"); err != nil {
				log.Printf("[%s] Reject-on-hangup error: %v", msg.SessionID, err)
			}
		case hasDialog || state == session.StateActive:
			if err := s.sipMaker.Hangup(sess); err != nil {
				log.Printf("[%s] Hangup error: %v", msg.SessionID, err)
			}
		case state == session.StateConnecting || state == session.StateRinging:
			if err := s.sipMaker.CancelPendingCall(sess); err != nil {
				log.Printf("[%s] Cancel pending call error: %v", msg.SessionID, err)
			}
		default:
			sess.UpdateState(session.StateEnded)
		}
	} else {
		sess.UpdateState(session.StateEnded)
	}
	if sess.GetState() != session.StateEnded {
		sess.UpdateState(session.StateEnded)
	}
	s.logSessionSnapshot(context.Background(), sess, "ws_hangup")

	// Decrement public account refcount if applicable (before deleting session)
	s.releasePublicAccountRef(sess)

	// Clear in_use_by for trunk sessions.
	authMode, _, trunkID, _, _, _, _ := sess.GetSIPAuthContext()
	if authMode == "trunk" && trunkID > 0 && s.trunkManager != nil {
		if err := s.trunkManager.SetTrunkInUseBy(context.Background(), trunkID, nil); err != nil {
			log.Printf("⚠️ [WS Hangup] Failed to clear in_use_by for trunk %d: %v", trunkID, err)
		}
	}

	s.hangupBridgedPeerSession(sess, "bridged-remote-hangup")

	// Delete session after BYE is sent
	s.unbindClientSession(client, msg.SessionID)
	s.sessionMgr.DeleteSession(msg.SessionID)
}

// hangupBridgedPeerSession ends the other WebRTC/SIP leg of a queue-bridged
// call. Agent hangup only BYEs the inbound dialog; Asterisk may not forward
// that onto the public VRI session, so VRI would otherwise stay in-call.
func (s *Server) hangupBridgedPeerSession(origin *session.Session, reason string) {
	// A completed REFER leaves the original caller connected to a new
	// destination. Its caller ID can still match the old queue bridge.
	if origin == nil || s.sessionMgr == nil || origin.Transferred() {
		return
	}
	dir, _, _, _ := origin.GetCallInfo()
	var peer *session.Session
	if strings.EqualFold(strings.TrimSpace(dir), "inbound") {
		peer = s.findBridgedPublicSession(origin)
	} else {
		peer = s.findBridgedAgentSession(origin)
	}
	if peer == nil || peer.ID == origin.ID || peer.Transferred() || peer.GetState() == session.StateEnded {
		return
	}
	if !peer.TryBeginTerminalAction("bye") {
		return
	}
	log.Printf("[%s] 📞 Hanging up bridged peer session %s reason=%s", origin.ID, peer.ID, reason)
	s.NotifySessionStateWithReason(peer.ID, session.StateEnded, reason)
	if s.sipMaker != nil && (peer.HasDialogState() || peer.GetState() == session.StateActive) {
		if err := s.sipMaker.Hangup(peer); err != nil {
			log.Printf("[%s] ⚠️ Bridged hangup failed for session %s: %v", origin.ID, peer.ID, err)
		}
	} else {
		peer.UpdateState(session.StateEnded)
	}
	if peer.GetState() != session.StateEnded {
		peer.UpdateState(session.StateEnded)
	}
	s.logSessionSnapshot(context.Background(), peer, reason)

	s.releasePublicAccountRef(peer)
	authMode, _, trunkID, _, _, _, _ := peer.GetSIPAuthContext()
	if authMode == "trunk" && trunkID > 0 && s.trunkManager != nil {
		if err := s.trunkManager.SetTrunkInUseBy(context.Background(), trunkID, nil); err != nil {
			log.Printf("⚠️ [Bridged Hangup] Failed to clear in_use_by for trunk %d: %v", trunkID, err)
		}
	}

	s.mu.RLock()
	peerClient := s.wsClients[peer.ID]
	s.mu.RUnlock()
	if peerClient != nil {
		s.unbindClientSession(peerClient, peer.ID)
	}
	s.sessionMgr.DeleteSession(peer.ID)
}

// handleWSDTMF handles WebSocket DTMF messages
func (s *Server) handleWSDTMF(client *WSClient, msg WSMessage) {
	if msg.SessionID == "" {
		s.sendWSError(client, "", "Session ID required")
		return
	}

	sess, ok := s.sessionMgr.GetSession(msg.SessionID)
	if !ok {
		s.sendWSError(client, msg.SessionID, "Session not found")
		return
	}

	s.logEvent(&logstore.Event{
		Timestamp: time.Now(),
		SessionID: sess.ID,
		Category:  "ws",
		Name:      "ws_dtmf_request",
		Data:      map[string]interface{}{"digits": msg.Digits},
	})

	if s.sipMaker != nil {
		if err := s.sipMaker.SendDTMF(sess, msg.Digits); err != nil {
			s.sendWSError(client, msg.SessionID, fmt.Sprintf("Failed to send DTMF: %v", err))
			return
		}
	}
}
